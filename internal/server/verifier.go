package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/logging"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

const (
	verifyQuickInterval = 10 * time.Minute
	// the newest snapshot of a local source must be younger than this (snapshots run hourly).
	verifyMaxSnapshotAge = 3 * time.Hour
	// the deep check runs once a day, in the first quick run in the hours after this local hour.
	verifyDeepHour  = 3
	verifyDeepEvery = 24 * time.Hour
	// a full check that is this late runs at any hour.
	verifyDeepOverdue = 36 * time.Hour

	verifySamplePercent = 1.0
	// the check lists this many failing files; all of them are kept in the task history.
	verifyCheckFailuresListed = 200

	// failed files: an absolute ceiling, and a jump compared with the previous snapshot of the same source.
	verifyMaxFailedFiles  = 25
	verifyFailedFilesJump = 10

	verifyRemindEvery = 12 * time.Hour

	// a read-back of the data a snapshot added that failed keeps the health check failing for this long.
	verifyNewDataWindow = 24 * time.Hour
)

// verifyCheckOrder is the order checks are listed in; unknown names go last.
var verifyCheckOrder = []string{ //nolint:gochecknoglobals
	checkReadable, checkRecent, checkNoTaskFailure, checkFailedFilesName, checkVerified,
}

const (
	checkReadable        = "Snapshots can be read"
	checkRecent          = "Snapshots are recent"
	checkFailedFilesName = "Snapshots skip no unexpected files"
	// checkVerified is the rollup of every recorded read-back (new-data, sample, or full, at any percent):
	// one check instead of the three (checkNewData, checkSample, checkRestore) this replaces -- see
	// verifiedCheck.
	checkVerified = "Snapshot data verifies"
	// checkNoTaskFailure is the newest Snapshot attempt against each source actually finishing, rather than
	// FAILED or CANCELED (e.g. the stall watchdog) -- the one failure mode checkRecent can miss entirely: a
	// source with no schedule (so there's no cadence to go stale against) can still have its one manual
	// attempt fail outright with nothing else ever flagging it. See taskstore.RecentTaskFailures.
	checkNoTaskFailure = "Snapshots finish without error"
)

// isKnownCheck says whether name is one of the checks this build still computes -- used when loading
// persisted state so a check renamed or removed across a deploy (see checkVerified's history) doesn't sit
// in v.known forever showing an ever-staler result that nothing will ever refresh or clear again.
func isKnownCheck(name string) bool {
	for _, n := range verifyCheckOrder {
		if n == name {
			return true
		}
	}

	return false
}

func checkRank(name string) int {
	for i, n := range verifyCheckOrder {
		if n == name {
			return i
		}
	}

	return len(verifyCheckOrder)
}

// verifyCheck is the outcome of one check.
type verifyCheck = serverapi.VerifyCheck

func passed(name, detail string) verifyCheck {
	return verifyCheck{Name: name, OK: true, Detail: detail}
}
func failed(name, detail string) verifyCheck {
	return verifyCheck{Name: name, OK: false, Detail: detail}
}

// newestFirst groups manifests by source, newest snapshot first. Incomplete snapshots are ignored.
func newestFirst(ms []*snapshot.Manifest) map[snapshot.SourceInfo][]*snapshot.Manifest {
	by := map[snapshot.SourceInfo][]*snapshot.Manifest{}

	for _, m := range ms {
		if m.IncompleteReason != "" || m.RootEntry == nil {
			continue
		}

		by[m.Source] = append(by[m.Source], m)
	}

	for _, l := range by {
		sort.Slice(l, func(i, j int) bool { return l[i].StartTime.ToTime().After(l[j].StartTime.ToTime()) })
	}

	return by
}

func sortedSources[T any](by map[snapshot.SourceInfo]T) []snapshot.SourceInfo {
	srcs := make([]snapshot.SourceInfo, 0, len(by))
	for s := range by {
		srcs = append(srcs, s)
	}

	sort.Slice(srcs, func(i, j int) bool { return srcs[i].String() < srcs[j].String() })

	return srcs
}

// freshnessLimit is how old the newest snapshot of a source may be before it is reported, from its schedule:
// twice the interval plus half an hour (never less than the default), a day and two hours for fixed times of
// day or cron schedules, and a week and a day for manual snapshots.
func freshnessLimit(p policy.SchedulingPolicy) time.Duration {
	switch {
	case p.IntervalSeconds > 0:
		return max(verifyMaxSnapshotAge, 2*time.Duration(p.IntervalSeconds)*time.Second+30*time.Minute)
	case len(p.TimesOfDay) > 0 || len(p.Cron) > 0:
		return 26 * time.Hour
	default:
		// Explicit Manual and a source left at the zero-value SchedulingPolicy{} (no interval, no times of
		// day, no cron, Manual never explicitly set) both mean the same thing in practice: nothing runs
		// automatically. Before this, only explicit Manual got the lenient 8-day grace; a source that was
		// simply never given a schedule fell through to the 3-hour default meant for a scheduled-but-broken
		// source, nagging every few hours about a target that was never going to snapshot on its own.
		return 8 * 24 * time.Hour
	}
}

// limitFor returns the freshness limit of a source, following its current schedule.
func (v *verifier) limitFor(src snapshot.SourceInfo) time.Duration {
	if sm, ok := v.srv.snapshotAllSourceManagers(v.id)[src]; ok {
		return freshnessLimit(sm.Status().SchedulingPolicy)
	}

	return verifyMaxSnapshotAge
}

// lastRunFor returns when a source's scheduler last finished a snapshot attempt successfully, saved or not
// -- IgnoreIdenticalSnapshots can finish a run without saving a new manifest. Zero when unknown.
func (v *verifier) lastRunFor(src snapshot.SourceInfo) time.Time {
	if sm, ok := v.srv.snapshotAllSourceManagers(v.id)[src]; ok {
		t, _ := sm.lastRun()
		return t
	}

	return time.Time{}
}

// checkFreshness fails when the newest snapshot of a source is older than the limit for that source. A
// source whose schedule keeps running but keeps finding nothing new to capture (IgnoreIdenticalSnapshots)
// counts as fresh too: lastRun advances on every successful run, saved or not, so age is measured from
// whichever is newer, the last saved snapshot or the last run.
// humanizeDuration formats d coarsely -- days+hours, hours+minutes, or minutes alone -- instead of Go's
// own Duration.String(), which nobody reads at a glance past an hour or two ("the 80h20m0s is terrible
// feedback", confirmed directly by the user looking at this exact check's banner text).
func humanizeDuration(d time.Duration) string {
	if d < time.Minute {
		return "under a minute"
	}

	if d < time.Hour {
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}

	if d < 24*time.Hour {
		h := int(d / time.Hour)
		if m := int(d%time.Hour) / int(time.Minute); m > 0 {
			return fmt.Sprintf("%d h %d min", h, m)
		}

		return fmt.Sprintf("%d h", h)
	}

	days := int(d / (24 * time.Hour))
	if hours := int(d%(24*time.Hour)) / int(time.Hour); hours > 0 {
		return fmt.Sprintf("%d d %d h", days, hours)
	}

	return fmt.Sprintf("%d d", days)
}

func checkFreshness(now time.Time, by map[snapshot.SourceInfo][]*snapshot.Manifest, limit func(snapshot.SourceInfo) time.Duration, lastRun func(snapshot.SourceInfo) time.Time, recentFailures []taskstore.TaskFailure) verifyCheck {
	const name = checkRecent

	if len(by) == 0 {
		if len(recentFailures) > 0 {
			return failed(name, "there are no snapshots -- the most recent attempt failed, see \"Snapshots finish without error\"")
		}

		return failed(name, "there are no snapshots")
	}

	var bad []string

	var badSources []snapshot.SourceInfo

	var items []serverapi.VerifyItem

	for _, src := range sortedSources(by) {
		basis := by[src][0].StartTime.ToTime()
		if lr := lastRun(src); lr.After(basis) {
			basis = lr
		}

		age := now.Sub(basis)
		if age > limit(src) {
			bad = append(bad, fmt.Sprintf("%v: newest snapshot is %v old", src.Path, humanizeDuration(age)))
			badSources = append(badSources, src)

			reason := fmt.Sprintf("newest snapshot is %v old, expected within %v", humanizeDuration(age), humanizeDuration(limit(src)))
			if why := lastFailureOf(recentFailures, src); why != "" {
				reason += "; the last attempt failed: " + why
			}

			items = append(items, serverapi.VerifyItem{Source: src.Path, Reason: reason})
		}
	}

	if len(bad) > 0 {
		c := failed(name, strings.Join(bad, "; "))
		c.Sources = badSources
		c.Items = items

		return c
	}

	return passed(name, fmt.Sprintf("newest snapshot of each of %d sources is recent enough for its schedule", len(by)))
}

// failedFiles counts the files a snapshot could not back up, not counting those hidden by ignore rules.
func failedFiles(m *snapshot.Manifest, ignored *rules.Store) int {
	if m.RootEntry == nil || m.RootEntry.DirSummary == nil {
		return 0
	}

	return max(0, int(m.RootEntry.DirSummary.FatalErrorCount)-ignoredFailures(ignored, m.Source.Path, m.RootEntry.DirSummary))
}

// ignoredFailures counts the recorded failed entries of a snapshot that ignore rules hide.
func ignoredFailures(ignored *rules.Store, source string, sum *fs.DirectorySummary) int {
	if sum == nil {
		return 0
	}

	var fails []rules.Failure
	for _, e := range sum.FailedEntries {
		fails = append(fails, rules.Failure{Path: e.EntryPath, Error: e.Error})
	}

	return ignored.CountIgnored(source, fails)
}

// checkFailedFiles fails when the newest snapshot of a source skipped many files, or many more than the
// snapshot before it (this is what losing a permission looks like: the snapshot still "succeeds").
func checkFailedFiles(by map[snapshot.SourceInfo][]*snapshot.Manifest, ignored *rules.Store) verifyCheck {
	const name = checkFailedFilesName

	var bad []string

	var badSources []snapshot.SourceInfo

	var items []serverapi.VerifyItem

	for _, src := range sortedSources(by) {
		l := by[src]
		newest := failedFiles(l[0], ignored)

		prev := newest
		if len(l) > 1 {
			prev = failedFiles(l[1], ignored)
		}

		switch {
		case newest > verifyMaxFailedFiles:
			bad = append(bad, fmt.Sprintf("%v: %d files could not be backed up (limit %d)", src.Path, newest, verifyMaxFailedFiles))
			badSources = append(badSources, src)
			items = append(items, serverapi.VerifyItem{Source: src.Path, Reason: fmt.Sprintf("%d files could not be backed up (limit %d)", newest, verifyMaxFailedFiles)})
		case newest > prev+verifyFailedFilesJump:
			bad = append(bad, fmt.Sprintf("%v: failed files went from %d to %d", src.Path, prev, newest))
			badSources = append(badSources, src)
			items = append(items, serverapi.VerifyItem{Source: src.Path, Reason: fmt.Sprintf("failed files went from %d to %d", prev, newest)})
		}
	}

	if len(bad) > 0 {
		c := failed(name, strings.Join(bad, "; "))
		c.Sources = badSources
		c.Items = items

		return c
	}

	return passed(name, "failed files are within limits")
}

// recentTaskFailuresForRepo returns repoID's own entries from h.RecentTaskFailures(), and whether that query
// was even possible -- available is false when h is nil (TaskHistory not wired in) or the query itself
// failed, as opposed to a true, successful empty result (no failures). checkFreshness's zero-manifest
// wording and taskFailureCheck both treat "not available" as "say nothing extra", never as "no failures".
func recentTaskFailuresForRepo(h *taskstore.Store, repoID string) (failures []taskstore.TaskFailure, available bool) {
	if h == nil {
		return nil, false
	}

	all, err := h.RecentTaskFailures()
	if err != nil {
		return nil, false
	}

	for _, f := range all {
		if f.RepoID == repoID {
			failures = append(failures, f)
		}
	}

	return failures, true
}

// dropRetryingSources removes a source's past failure the moment a new attempt against it is already
// running -- otherwise "the most recent attempt failed" (both this check's own message and
// checkFreshness's zero-manifest wording) keeps reading as current for as long as that retry takes, even
// though the retry is already doing exactly what the check would otherwise be telling the user to do.
// Once the retry itself finishes, RecentTaskFailures naturally reflects its real outcome either way.
func dropRetryingSources(failures []taskstore.TaskFailure, managers map[snapshot.SourceInfo]*sourceManager) []taskstore.TaskFailure {
	out := failures[:0:0]

	for _, f := range failures {
		if sm, ok := managers[parseSource(f.Source)]; ok && sm.Status().Status == "UPLOADING" {
			continue
		}

		out = append(out, f)
	}

	return out
}

// taskFailureReason is f's error, prefixed to say so when it was a cancellation (the stall watchdog, or a
// user Stop) rather than the attempt simply erroring out on its own -- shared by taskFailureCheck and
// handleSourcesList's own per-source LastAttemptError.
// lastFailureOf is why the newest snapshot attempt of src failed, or "" when it didn't (or there is no record).
func lastFailureOf(failures []taskstore.TaskFailure, src snapshot.SourceInfo) string {
	for _, f := range failures {
		if parseSource(f.Source).Path == src.Path {
			return taskFailureReason(f)
		}
	}

	return ""
}

func taskFailureReason(f taskstore.TaskFailure) string {
	if f.Status == "CANCELED" {
		return "canceled: " + f.Error
	}

	return f.Error
}

// taskFailureCheck fails when this repo's newest Snapshot attempt against some source ended FAILED or
// CANCELED rather than actually finishing -- the one failure mode checkFreshness can miss entirely, since a
// source with no schedule has no cadence to go stale against, so its one manual attempt failing outright
// would otherwise show up nowhere. Self-clearing: see taskstore.RecentTaskFailures.
func taskFailureCheck(failures []taskstore.TaskFailure, available bool) (verifyCheck, bool) {
	if !available {
		return verifyCheck{}, false
	}

	var bad []string

	var badSources []snapshot.SourceInfo

	var items []serverapi.VerifyItem

	for _, f := range failures {
		src := parseSource(f.Source)
		bad = append(bad, fmt.Sprintf("%v: %v", src.Path, taskFailureReason(f)))
		badSources = append(badSources, src)
		items = append(items, serverapi.VerifyItem{Source: src.Path, Reason: "the last attempt failed: " + taskFailureReason(f)})
	}

	if len(bad) == 0 {
		return passed(checkNoTaskFailure, "no failed snapshot attempts"), true
	}

	sort.Strings(bad)

	c := failed(checkNoTaskFailure, strings.Join(bad, "; "))
	c.Sources = badSources
	c.Items = items

	return c, true
}

// quickChecks are the checks that only read snapshot manifests, plus recentFailures (task history, not a
// manifest, but already loaded once per run by the caller -- see checkFreshness's zero-manifest wording).
func quickChecks(now time.Time, ms []*snapshot.Manifest, checkAge bool, limit func(snapshot.SourceInfo) time.Duration, lastRun func(snapshot.SourceInfo) time.Time, ignored *rules.Store, recentFailures []taskstore.TaskFailure) []verifyCheck {
	by := newestFirst(ms)

	var checks []verifyCheck

	if checkAge {
		checks = append(checks, checkFreshness(now, by, limit, lastRun, recentFailures))
	}

	return append(checks, checkFailedFiles(by, ignored))
}

// entryAt follows the slash separated relative path below root.
func entryAt(ctx context.Context, root fs.Directory, rel string) (fs.Entry, error) {
	var cur fs.Entry = root

	for _, part := range strings.Split(rel, "/") {
		d, ok := cur.(fs.Directory)
		if !ok {
			return nil, errors.Errorf("%q is not a directory", part)
		}

		e, err := d.Child(ctx, part)
		if err != nil {
			return nil, errors.Wrapf(err, "unable to find %q", part)
		}

		cur = e
	}

	return cur, nil
}

func hashFile(ctx context.Context, f fs.File) (sum [sha256.Size]byte, n int64, err error) {
	r, err := f.Open(ctx)
	if err != nil {
		return sum, 0, errors.Wrap(err, "unable to open")
	}

	defer r.Close() //nolint:errcheck

	h := sha256.New()

	n, err = io.Copy(h, r)
	if err != nil {
		return sum, n, errors.Wrap(err, "unable to read")
	}

	copy(sum[:], h.Sum(nil))

	return sum, n, nil
}

// verifier runs the health checks of one connected repository.
type verifier struct {
	id  string
	srv *Server
	rep repo.Repository

	cancel context.CancelFunc
	wg     sync.WaitGroup

	runMu sync.Mutex // serializes check runs

	mu sync.Mutex
	// +checklocks:mu
	status serverapi.VerifyStatus
	// the latest result of every check, so the results of the daily full check stay visible between runs.
	// +checklocks:mu
	known map[string]verifyCheck
	// +checklocks:mu
	lastSignature string
	// +checklocks:mu
	// dismissed maps a check's name to the checkSignature it had when the user dismissed it from the
	// banner; cleared the moment that check passes again, so a later, new failure is never permanently
	// hidden by a stale entry.
	dismissed map[string]string
	// +checklocks:mu
	lastNotified time.Time
	// +checklocks:mu
	deepRunning bool
}

// persistedVerifier is what survives a restart: the latest result of every check and what was last reported,
// so the page is not empty after a start and an alert already sent is not sent again.
type persistedVerifier struct {
	Checks        []verifyCheck     `json:"checks"`
	State         string            `json:"state"`
	Since         time.Time         `json:"since"`
	LastSignature string            `json:"lastSignature"`
	LastNotified  time.Time         `json:"lastNotified"`
	Dismissed     map[string]string `json:"dismissed,omitempty"`
}

// verifierStateKey is this blob's key in Options.LocalDB's local_state table. One key shared by every
// connected repo, same as before the db migration -- stateFile() never scoped this by repo id either.
const verifierStateKey = "verifier_state"

func (v *verifier) loadState(ctx context.Context) {
	db := v.srv.options.LocalDB
	if db == nil {
		return
	}

	b, ok, err := db.GetState(verifierStateKey)
	if err != nil {
		userLog(ctx).Errorf("unable to read the health check state: %v", err)
		return
	}

	if !ok {
		return
	}

	var p persistedVerifier
	if err := json.Unmarshal(b, &p); err != nil {
		userLog(ctx).Errorf("ignoring damaged health check state: %v", err)
		return
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	for _, c := range p.Checks {
		if isKnownCheck(c.Name) {
			v.known[c.Name] = c
		}
	}

	v.status.Checks = sortedChecks(v.known)
	v.status.State = p.State
	v.status.Since = p.Since
	v.lastSignature = p.LastSignature
	v.lastNotified = p.LastNotified
	v.dismissed = p.Dismissed
}

func (v *verifier) saveState(ctx context.Context, p persistedVerifier) {
	db := v.srv.options.LocalDB
	if db == nil {
		return
	}

	b, err := json.Marshal(p)
	if err != nil {
		return
	}

	if err := db.SetState(verifierStateKey, b); err != nil {
		userLog(ctx).Errorf("unable to save the health check state: %v", err)
	}
}

func sortedChecks(known map[string]verifyCheck) []verifyCheck {
	all := make([]verifyCheck, 0, len(known))
	for _, c := range known {
		all = append(all, c)
	}

	sort.Slice(all, func(i, j int) bool {
		if ri, rj := checkRank(all[i].Name), checkRank(all[j].Name); ri != rj {
			return ri < rj
		}

		return all[i].Name < all[j].Name
	})

	return all
}

func startVerifier(ctx context.Context, srv *Server, id string, rep repo.Repository) *verifier {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))

	v := &verifier{id: id, srv: srv, rep: rep, cancel: cancel, known: map[string]verifyCheck{}}

	v.status = serverapi.VerifyStatus{Enabled: true, State: "unknown"}

	v.loadState(ctx)

	// a restart (or a deploy) must not trigger another full check: continue from the last recorded one.
	if tasks, _, err := srv.taskmgr.QueryTasks(ctx, uitask.TaskQuery{Kind: "Verify", Limit: 20}); err == nil {
		if end, id, ok := latestDeepRun(tasks); ok {
			v.status.LastDeep = &end
			v.status.LastDeepTaskID = id
		}
	}

	v.wg.Add(1)

	go func() {
		defer v.wg.Done()

		v.loop(ctx)
	}()

	return v
}

// latestDeepRun finds the end of the newest finished full check among Verify tasks (newest first).
// Tasks recorded for a problem found by a quick check are not full checks.
func latestDeepRun(tasks []uitask.Info) (end time.Time, taskID string, ok bool) {
	for _, t := range tasks {
		if t.EndTime == nil || strings.Contains(t.Description, "problem found") {
			continue
		}

		if !ok || t.EndTime.After(end) {
			end, taskID, ok = *t.EndTime, t.TaskID, true
		}
	}

	return end, taskID, ok
}

// quietVerifierLogs stops the verifier from logging a line for every object it checks, which would fill the
// task log and push out the errors.
func quietVerifierLogs(ctx context.Context) context.Context {
	quiet := logging.Module("verifier")(ctx).Desugar().WithOptions(zap.IncreaseLevel(zapcore.InfoLevel)).Sugar()

	return logging.WithLogger(ctx, func(module string) logging.Logger {
		if module == "verifier" {
			return quiet
		}

		return logging.Module(module)(ctx)
	})
}

func (v *verifier) stop() {
	v.cancel()
	v.wg.Wait()
}

func (v *verifier) loop(ctx context.Context) {
	// first look soon after start, so a broken state is reported without waiting a full interval.
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		v.tick(ctx)
		timer.Reset(verifyQuickInterval)
	}
}

func (v *verifier) tick(ctx context.Context) {
	now := clock.Now()

	v.mu.Lock()
	due := deepDue(now, v.status.LastDeep)
	v.mu.Unlock()

	// the daily check is a long read of the repository, so it waits for the same power/lid gate a scheduled
	// snapshot does (Server.stableDeferralReason). While held back the cheap check below still runs, and
	// the next tick (verifyQuickInterval) asks again. Confirmed 2026-01-01: this check started in a
	// lid-closed, on-battery DarkWake with no gate at all and was canceled when the Mac went back to sleep.
	if shouldRunDeepCheck(due, v.srv.stableDeferralReason) {
		v.runDeep(ctx, "scheduled")
		return
	}

	v.runQuick(ctx)
}

// deepDue reports whether the full check should run now: never run yet, a day has passed and it is the
// early morning (when the machine is mostly idle), or it is long overdue because the Mac was off or
// asleep during every early morning.
func deepDue(now time.Time, last *time.Time) bool {
	if last == nil {
		return true
	}

	since := now.Sub(*last)

	return since >= verifyDeepOverdue || (since >= verifyDeepEvery && now.Hour() >= verifyDeepHour && now.Hour() < verifyDeepHour+6)
}

func (v *verifier) loadManifests(ctx context.Context) ([]*snapshot.Manifest, error) {
	ids, err := snapshot.ListSnapshotManifests(ctx, v.rep, nil, nil)
	if err != nil {
		return nil, errors.Wrap(err, "unable to list snapshots")
	}

	ms, err := snapshot.LoadSnapshots(ctx, v.rep, ids)

	return ms, errors.Wrap(err, "unable to load snapshots")
}

// localOnly keeps the snapshots made by this machine.
func (v *verifier) localOnly(ms []*snapshot.Manifest) []*snapshot.Manifest {
	h := v.rep.ClientOptions().Hostname

	var out []*snapshot.Manifest

	for _, m := range ms {
		if m.Source.Host == h {
			out = append(out, m)
		}
	}

	return out
}

// isRetired reports whether src was deliberately unassigned from repoID with "keep snapshots" (see
// taskstore.Retire). Its manifests and policy are left in place on purpose, so loadManifests/
// exclusionSources would otherwise keep finding it and the health checks would nag about it forever --
// the exact source of a real incident where a retired source kept showing as overdue/exclusion-drifted
// with a "Snapshot now" action that no longer did anything, since it has no live sourceManager.
func isRetired(srv *Server, repoID string, src snapshot.SourceInfo) bool {
	if srv.options.LocalDB == nil {
		return false
	}

	retired, err := srv.options.LocalDB.IsRetired(repoID, src.String())

	return err == nil && retired
}

// excludeRetired drops any manifest whose source has been retired from this repo -- see isRetired.
func (v *verifier) excludeRetired(ms []*snapshot.Manifest) []*snapshot.Manifest {
	out := make([]*snapshot.Manifest, 0, len(ms))

	for _, m := range ms {
		if !isRetired(v.srv, v.id, m.Source) {
			out = append(out, m)
		}
	}

	return out
}

// recentCheckOverride decides what the "Snapshots are recent" check should report, without running the
// real freshness check at all, when something already fully explains why a source hasn't snapshotted --
// returning skip=true in that case. Two such reasons, checked in order:
//
//  1. deferReason, when non-empty, means Server.deferralReason is itself currently holding every local
//     source's scheduled snapshot/verify back (lid closed in a power state keepAwake can't override) --
//     the very thing that would otherwise make a snapshot look stale here. That is an intentional,
//     already-explained wait, not a problem to report or notify about: it would look identical to a
//     genuinely broken source that stopped snapshotting on its own. Confirmed live 2026-11-26: deferring
//     overnight tripped the real freshness check three times and sent four real notifications (Mac
//     notification center + email) for backups that were paused on purpose, not broken.
//  2. Otherwise, the post-wake/start grace period (Server.wokeUntil): the environment may not be ready yet
//     for the first scheduled snapshot since a start or a real sleep/wake.
//
// When neither applies, skip is false and the caller runs the real check instead.
func recentCheckOverride(now, graceUntil time.Time, deferReason string) (c verifyCheck, skip bool) {
	switch {
	case deferReason != "":
		return passed(checkRecent, "deferred: "+deferReason), true
	case now.Before(graceUntil):
		return passed(checkRecent, "not checked yet: waits until "+graceUntil.Local().Format("3:04 PM")+" for the first hourly snapshot after a start or wake"), true
	default:
		return verifyCheck{}, false
	}
}

func (v *verifier) quick(ctx context.Context) ([]verifyCheck, []*snapshot.Manifest) {
	ms, err := v.loadManifests(ctx)
	if err != nil {
		return []verifyCheck{failed(checkReadable, err.Error())}, nil
	}

	ms = v.excludeRetired(v.localOnly(ms))

	graceUntil := v.srv.wokeUntil()
	now := clock.Now()
	deferReason := v.srv.deferralReason()

	checks := []verifyCheck{passed(checkReadable, fmt.Sprintf("%d snapshots from %d sources", len(ms), len(newestFirst(ms))))}

	recentFailures, failuresAvailable := recentTaskFailuresForRepo(v.srv.options.TaskHistory, v.id)
	recentFailures = dropRetryingSources(recentFailures, v.srv.snapshotAllSourceManagers(v.id))

	checkAge := true
	if c, skip := recentCheckOverride(now, graceUntil, deferReason); skip {
		checks = append(checks, c)
		checkAge = false
	}

	checks = append(checks, quickChecks(now, ms, checkAge, v.limitFor, v.lastRunFor, v.srv.rules, recentFailures)...)

	if c, ok := taskFailureCheck(recentFailures, failuresAvailable); ok {
		checks = append(checks, c)
	}

	if c, ok := v.verifiedCheck(); ok {
		checks = append(checks, c)
	}

	return checks, ms
}

// runQuick runs the cheap checks. A task is only recorded when the outcome changes.
func (v *verifier) runQuick(ctx context.Context) {
	v.runMu.Lock()
	defer v.runMu.Unlock()

	checks, _ := v.quick(ctx)
	v.finish(ctx, checks, false)
}

// runCancelable derives a cancelable context from ctx and registers its cancel func with ctrl, then runs fn
// against that derived context -- so the task manager's own stall watchdog (uitask_manager.go's
// watchForStall) actually has something to cancel. Without this, ctrl.OnCancel has nothing registered: the
// watchdog can still mark the task CANCELING, but fn's own blocking storage calls, holding the plain ctx
// that was passed in, never see that and keep running to completion regardless -- only reporting CANCELED
// once they happen to finish on their own. Confirmed live 2026-11-27: a deep health check canceled at the
// 30s stall mark sat showing CANCELING for 18 more minutes while its own nested verifies (a real connection,
// recovered by then) ran to a normal SUCCESS underneath it. This is the same fix runSnapshotVerify
// (snapshot_verify_run.go) already applies to its own task.
func runCancelable[T any](ctx context.Context, ctrl uitask.Controller, fn func(ctx context.Context) T) T {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ctrl.OnCancel(cancel)

	return fn(ctx)
}

// runDeep runs all checks as a recorded task.
func (v *verifier) runDeep(ctx context.Context, why string) {
	v.mu.Lock()
	if v.deepRunning {
		v.mu.Unlock()
		return
	}

	v.deepRunning = true
	v.mu.Unlock()

	defer func() {
		v.mu.Lock()
		v.deepRunning = false
		v.mu.Unlock()
	}()

	v.runMu.Lock()
	defer v.runMu.Unlock()

	// a sleeping Mac drops the NAS connection and the check stalls for the whole nap
	defer v.srv.keepAwake(ctx)()

	var checks []verifyCheck

	taskID := ""

	//nolint:errcheck // a failed check is reported through the checks, the task error only marks the task FAILED
	_ = v.srv.taskmgr.Run(ctx, v.id, "Verify", "Backup health check ("+why+")", func(ctx context.Context, ctrl uitask.Controller) error {
		taskID = ctrl.CurrentTaskID()
		checks = runCancelable(ctx, ctrl, func(ctx context.Context) []verifyCheck { return v.deepChecks(ctx, ctrl) })

		for _, c := range checks {
			if c.OK {
				userLog(ctx).Infof("PASS  %v: %v", c.Name, c.Detail)
			} else {
				userLog(ctx).Errorf("FAIL  %v: %v", c.Name, c.Detail)
			}
		}

		if bad := taskErrorSummary(checks); bad != "" {
			return errors.New(bad)
		}

		return nil
	})

	now := clock.Now()

	v.mu.Lock()
	v.status.LastDeep = &now
	v.status.LastDeepTaskID = taskID
	v.mu.Unlock()

	v.finish(ctx, checks, true)
}

func (v *verifier) deepChecks(ctx context.Context, ctrl uitask.Controller) []verifyCheck {
	checks, ms := v.quick(ctx)
	if ms == nil {
		return checks
	}

	latest := map[snapshot.SourceInfo]*snapshot.Manifest{}

	for src, l := range newestFirst(ms) {
		latest[src] = l[0]
	}

	if len(latest) == 0 {
		return checks
	}

	ctrl.ReportProgressInfo("verifying any source with nothing recent")
	v.ensureBaselineVerified(ctx, latest)

	// the rollup check v.quick() just computed may already be stale: the baseline verifies above just wrote
	// fresh taskstore rows after it ran.
	checks, _ = v.quick(ctx)

	return checks
}

// ensureBaselineVerified guarantees every source has at least one recorded read-back within the rollup
// window (verifyNewDataWindow), queuing one through the exact same path manual, post-snapshot and scheduled
// Verify already share (runQueuedVerifyOnce) -- replacing what used to be the deep check's own private
// reimplementation (sampleVerifyEach), invisible to the collision-guard registry. A source already covered
// by its own schedule or policy in that window is left alone, and one already queued or running elsewhere
// is skipped (runQueuedVerifyOnce's own collision guard), not treated as a failure of this check.
func (v *verifier) ensureBaselineVerified(ctx context.Context, latest map[snapshot.SourceInfo]*snapshot.Manifest) {
	h := v.srv.options.TaskHistory
	if h == nil {
		return
	}

	since := clock.Now().Add(-verifyNewDataWindow)

	for _, src := range sortedSources(latest) {
		if last, ok, err := h.LastVerificationOfSource(v.id, src.String(), taskstore.VerifyModeSample); err == nil && ok && last.After(since) {
			continue
		}

		if err := v.srv.runQueuedVerifyOnce(ctx, v.id, v.rep, latest[src], taskstore.VerifyModeSample, verifySamplePercent); err != nil {
			userLog(ctx).Infof("baseline verify of %v skipped: %v", src.Path, err)
		}
	}
}

// verifiedCheck reports the rollup of every recorded read-back (new-data, sample, or full, at any percent)
// in the last day: failing when any of them found data that doesn't come back correctly. It merges what
// used to be two separate checks -- the automatic post-snapshot read-back (mode "new") and the deep check's
// own sample run -- into one, now that ensureBaselineVerified's baseline read goes through the same shared
// path as every other verify instead of a private copy. Left out when nothing has been checked at all --
// AfterSnapshotVerify and VerifySchedulingPolicy are both per-source policy settings (snapshot/policy), not
// a single server-wide switch, so "checked at all" is the only signal left to decide whether this is worth
// a row.
func (v *verifier) verifiedCheck() (verifyCheck, bool) {
	h := v.srv.options.TaskHistory
	if h == nil {
		return verifyCheck{}, false
	}

	since := clock.Now().Add(-verifyNewDataWindow)

	total, bad, err := h.VerificationCounts(v.id, since)
	if err != nil {
		return failed(checkVerified, "unable to read the results: "+err.Error()), true
	}

	switch {
	case total == 0:
		return verifyCheck{}, false
	case bad > 0:
		return v.verifiedFailure(h, since, bad, total), true
	default:
		return passed(checkVerified, fmt.Sprintf("%d read-backs in the last 24 hours, all the data checked reads back", total)), true
	}
}

// verifiedFailure names the source(s) and snapshot(s) behind a failing verifiedCheck instead of only
// counting them, and -- when there's exactly one -- links to its failure list.
func (v *verifier) verifiedFailure(h *taskstore.Store, since time.Time, bad, total int64) verifyCheck {
	detail := fmt.Sprintf("%d of %d read-backs in the last 24 hours found data that does not read back", bad, total)

	failing, err := h.FailingVerificationsSince(v.id, since)
	if err != nil || len(failing) == 0 {
		return failed(checkVerified, detail+" (History page, Verified column)")
	}

	named := make([]string, 0, len(failing))
	sources := make([]snapshot.SourceInfo, 0, len(failing))

	for _, f := range failing {
		named = append(named, fmt.Sprintf("%v (%v)", shortSourcePath(f.Source), f.FinishedAt.Local().Format("Jan 2, 3:04 PM")))
		sources = append(sources, parseSource(f.Source))
	}

	check := failed(checkVerified, detail+": "+strings.Join(named, ", "))
	check.Sources = sources

	if len(failing) == 1 {
		check.VerificationID = failing[0].ID
		check.FailureCount = int(failing[0].ErrorCount)

		if fs, err := h.VerificationFailures(failing[0].ID, verifyCheckFailuresListed); err == nil {
			for _, f := range fs {
				check.Failures = append(check.Failures, serverapi.VerifyFailure{Path: f.Path, Error: f.Error})
			}
		}
	}

	return check
}

// shortSourcePath is the path out of a source written as user@host:/path.
func shortSourcePath(s string) string {
	if i := strings.IndexByte(s, ':'); i >= 0 {
		return s[i+1:]
	}

	return s
}

// checkSignature is what failedSummary uses to detect a real change. It is the check's Detail for every
// check except checkRecent, whose Detail embeds a rounded age that drifts every quick tick even when
// nothing about the failure actually changed -- there, it's the sorted list of affected sources instead, so
// a reminder isn't mistaken for a change every 10 minutes.
func checkSignature(c verifyCheck) string {
	if c.Name != checkRecent {
		return c.Detail
	}

	paths := make([]string, len(c.Sources))
	for i, s := range c.Sources {
		paths[i] = s.Host + ":" + s.Path
	}

	sort.Strings(paths)

	return strings.Join(paths, ",")
}

func failedSummary(checks []verifyCheck) string {
	var bad []string

	for _, c := range checks {
		if !c.OK {
			bad = append(bad, c.Name+": "+checkSignature(c))
		}
	}

	return strings.Join(bad, "; ")
}

// taskErrorSummary is what a Verify task's own error says: the failing checks by name only, so it stays
// short and reads well in the Tasks list. The full detail for each is already in the task's log lines.
func taskErrorSummary(checks []verifyCheck) string {
	var names []string

	for _, c := range checks {
		if !c.OK {
			names = append(names, c.Name)
		}
	}

	return strings.Join(names, "; ")
}

// failingSourceCounters flags the Tasks list with every source named by a currently-failing check -- the
// same "report a fact as a counter" idiom source_manager.go already uses for "No changes", so the Tasks page
// can show a real Src chip for a task whose own description has no source in it (see tasks.js:taskSource).
func failingSourceCounters(checks []verifyCheck) map[string]uitask.CounterValue {
	seen := map[string]bool{}
	counters := map[string]uitask.CounterValue{}

	for _, c := range checks {
		if c.OK {
			continue
		}

		for _, src := range c.Sources {
			// matches the GUI's sourceString() convention (user@host:path) so the Tasks page can parse it
			// with the same helper used everywhere else, rather than a one-off format.
			key := "Source: " + src.UserName + "@" + src.Host + ":" + src.Path
			if !seen[key] {
				seen[key] = true
				counters[key] = uitask.NoticeCounter(1)
			}
		}
	}

	return counters
}

// finish stores the outcome and sends notifications when it changed (or as a reminder while it persists).
func (v *verifier) finish(ctx context.Context, checks []verifyCheck, deep bool) {
	now := clock.Now()

	v.mu.Lock()

	if v.known == nil {
		v.known = map[string]verifyCheck{}
	}

	for _, c := range checks {
		c.CheckedAt = now
		v.known[c.Name] = c
	}

	checks = sortedChecks(v.known)
	bad := failedSummary(checks)

	for _, c := range checks {
		if c.OK {
			delete(v.dismissed, c.Name)
		}
	}

	prevState := v.status.State
	prevSig := v.lastSignature

	v.status.Checks = checks
	v.status.LastRun = &now
	v.status.Enabled = true

	if bad == "" {
		v.status.State = "ok"
		v.status.Since = now
		v.lastSignature = ""
	} else {
		v.status.State = "failing"

		if prevState != "failing" {
			v.status.Since = now
		}

		v.lastSignature = bad
	}

	remind := bad != "" && prevSig == bad && now.Sub(v.lastNotified) >= verifyRemindEvery
	changed := bad != prevSig
	notifyNow := (bad != "" && (changed || remind)) || (bad == "" && prevState == "failing")

	if notifyNow {
		v.lastNotified = now
	}

	since := v.status.Since
	deepTask := v.status.LastDeepTaskID
	saved := persistedVerifier{
		Checks: checks, State: v.status.State, Since: v.status.Since,
		LastSignature: v.lastSignature, LastNotified: v.lastNotified, Dismissed: v.dismissed,
	}

	v.mu.Unlock()

	v.saveState(ctx, saved)

	ev := notifyhub.Event{ID: notifyhub.EventHealth, RepoID: v.id, Since: since, Recovered: bad == ""}

	ev.TargetName = v.srv.repoDisplayName(v.id)

	for _, c := range checks {
		if !c.OK {
			code := healthCheckCode(c.Name)
			ev.Checks = append(ev.Checks, code)
			ev.Problems = append(ev.Problems, healthProblemOf(code, c))
		}
	}

	if bad == "" {
		if notifyNow {
			userLog(ctx).Infof("verifier: healthy again")
			v.srv.emit(ctx, ev)
		}

		return
	}

	// a failure found by a quick check, outside a recorded task, gets its own task so the details stay in
	// the task history.
	if notifyNow {
		if !deep {
			//nolint:errcheck
			_ = v.srv.taskmgr.Run(ctx, v.id, "Verify", "Backup health check (problem found)", func(ctx context.Context, ctrl uitask.Controller) error {
				ctrl.ReportCounters(failingSourceCounters(checks))

				for _, c := range checks {
					if c.OK {
						continue
					}

					userLog(ctx).Errorf("FAIL  %v: %v", c.Name, c.Detail)

					// a full check's result stays in force until the next full check, so say when it ran
					if age := now.Sub(c.CheckedAt); age > 2*verifyQuickInterval {
						userLog(ctx).Errorf("      this result is from the check at %v (%v ago), not from this run", c.CheckedAt.Local().Format("Jan 2, 3:04 PM"), age.Round(time.Minute))
					}

					if c.VerificationID != 0 {
						userLog(ctx).Errorf("      verification #%d has all %d failing files", c.VerificationID, c.FailureCount)
					}

					for _, f := range c.Failures {
						userLog(ctx).Errorf("      %v: %v", f.Path, f.Error)
					}

					if len(c.Failures) == 0 && c.FailureCount == 0 && deepTask != "" {
						userLog(ctx).Errorf("      no file list was kept; see the full check task %v", deepTask)
					}
				}

				return errors.New(taskErrorSummary(checks))
			})
		}

		userLog(ctx).Warnf("verifier: %v", bad)
	}

	// reported on every run while it lasts: the notification hub sends it once per repeat period to each
	// destination, and at once when the set of failing checks changes.
	v.srv.emit(ctx, ev)
}

// healthProblemOf is what an alert says about a failing check: which sources, and why for each, or the check's
// own one-line detail when it isn't about particular sources.
func healthProblemOf(code notifyhub.HealthCheck, c verifyCheck) notifyhub.HealthProblem {
	p := notifyhub.HealthProblem{Check: code}

	for _, it := range c.Items {
		p.Items = append(p.Items, notifyhub.HealthItem{Source: it.Source, Reason: it.Reason})
	}

	if len(p.Items) == 0 && c.Detail != "" {
		p.Items = []notifyhub.HealthItem{{Reason: c.Detail}}
	}

	return p
}

// healthCheckCode maps a check to the code notifications use, so no detail text can reach a message.
func healthCheckCode(name string) notifyhub.HealthCheck {
	switch name {
	case checkReadable:
		return notifyhub.CheckReadable
	case checkRecent:
		return notifyhub.CheckRecent
	case checkFailedFilesName:
		return notifyhub.CheckSkips
	case checkVerified:
		return notifyhub.CheckSample
	case checkNoTaskFailure:
		return notifyhub.CheckFailing
	}

	return notifyhub.CheckReadable
}

// clearIfVerified clears a failed "data verifies" check once every source's newest snapshot has been
// verified, whatever the mode, since the check failed and nothing verified since has failed. Without it only the
// next full check could clear the failure, and a person who had just verified the snapshots saw it stay.
func (v *verifier) clearIfVerified(ctx context.Context) {
	v.mu.Lock()
	old, known := v.known[checkVerified]
	v.mu.Unlock()

	h := v.srv.options.TaskHistory
	if !known || old.OK || h == nil || v.rep == nil {
		return
	}

	ms, err := v.loadManifests(ctx)
	if err != nil {
		return
	}

	newest := newestFirst(v.localOnly(ms))
	if len(newest) == 0 {
		return
	}

	for _, l := range newest {
		got, err := h.LatestVerifications([]string{string(l[0].ID)})
		if err != nil {
			return
		}

		good := false

		for _, g := range got {
			if !g.FinishedAt.After(old.CheckedAt) {
				continue
			}

			if !g.OK {
				return
			}

			good = true
		}

		if !good {
			return
		}
	}

	v.finish(ctx, []verifyCheck{passed(checkVerified, "cleared: the newest snapshot of every source was verified after this check failed")}, false)
}

func (v *verifier) getStatus() serverapi.VerifyStatus {
	v.mu.Lock()
	defer v.mu.Unlock()

	st := v.status
	st.Checks = append([]verifyCheck(nil), st.Checks...)
	st.DeepRunning = v.deepRunning

	for i, c := range st.Checks {
		// an explicit presence check matters here: a check with no Sources signs as "", which must never be
		// confused with "not dismissed" (map access alone returns "" for an absent key too).
		if sig, dismissed := v.dismissed[c.Name]; !c.OK && dismissed && sig == checkSignature(c) {
			st.Checks[i].Dismissed = true
		}
	}

	return st
}

// dismiss hides each named failing check from the banner until its outcome actually changes or clears --
// finish() clears the entry itself the moment the check passes again.
func (v *verifier) dismiss(ctx context.Context, names []string) {
	v.mu.Lock()

	if v.dismissed == nil {
		v.dismissed = map[string]string{}
	}

	for _, name := range names {
		if c, ok := v.known[name]; ok && !c.OK {
			v.dismissed[name] = checkSignature(c)
		}
	}

	saved := persistedVerifier{
		Checks: sortedChecks(v.known), State: v.status.State, Since: v.status.Since,
		LastSignature: v.lastSignature, LastNotified: v.lastNotified, Dismissed: v.dismissed,
	}

	v.mu.Unlock()

	v.saveState(ctx, saved)
}
