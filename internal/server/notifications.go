package server

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
)

// repoUnreachableAfter is how long the repository may fail to open before it is reported: a failed first
// attempt after a deploy is expected and retried.
var repoUnreachableAfter = 2 * time.Minute //nolint:gochecknoglobals

// repoUnreachableReport is how often an unreachable repository is reported while it lasts.
var repoUnreachableReport = 10 * time.Minute //nolint:gochecknoglobals

// eventSink receives what happened; the notification hub decides who hears about it.
type eventSink interface {
	Emit(ctx context.Context, e notifyhub.Event)
}

// repoDisplayName resolves repoID to its registered display name (e.g. "S3"), for a failure notification's
// message body (see notifyhub.Event.TargetName) -- "" if it can't be resolved (no registry, or repoID isn't
// registered), in which case the message falls back to its old, unqualified wording.
func (s *Server) repoDisplayName(repoID string) string {
	if s.options.LocalDB == nil {
		return ""
	}

	r, ok, err := s.options.LocalDB.GetRepo(repoID)
	if err != nil || !ok {
		return ""
	}

	return r.DisplayName
}

func notificationDestinationsFile(dir string) string {
	if dir == "" {
		return ""
	}

	return filepath.Join(dir, "notification-destinations.json")
}

// setupNotifications creates the hub that delivers events. Without a local state directory there is
// nowhere to keep destinations, so nothing is sent.
func (s *Server) setupNotifications(ctx context.Context) {
	file := notificationDestinationsFile(s.options.LocalStateDir)
	if file == "" {
		return
	}

	// the first start with destinations carries over what the health check did before: a macOS
	// notification, and an iMessage when a recipient was set.
	if prefs, err := getUIPreferencesOrEmpty(s); err == nil {
		if err := notifyhub.EnsureDefaults(file, prefs.VerifierIMessageTo); err != nil {
			userLog(ctx).Errorf("unable to create notification destinations: %v", err)
		}
	}

	if err := notifyhub.Upgrade(file); err != nil {
		userLog(ctx).Errorf("unable to upgrade notification destinations: %v", err)
	}

	// SystemProviders is the OS-specific driver layer (macOS notifications, iMessage -- no portable
	// equivalent); BuiltinProviders (SMTP email) works the same on every platform and is always available.
	providers := notifyhub.SystemProviders()
	if providers == nil {
		providers = map[string]notifyhub.Provider{}
	}

	for typ, p := range notifyhub.BuiltinProviders(file) {
		providers[typ] = p
	}

	h := &notifyhub.Hub{
		Path:      file,
		Providers: providers,
		Logf:      func(format string, args ...any) { userLog(ctx).Warnf(format, args...) },
		Digest:    s.buildSummary,
	}

	if history := s.options.TaskHistory; history != nil {
		h.State = history
		h.Repeat = history
		h.Record = func(e notifyhub.Entry) {
			err := history.RecordNotification(taskstore.NotificationEntry{
				SentAt: e.At, RepoID: e.RepoID, Destination: e.Destination, Event: e.Event, Mode: e.Mode, Status: e.Status, Attempts: e.Attempts, Error: e.Error,
			})
			if err != nil {
				userLog(ctx).Errorf("unable to record notification: %v", err)
			}
		}
	}

	s.notifyHub = h
	s.notifier = h
}

// emit reports an event. It never blocks and never fails the caller.
func (s *Server) emit(ctx context.Context, e notifyhub.Event) {
	if s.notifier != nil {
		s.notifier.Emit(ctx, e)
	}
}

// emitSnapshotSuccess tells destinations a snapshot completed: skipped files, if any, then completion. Only
// ever called when the attempt didn't fail -- see executeScheduledTask/emitTaskOutcome for the failure side,
// shared across Snapshot, Verify, and Maintenance.
func (s *Server) emitSnapshotSuccess(ctx context.Context, id, path string, failedFiles, totalFiles int64, elapsed time.Duration) {
	if failedFiles > 0 {
		s.emit(ctx, notifyhub.Event{ID: notifyhub.EventSkipped, RepoID: id, Source: path, Skipped: failedFiles, Files: totalFiles})
	}

	s.emit(ctx, notifyhub.Event{ID: notifyhub.EventDone, RepoID: id, Source: path, Files: totalFiles, Skipped: failedFiles, Elapsed: elapsed})
}

// emitTaskOutcome is the one failure-alert decision every kind of scheduled task shares: a Snapshot, a
// Verify, or a Maintenance run. e is the failure event this kind would send (EventFailed+Source for
// Snapshot, EventVerifyFailed+Source for Verify, EventMaint+ProblemMaintFailed+RepoID for Maintenance --
// callers build it because that shape differs by kind). Never fires when err is nil, when the attempt was
// canceled (by text or by ctx.Err()), during the post-sleep-wake grace window (the environment likely
// wasn't ready yet -- see watchForSleep/justWokeFromSleep), or while an automatic retry is still queued to
// fix this on its own (willExhaustRetriesOnFailure == false; Maintenance has no retry tier, per
// docs/retry-tiers.md, and always passes true). The failure is still recorded in Tasks history by the
// caller regardless -- only the proactive alert is held back.
func (s *Server) emitTaskOutcome(ctx context.Context, err error, willExhaustRetriesOnFailure bool, e notifyhub.Event) {
	if err == nil {
		return
	}

	if strings.Contains(err.Error(), "canceled") || ctx.Err() != nil || s.justWokeFromSleep() || !willExhaustRetriesOnFailure {
		return
	}

	// Reason is only meaningful for a bare task failure (Render's EventFailed/EventVerifyFailed cases are
	// the only ones that use it) -- EventMaint/EventWatchdog already carry their own Problem-specific
	// wording and must not pick up an unrelated attempt's raw error text.
	if e.ID == notifyhub.EventFailed || e.ID == notifyhub.EventVerifyFailed {
		e.Reason = err.Error()
	}

	s.emit(ctx, e)
}

// executeScheduledTask runs one scheduled attempt -- Snapshot, Verify, or Maintenance -- through the one
// shape all three share: keep the Mac awake for its duration, mark that an attempt is starting now (a no-op
// where the caller's own run function already does this itself, see runSnapshotTask), run it, then make the
// one shared alert decision on the result (emitTaskOutcome). Retry bookkeeping on the result -- TakeRetry,
// re-admission with backoff -- is taskScheduler.Execute's job now (task_scheduler.go), one level up from
// here; this only returns err for that purpose.
func (s *Server) executeScheduledTask(ctx context.Context, markAttempted func(), willExhaustRetriesOnFailure bool, attempt func(context.Context) error, failureEvent notifyhub.Event) error {
	defer s.keepAwake(ctx)()

	markAttempted()

	err := attempt(ctx)

	s.emitTaskOutcome(ctx, err, willExhaustRetriesOnFailure, failureEvent)

	return err
}

// parseSource reads a source written as user@host:/path (the form task history keeps) with Kopia's own parser, so
// there is one definition of what such a string means.
func parseSource(src string) snapshot.SourceInfo {
	si, err := snapshot.ParseSourceInfo(src, "", "")
	if err != nil {
		return snapshot.SourceInfo{Path: src}
	}

	return si
}

// sourcePath is the folder of a source written as user@host:/path, or the text itself when it has no user and host.
func sourcePath(src string) string {
	return parseSource(src).Path
}

// sourceUserHost is the user and host of a source written as user@host:/path.
func sourceUserHost(src string) (user, host string) {
	si := parseSource(src)

	return si.UserName, si.Host
}

// buildSummary collects what happened between from and to for a periodic summary, from the task history.
func (s *Server) buildSummary(_ context.Context, from, to time.Time, _ string) (notifyhub.Summary, error) {
	var sum notifyhub.Summary

	h := s.options.TaskHistory
	if h == nil {
		return sum, errors.New("no task history")
	}

	acts, err := h.SnapshotActivity(from, to)
	if err != nil {
		return sum, errors.Wrap(err, "snapshot activity")
	}

	for _, a := range acts {
		if a.Snapshots > 0 {
			sum.Sources = append(sum.Sources, notifyhub.SourceSummary{Source: sourcePath(a.Source), Snapshots: a.Snapshots, Files: a.Files})
		}

		sum.Failed += a.Failed
		sum.WithSkipped += a.WithSkipped
		sum.MostSkipped = max(sum.MostSkipped, a.MostSkipped)
	}

	if sum.MaintRuns, sum.MaintFailed, err = h.MaintenanceActivity(from, to); err != nil {
		return sum, errors.Wrap(err, "maintenance activity")
	}

	// the size and health across every connected target
	sum.Health = "not run"
	passed := false

	for _, id := range s.knownRepoIDs() {
		if usage, uerr := h.StorageUsageHistory(id, 500); uerr == nil && len(usage) > 0 {
			sum.HaveRepo = true
			sum.RepoBytes += usage[0].TotalBytes

			for _, u := range usage { // newest first: the first one at or before the start of the period
				if !u.ComputedAt.After(from) {
					sum.HaveGrowth = true
					sum.RepoGrowth += usage[0].TotalBytes - u.TotalBytes

					break
				}
			}
		}

		if v := s.currentVerifier(id); v != nil {
			if st := v.getStatus(); st.State == "failing" {
				sum.Health = "failing"
			} else if st.LastDeep != nil {
				passed = true
			}
		}
	}

	if sum.Health == "not run" && passed {
		sum.Health = "passed"
	}

	return sum, nil
}

// watchRepositoryOpen reports a repository that stays unreachable for longer than repoUnreachableAfter, and
// its recovery. The returned function ends the watch and reports whether the open succeeded.
func (s *Server) watchRepositoryOpen(ctx context.Context, id string) func(ok bool) {
	start := clock.Now()

	var reported atomic.Bool

	down := notifyhub.Event{ID: notifyhub.EventMaint, RepoID: id, Problem: notifyhub.ProblemRepoUnreachable, Since: start}

	// the failure is reported again while it lasts; each destination hears of it once per repeat period
	var tick *time.Ticker

	stop := make(chan struct{})

	t := time.AfterFunc(repoUnreachableAfter, func() {
		reported.Store(true)
		s.emit(ctx, down)

		tick = time.NewTicker(repoUnreachableReport)
		defer tick.Stop()

		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				s.emit(ctx, down)
			}
		}
	})

	return func(ok bool) {
		t.Stop()
		close(stop)

		if ok && reported.Load() {
			s.emit(ctx, notifyhub.Event{ID: notifyhub.EventMaint, RepoID: id, Problem: notifyhub.ProblemRepoUnreachable, Recovered: true})
		}
	}
}
