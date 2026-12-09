package policy

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
)

// TimeOfDay represents the time of day (hh:mm) using 24-hour time format.
//
//nolint:recvcheck
type TimeOfDay struct {
	Hour   int `json:"hour"`
	Minute int `json:"min"`
}

// Parse parses the time of day.
func (t *TimeOfDay) Parse(s string) error {
	if _, err := fmt.Sscanf(s, "%v:%02v", &t.Hour, &t.Minute); err != nil {
		return errors.New("invalid time of day, must be HH:MM")
	}

	if t.Hour < 0 || t.Hour > 23 {
		return errors.Errorf("invalid hour %q, must be between 0 and 23", s)
	}

	if t.Minute < 0 || t.Minute > 59 {
		return errors.Errorf("invalid minute %q, must be between 0 and 59", s)
	}

	return nil
}

// String returns string representation of time of day.
func (t TimeOfDay) String() string {
	return fmt.Sprintf("%v:%02v", t.Hour, t.Minute)
}

// SortAndDedupeTimesOfDay sorts the slice of times of day and removes duplicates.
func SortAndDedupeTimesOfDay(tod []TimeOfDay) []TimeOfDay {
	slices.SortFunc(tod, func(a, b TimeOfDay) int {
		if n := cmp.Compare(a.Hour, b.Hour); n != 0 {
			return n
		}

		// If hours are equal sort by minute
		return cmp.Compare(a.Minute, b.Minute)
	})

	// Remove subsequent duplicates
	return slices.Compact(tod)
}

// AfterSnapshotVerify tells the server to read back this source's own snapshot right after it finishes,
// independent of VerifySchedulingPolicy's own periodic schedule (verify_scheduling_policy.go): "" inherits
// from a parent policy, AfterSnapshotVerifyOff turns it off even if a parent sets one, AfterSnapshotVerifyNew
// checks only the data the snapshot added, AfterSnapshotVerifySample checks AfterSnapshotVerifyPercent of all
// files, AfterSnapshotVerifyFull checks every file -- the same four choices the manual Verify button offers
// (off is implicit there, since starting one is always an on choice).
const (
	AfterSnapshotVerifyOff    = "off"
	AfterSnapshotVerifyNew    = "new"
	AfterSnapshotVerifySample = "sample"
	AfterSnapshotVerifyFull   = "full"
)

// SchedulingPolicy describes policy for scheduling snapshots.
type SchedulingPolicy struct {
	IntervalSeconds            int64         `json:"intervalSeconds,omitempty"`
	TimesOfDay                 []TimeOfDay   `json:"timeOfDay,omitempty"`
	NoParentTimesOfDay         bool          `json:"noParentTimeOfDay,omitempty"`
	Manual                     bool          `json:"manual,omitempty"`
	Cron                       []string      `json:"cron,omitempty"`
	RunMissed                  *OptionalBool `json:"runMissed,omitempty"`
	AfterSnapshotVerify        string        `json:"afterSnapshotVerify,omitempty"`
	AfterSnapshotVerifyPercent float64       `json:"afterSnapshotVerifyPercent,omitempty"`
}

// SchedulingPolicyDefinition specifies which policy definition provided the value of a particular field.
type SchedulingPolicyDefinition struct {
	IntervalSeconds            snapshot.SourceInfo `json:"intervalSeconds,omitempty"`
	TimesOfDay                 snapshot.SourceInfo `json:"timeOfDay,omitempty"`
	Cron                       snapshot.SourceInfo `json:"cron,omitempty"`
	Manual                     snapshot.SourceInfo `json:"manual,omitempty"`
	RunMissed                  snapshot.SourceInfo `json:"runMissed,omitempty"`
	AfterSnapshotVerify        snapshot.SourceInfo `json:"afterSnapshotVerify,omitempty"`
	AfterSnapshotVerifyPercent snapshot.SourceInfo `json:"afterSnapshotVerifyPercent,omitempty"`
}

// defaultRunMissed is the value for RunMissed.
const defaultRunMissed = true

// Interval returns the snapshot interval or zero if not specified.
func (p *SchedulingPolicy) Interval() time.Duration {
	return time.Duration(p.IntervalSeconds) * time.Second
}

// SetInterval sets the snapshot interval (zero disables).
func (p *SchedulingPolicy) SetInterval(d time.Duration) {
	p.IntervalSeconds = int64(d.Seconds())
}

// NextSnapshotTime computes next snapshot time given previous
// snapshot time and current wall clock time.
func (p *SchedulingPolicy) NextSnapshotTime(previousSnapshotTime, now time.Time) (time.Time, bool) {
	if p.Manual {
		return time.Time{}, false
	}

	var (
		nextSnapshotTime time.Time
		ok               bool
	)

	now = now.Local()
	previousSnapshotTime = previousSnapshotTime.Local()

	// compute next snapshot time based on interval
	if interval := p.IntervalSeconds; interval != 0 {
		interval := time.Duration(interval) * time.Second

		nt := previousSnapshotTime.Add(interval).Truncate(interval)
		nextSnapshotTime = nt
		ok = true

		if nextSnapshotTime.Before(now) {
			nextSnapshotTime = now
		}
	}

	if todSnapshot, todOk := p.getNextTimeOfDaySnapshot(now); todOk && (!ok || todSnapshot.Before(nextSnapshotTime)) {
		nextSnapshotTime = todSnapshot
		ok = true
	}

	if cronSnapshot, cronOk := p.getNextCronSnapshot(now); cronOk && (!ok || cronSnapshot.Before(nextSnapshotTime)) {
		nextSnapshotTime = cronSnapshot
		ok = true
	}

	if ok && p.checkMissedSnapshot(now, previousSnapshotTime, nextSnapshotTime) {
		// if RunMissed is set and last run was missed, and next run is at least 30 mins from now, then run now
		nextSnapshotTime = now
		ok = true
	}

	return nextSnapshotTime, ok
}

// Get next ToD snapshot.
func (p *SchedulingPolicy) getNextTimeOfDaySnapshot(now time.Time) (time.Time, bool) {
	var nextSnapshotTime time.Time

	ok := false
	nowLocalTime := now.Local()

	for _, tod := range p.TimesOfDay {
		localSnapshotTime := time.Date(nowLocalTime.Year(), nowLocalTime.Month(), nowLocalTime.Day(), tod.Hour, tod.Minute, 0, 0, time.Local)

		if now.After(localSnapshotTime) {
			// AddDate, not Add(24*time.Hour): on the day a DST transition lands, that calendar day is
			// 23 or 25 real hours, so adding a flat 24 hours lands on the wrong wall-clock hour (9:30
			// becomes 8:30 or 10:30) instead of the same time of day tomorrow.
			localSnapshotTime = localSnapshotTime.AddDate(0, 0, 1)
		}

		if !ok || localSnapshotTime.Before(nextSnapshotTime) {
			nextSnapshotTime = localSnapshotTime
			ok = true
		}
	}

	return nextSnapshotTime, ok
}

// Get next Cron snapshot.
func (p *SchedulingPolicy) getNextCronSnapshot(now time.Time) (time.Time, bool) {
	var nextSnapshotTime time.Time

	ok := false

	for _, e := range p.Cron {
		ce, err := cronexpr.Parse(stripCronComment(e))
		if err != nil {
			// ignore invalid crontab entries, nothing we can do at this point
			// we already validated cron expressions them when they were added to the policy.
			continue
		}

		nt := ce.Next(now)
		if nt.IsZero() {
			continue
		}

		if !ok || nt.Before(nextSnapshotTime) {
			nextSnapshotTime = nt
			ok = true
		}
	}

	return nextSnapshotTime, ok
}

// Check if a previous snapshot was missed and should be started now.
func (p *SchedulingPolicy) checkMissedSnapshot(now, previousSnapshotTime, nextSnapshotTime time.Time) bool {
	const halfhour = 30 * time.Minute

	momentAfterSnapshot := previousSnapshotTime.Add(time.Second)

	if !p.RunMissed.OrDefault(false) {
		return false
	}

	nextSnapshot := nextSnapshotTime
	// We add a second to ensure that the next possible snapshot is > the last snapshot
	todSnapshot, todOk := p.getNextTimeOfDaySnapshot(momentAfterSnapshot)
	cronSnapshot, cronOk := p.getNextCronSnapshot(momentAfterSnapshot)

	if !todOk && !cronOk {
		return false
	}

	if todOk && todSnapshot.Before(nextSnapshot) {
		nextSnapshot = todSnapshot
	}

	if cronOk && cronSnapshot.Before(nextSnapshot) {
		nextSnapshot = cronSnapshot
	}

	return nextSnapshot.Before(now) && nextSnapshotTime.After(now.Add(halfhour))
}

// Merge applies default values from the provided policy. IntervalSeconds and TimesOfDay are two different ways
// to say when to run, so whichever a more specific policy already picked wins outright -- a parent that picked
// the other way is not also merged in, or its schedule would silently combine with this one (two competing
// schedules, sharing whichever fires sooner) instead of being replaced by it.
func (p *SchedulingPolicy) Merge(src SchedulingPolicy, def *SchedulingPolicyDefinition, si snapshot.SourceInfo) {
	hadInterval := p.IntervalSeconds != 0
	hadTimesOfDay := len(p.TimesOfDay) > 0

	if !hadTimesOfDay {
		mergeInt64(&p.IntervalSeconds, src.IntervalSeconds, &def.IntervalSeconds, si)
	}

	if !hadInterval && len(src.TimesOfDay) > 0 {
		def.TimesOfDay = si

		if !p.NoParentTimesOfDay {
			p.TimesOfDay = SortAndDedupeTimesOfDay(append(append([]TimeOfDay(nil), src.TimesOfDay...), p.TimesOfDay...))
		}
	}

	mergeStringList(&p.Cron, src.Cron, &def.Cron, si)

	if src.NoParentTimesOfDay {
		// prevent future merges
		p.NoParentTimesOfDay = src.NoParentTimesOfDay
	}

	mergeBool(&p.Manual, src.Manual, &def.Manual, si)
	mergeOptionalBool(&p.RunMissed, src.RunMissed, &def.RunMissed, si)
	mergeString(&p.AfterSnapshotVerify, src.AfterSnapshotVerify, &def.AfterSnapshotVerify, si)
	mergeFloat64(&p.AfterSnapshotVerifyPercent, src.AfterSnapshotVerifyPercent, &def.AfterSnapshotVerifyPercent, si)
}

// EffectiveAfterSnapshotVerifyPercent is what an AfterSnapshotVerifySample verify actually reads, filling in
// the default an empty policy leaves unset.
func (p *SchedulingPolicy) EffectiveAfterSnapshotVerifyPercent() float64 {
	if p.AfterSnapshotVerifyPercent <= 0 {
		return defaultVerifyPercent
	}

	return p.AfterSnapshotVerifyPercent
}

// IsManualSnapshot returns the SchedulingPolicy manual value from the given policy tree.
func IsManualSnapshot(policyTree *Tree) bool {
	return policyTree.EffectivePolicy().SchedulingPolicy.Manual
}

// SetManual sets the manual setting in the SchedulingPolicy on the given source.
func SetManual(ctx context.Context, rep repo.RepositoryWriter, sourceInfo snapshot.SourceInfo) error {
	// Get existing defined policy for the source
	p, err := GetDefinedPolicy(ctx, rep, sourceInfo)

	switch {
	case errors.Is(err, ErrPolicyNotFound):
		p = &Policy{}
	case err != nil:
		return errors.Wrap(err, "could not get defined policy for source")
	}

	p.SchedulingPolicy.Manual = true

	if err := SetPolicy(ctx, rep, sourceInfo, p); err != nil {
		return errors.Wrapf(err, "can't save policy for %v", sourceInfo)
	}

	return nil
}

// ValidateSchedulingPolicy returns an error if manual field is set along with scheduling fields, or if
// AfterSnapshotVerify/AfterSnapshotVerifyPercent don't make sense together.
func ValidateSchedulingPolicy(p SchedulingPolicy) error {
	// AfterSnapshotVerify runs after whatever snapshots actually happen, manual ones included, so it is not
	// one of the "other scheduling policies" manual is exclusive with -- excluded from this comparison.
	withoutManualOrVerify := p
	withoutManualOrVerify.Manual = false
	withoutManualOrVerify.AfterSnapshotVerify = ""
	withoutManualOrVerify.AfterSnapshotVerifyPercent = 0

	if p.Manual && !reflect.DeepEqual(withoutManualOrVerify, SchedulingPolicy{}) {
		return errors.New("invalid scheduling policy: manual cannot be combined with other scheduling policies")
	}

	for _, e := range p.Cron {
		if e2 := stripCronComment(e); e2 != "" {
			if _, err := cronexpr.Parse(e2); err != nil {
				return errors.Errorf("invalid cron expression %q", e)
			}
		}
	}

	switch p.AfterSnapshotVerify {
	case "", AfterSnapshotVerifyOff, AfterSnapshotVerifyNew, AfterSnapshotVerifySample, AfterSnapshotVerifyFull:
	default:
		return errors.Errorf("invalid after-snapshot verify %q: must be %q, %q, %q or %q", p.AfterSnapshotVerify, AfterSnapshotVerifyOff, AfterSnapshotVerifyNew, AfterSnapshotVerifySample, AfterSnapshotVerifyFull)
	}

	if p.AfterSnapshotVerify == AfterSnapshotVerifySample && p.AfterSnapshotVerifyPercent != 0 && (p.AfterSnapshotVerifyPercent <= 0 || p.AfterSnapshotVerifyPercent >= 100) {
		return errors.New("after-snapshot verify percent must be more than 0 and less than 100")
	}

	// AfterSnapshotVerify == "" inherits from a parent policy and might still resolve to "sample", so only
	// an explicit, non-sample mode at this level makes the percent unambiguously worthless.
	if p.AfterSnapshotVerify != "" && p.AfterSnapshotVerify != AfterSnapshotVerifySample && p.AfterSnapshotVerifyPercent != 0 {
		return errors.Errorf("after-snapshot verify percent only applies when after-snapshot verify is %q, but it is set to %q here", AfterSnapshotVerifySample, p.AfterSnapshotVerify)
	}

	return nil
}

func stripCronComment(s string) string {
	return strings.TrimSpace(strings.SplitN(s, "#", 2)[0]) //nolint:mnd
}
