package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func manifestAt(src snapshot.SourceInfo, start time.Time, failed int) *snapshot.Manifest {
	return &snapshot.Manifest{
		Source:    src,
		StartTime: fs.UTCTimestamp(start.UnixNano()),
		RootEntry: &snapshot.DirEntry{DirSummary: &fs.DirectorySummary{FatalErrorCount: failed}},
	}
}

func defaultLimit(snapshot.SourceInfo) time.Duration { return verifyMaxSnapshotAge }

// noRun is a lastRun func reporting no known run for any source, so checkFreshness falls back to the
// manifest-only age -- what every test that isn't specifically about IgnoreIdenticalSnapshots wants.
func noRun(snapshot.SourceInfo) time.Time { return time.Time{} }

func TestFreshnessLimitFollowsTheSchedule(t *testing.T) {
	sec := func(d time.Duration) int64 { return int64(d / time.Second) }

	for _, tc := range []struct {
		name string
		pol  policy.SchedulingPolicy
		want time.Duration
	}{
		{"hourly keeps the default", policy.SchedulingPolicy{IntervalSeconds: sec(time.Hour)}, 3 * time.Hour},
		{"every 10 minutes keeps the default", policy.SchedulingPolicy{IntervalSeconds: sec(10 * time.Minute)}, 3 * time.Hour},
		{"every 6 hours", policy.SchedulingPolicy{IntervalSeconds: sec(6 * time.Hour)}, 12*time.Hour + 30*time.Minute},
		{"daily", policy.SchedulingPolicy{IntervalSeconds: sec(24 * time.Hour)}, 48*time.Hour + 30*time.Minute},
		{"every 3 days", policy.SchedulingPolicy{IntervalSeconds: sec(72 * time.Hour)}, 144*time.Hour + 30*time.Minute},
		{"times of day", policy.SchedulingPolicy{TimesOfDay: []policy.TimeOfDay{{Hour: 17}}}, 26 * time.Hour},
		{"cron", policy.SchedulingPolicy{Cron: []string{"0 17 * * *"}}, 26 * time.Hour},
		{"manual", policy.SchedulingPolicy{Manual: true}, 8 * 24 * time.Hour},
		{"nothing set is the same as manual", policy.SchedulingPolicy{}, 8 * 24 * time.Hour},
	} {
		require.Equal(t, tc.want, freshnessLimit(tc.pol), tc.name)
	}
}

func TestADailySourceIsNotStaleAfterThreeHours(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	hourly := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/hourly"}
	daily := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/daily"}

	limits := map[snapshot.SourceInfo]time.Duration{hourly: 3 * time.Hour, daily: 48*time.Hour + 30*time.Minute}
	limit := func(s snapshot.SourceInfo) time.Duration { return limits[s] }

	by := newestFirst([]*snapshot.Manifest{manifestAt(hourly, now.Add(-time.Hour), 0), manifestAt(daily, now.Add(-30*time.Hour), 0)})
	require.True(t, checkFreshness(now, by, limit, noRun, nil).OK)

	by = newestFirst([]*snapshot.Manifest{manifestAt(hourly, now.Add(-time.Hour), 0), manifestAt(daily, now.Add(-50*time.Hour), 0)})
	c := checkFreshness(now, by, limit, noRun, nil)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "/daily")
	require.NotContains(t, c.Detail, "/hourly")
	require.Equal(t, []snapshot.SourceInfo{daily}, c.Sources)
}

func TestVerifyCheckFreshness(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	home := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/home"}
	apps := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/Apps"}

	fresh := newestFirst([]*snapshot.Manifest{manifestAt(home, now.Add(-30*time.Minute), 0), manifestAt(apps, now.Add(-2*time.Hour), 0)})
	require.True(t, checkFreshness(now, fresh, defaultLimit, noRun, nil).OK)

	// only the newest snapshot of a source counts
	old := newestFirst([]*snapshot.Manifest{manifestAt(home, now.Add(-30*time.Minute), 0), manifestAt(home, now.Add(-9*time.Hour), 0)})
	require.True(t, checkFreshness(now, old, defaultLimit, noRun, nil).OK)

	stale := newestFirst([]*snapshot.Manifest{manifestAt(home, now.Add(-30*time.Minute), 0), manifestAt(apps, now.Add(-5*time.Hour), 0)})
	c := checkFreshness(now, stale, defaultLimit, noRun, nil)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "/Apps")
	require.NotContains(t, c.Detail, "/home")
	require.Equal(t, []snapshot.SourceInfo{apps}, c.Sources)

	require.False(t, checkFreshness(now, newestFirst(nil), defaultLimit, noRun, nil).OK, "no snapshots at all is a failure")
	require.Equal(t, "there are no snapshots", checkFreshness(now, newestFirst(nil), defaultLimit, noRun, nil).Detail)

	// when a recent attempt actually failed, say so instead of the bare "there are no snapshots" --
	// otherwise this reads as "nothing has ever been tried" when the real story is "it was tried and broke".
	failures := []taskstore.TaskFailure{{RepoID: "r", Source: "u@h:/home", Status: "CANCELED", Error: "no response from storage for 30s"}}
	withFailure := checkFreshness(now, newestFirst(nil), defaultLimit, noRun, failures)
	require.False(t, withFailure.OK)
	require.Contains(t, withFailure.Detail, "the most recent attempt failed")

	// incomplete snapshots are not counted as recent
	inc := manifestAt(home, now.Add(-10*time.Minute), 0)
	inc.IncompleteReason = "checkpoint"
	require.False(t, checkFreshness(now, newestFirst([]*snapshot.Manifest{inc}), defaultLimit, noRun, nil).OK)
}

// TestVerifyCheckFreshnessCountsASuccessfulSkipAsARun covers IgnoreIdenticalSnapshots: a source whose
// schedule keeps running but finds nothing new to capture never saves a new manifest, so the freshness check
// must fall back to lastRun instead of judging staleness off the manifest alone.
func TestVerifyCheckFreshnessCountsASuccessfulSkipAsARun(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	home := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/home"}

	// the only saved manifest is old enough to be stale on its own...
	by := newestFirst([]*snapshot.Manifest{manifestAt(home, now.Add(-9*time.Hour), 0)})

	// ...but the schedule has kept running since then, just finding nothing new to save each time.
	lastRun := func(snapshot.SourceInfo) time.Time { return now.Add(-20 * time.Minute) }

	c := checkFreshness(now, by, defaultLimit, lastRun, nil)
	require.True(t, c.OK, "a successful skip-as-unchanged run counts as the schedule working, not as staleness")

	// a schedule that really has stopped (lastRun is older than the limit too) is still caught
	stopped := func(snapshot.SourceInfo) time.Time { return now.Add(-9 * time.Hour) }
	require.False(t, checkFreshness(now, by, defaultLimit, stopped, nil).OK)
}

func TestVerifyCheckFailedFiles(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	home := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/home"}

	check := func(failedFiles ...int) verifyCheck {
		var ms []*snapshot.Manifest
		for i, f := range failedFiles { // first argument is the oldest
			ms = append(ms, manifestAt(home, now.Add(time.Duration(i)*time.Hour), f))
		}

		return checkFailedFiles(newestFirst(ms), nil)
	}

	require.True(t, check(0, 0, 0).OK)
	require.True(t, check(6, 6).OK)
	require.True(t, check(0, 4).OK, "a few new failures are only visible in the task history")

	// losing Full Disk Access: 0 -> 144
	c := check(0, 144)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "144")
	require.Equal(t, []snapshot.SourceInfo{home}, c.Sources)

	require.False(t, check(40, 40).OK, "constantly high is still reported")
	require.False(t, check(2, 15).OK, "a jump over the previous snapshot is reported")
	require.True(t, check(144, 0).OK, "improvement is fine")
}

func TestRecentTaskFailureCheck(t *testing.T) {
	dir := t.TempDir()

	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	const repoID = "repo-a"

	start := func(seq int, status uitask.Status) uitask.Info {
		return uitask.Info{TaskID: uitask.FormatTaskID(seq), RepoID: repoID, Kind: "Snapshot", Status: status, StartTime: time.Now()}
	}

	check := func() (verifyCheck, bool) {
		failures, available := recentTaskFailuresForRepo(db, repoID)
		return taskFailureCheck(failures, available)
	}

	// no tasks at all yet: still a pass, not an error.
	c, ok := check()
	require.True(t, ok)
	require.True(t, c.OK)

	// a FAILED attempt against /home.
	info := start(1, uitask.StatusRunning)
	require.NoError(t, db.TaskStarted(info))
	info.Status = uitask.StatusFailed
	end := info.StartTime.Add(time.Second)
	info.EndTime = &end
	info.ErrorMessage = "dial tcp: no route to host"
	require.NoError(t, db.TaskFinished(info, nil))
	require.NoError(t, db.RecordSnapshotResult("1", taskstore.SnapshotResult{Source: "u@h:/home"}))

	c, ok = check()
	require.True(t, ok)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "/home")
	require.Contains(t, c.Detail, "no route to host")
	require.Equal(t, []snapshot.SourceInfo{{UserName: "u", Host: "h", Path: "/home"}}, c.Sources)

	// a later success against the same source clears it.
	info2 := start(2, uitask.StatusRunning)
	info2.TaskID = uitask.FormatTaskID(2)
	require.NoError(t, db.TaskStarted(info2))
	info2.Status = uitask.StatusSuccess
	end2 := info2.StartTime.Add(time.Second)
	info2.EndTime = &end2
	require.NoError(t, db.TaskFinished(info2, nil))
	require.NoError(t, db.RecordSnapshotResult("2", taskstore.SnapshotResult{Source: "u@h:/home"}))

	c, ok = check()
	require.True(t, ok)
	require.True(t, c.OK)

	// a repo with no TaskHistory at all: not an error, just unavailable.
	_, available := recentTaskFailuresForRepo(nil, repoID)
	require.False(t, available)
}

func TestVerifyQuickChecksSkipsFreshnessDuringGrace(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	home := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/home"}
	ms := []*snapshot.Manifest{manifestAt(home, now.Add(-8*time.Hour), 0)}

	require.Len(t, quickChecks(now, ms, true, defaultLimit, noRun, nil, nil), 2)
	require.False(t, quickChecks(now, ms, true, defaultLimit, noRun, nil, nil)[0].OK)
	require.Len(t, quickChecks(now, ms, false, defaultLimit, noRun, nil, nil), 1)
}

// TestRecentCheckOverrideDefersInsteadOfFailing is the regression test for notifying about a stale backup
// that is actually just the lid-closed scheduling gate (Server.deferralReason) holding it back on purpose:
// confirmed live 2026-11-26, an overnight lid-closed/battery stretch tripped the real freshness check three
// times and sent four real notifications (Mac + email) for backups that were paused, not broken. A
// deferReason always wins over the grace period (both can't really coincide, but the real check -- the
// "not deferred" case below -- must still run once neither explanation applies).
func TestRecentCheckOverrideDefersInsteadOfFailing(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)

	c, skip := recentCheckOverride(now, time.Time{}, "Lid closed on battery -- deferred until the lid opens or it's plugged in.")
	require.True(t, skip, "a current deferral must stop the real check from running at all")
	require.True(t, c.OK, "a deferral is not a problem")
	require.Contains(t, c.Detail, "deferred: Lid closed")

	c, skip = recentCheckOverride(now, now.Add(time.Minute), "")
	require.True(t, skip, "the post-wake/start grace period still applies with no deferral")
	require.True(t, c.OK)
	require.Contains(t, c.Detail, "not checked yet")

	// a deferral in force during the grace period is reported as a deferral, not a grace-period wait
	c, skip = recentCheckOverride(now, now.Add(time.Minute), "Lid closed on battery -- deferred until the lid opens or it's plugged in.")
	require.True(t, skip)
	require.Contains(t, c.Detail, "deferred:")

	_, skip = recentCheckOverride(now, time.Time{}, "")
	require.False(t, skip, "neither reason applies -- the real freshness check must run")
}

// stubCancelController is the minimal uitask.Controller a runCancelable test needs: just enough to capture
// the cancel func OnCancel registers (on registered, a buffered channel so the registering goroutine never
// blocks on it), so the test can invoke that func directly -- the same way the real task manager's stall
// watchdog (uitask_manager.go's watchForStall) would, without waiting on a real stall timer.
type stubCancelController struct {
	registered chan func()
}

func newStubCancelController() *stubCancelController {
	return &stubCancelController{registered: make(chan func(), 1)}
}

func (s *stubCancelController) CurrentTaskID() string                         { return "t1" }
func (s *stubCancelController) OnCancel(f context.CancelFunc)                 { s.registered <- func() { f() } }
func (s *stubCancelController) ReportCounters(map[string]uitask.CounterValue) {}
func (s *stubCancelController) ReportProgressInfo(string)                     {}

// TestRunCancelableActuallyCancelsTheDerivedContext is the regression test for a deep health check that
// used to ignore a stall cancellation entirely: ctrl.OnCancel is the only thing that wires a cancel signal
// to anything, and runDeep's task closure never called it, so the task manager's stall watchdog could mark
// the task CANCELING but had nothing to actually cancel -- the task's own blocking storage calls kept
// running on the original, never-canceled ctx, and only reported CANCELED once they finished on their own.
// Confirmed live 2026-11-27: a deep check canceled at the 30s stall mark sat showing CANCELING for 18 more
// minutes while its own nested verifies (a real connection, recovered by then) ran a normal SUCCESS
// underneath it. runCancelable fixes this the same way runSnapshotVerify (snapshot_verify_run.go) already
// does for its own task: derive a cancelable context from ctx and register its cancel func with ctrl, so fn
// actually sees the cancellation.
func TestRunCancelableActuallyCancelsTheDerivedContext(t *testing.T) {
	ctrl := newStubCancelController()
	done := make(chan struct{})

	go func() {
		runCancelable(context.Background(), ctrl, func(ctx context.Context) any {
			<-ctx.Done()
			close(done)
			return nil
		})
	}()

	select {
	case cancel := <-ctrl.registered:
		cancel()
	case <-time.After(time.Second):
		t.Fatal("runCancelable never registered a cancel func with ctrl.OnCancel")
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("fn's context was never canceled even though ctrl's registered cancel func was called")
	}
}

type recordingNotifier struct{ got []string }

func (r *recordingNotifier) Emit(_ context.Context, e notifyhub.Event) {
	title, body := notifyhub.Render(e)
	r.got = append(r.got, title+": "+body)
}

func TestVerifierReportsEveryFailingRunAndTheRecoveryOnce(t *testing.T) {
	n := &recordingNotifier{}
	v := &verifier{srv: &Server{notifier: n}}
	v.status.State = "unknown"

	ctx := context.Background()
	good := []verifyCheck{passed(checkRecent, "ok")}
	bad := []verifyCheck{failed(checkRecent, "broken")}

	v.finish(ctx, good, true)
	require.Empty(t, n.got, "a healthy start is silent")

	v.finish(ctx, bad, true)
	v.finish(ctx, bad, true)
	v.finish(ctx, bad, true)
	require.Len(t, n.got, 3, "reported while it lasts; the hub sends it once per repeat period")
	require.Contains(t, n.got[0], "Backup problem")
	require.Contains(t, n.got[0], "Snapshots are out of date")

	v.finish(ctx, []verifyCheck{failed(checkRecent, "broken"), failed(checkVerified, "also broken")}, true)
	require.Contains(t, n.got[3], "Stored data failed verification", "a different set of failing checks is reported as it is")

	allGood := []verifyCheck{passed(checkRecent, "ok"), passed(checkVerified, "ok")}
	v.finish(ctx, allGood, true)
	require.Len(t, n.got, 5)
	require.Contains(t, n.got[4], "healthy again")

	v.finish(ctx, allGood, true)
	require.Len(t, n.got, 5, "recovery is reported once")
	require.Equal(t, "ok", v.getStatus().State)
}

func TestLatestDeepRunSkipsProblemTasksAndRunningOnes(t *testing.T) {
	at := func(h int) *time.Time { x := time.Date(2026, 10, 22, h, 0, 0, 0, time.UTC); return &x }

	tasks := []uitask.Info{
		{TaskID: "5", Description: "Backup health check (problem found)", EndTime: at(11)},
		{TaskID: "4", Description: "Backup health check (manual)"}, // still running
		{TaskID: "3", Description: "Backup health check (scheduled)", EndTime: at(3)},
		{TaskID: "2", Description: "Backup health check (scheduled)", EndTime: at(1)},
	}

	end, id, ok := latestDeepRun(tasks)
	require.True(t, ok)
	require.Equal(t, "3", id)
	require.Equal(t, *at(3), end)

	_, _, ok = latestDeepRun(tasks[:2])
	require.False(t, ok)
}

func TestDeepDue(t *testing.T) {
	at := func(day, hour, min int) time.Time { return time.Date(2026, 10, day, hour, min, 0, 0, time.UTC) }
	last := func(day, hour, min int) *time.Time { x := at(day, hour, min); return &x }

	require.True(t, deepDue(at(22, 10, 0), nil), "never run")
	require.False(t, deepDue(at(23, 3, 0), last(22, 10, 4)), "17 hours since the last run")
	require.False(t, deepDue(at(23, 12, 0), last(22, 10, 4)), "a day later but not early morning")
	require.True(t, deepDue(at(24, 3, 10), last(22, 10, 4)), "the next early morning")
	require.True(t, deepDue(at(24, 3, 10), last(23, 3, 4)), "daily at the same time")
	require.True(t, deepDue(at(23, 21, 0), last(22, 3, 0)), "36 hours late runs at any hour")
}

// TestVerifierKeepsOptionalCheckResultsBetweenRuns covers checks that aren't always part of a given run --
// checkExclusions (only once rules are imported) and checkVerified (only once something's been checked) --
// staying visible with their last result when a later run doesn't recompute them, instead of vanishing.
func TestVerifierKeepsOptionalCheckResultsBetweenRuns(t *testing.T) {
	n := &recordingNotifier{}
	v := &verifier{srv: &Server{notifier: n}, known: map[string]verifyCheck{}}
	v.status.State = "unknown"

	ctx := context.Background()

	// a run where both optional checks are present
	v.finish(ctx, []verifyCheck{
		passed(checkRecent, "ok"),
		passed(checkExclusions, "3 rules, all in force"),
		passed(checkVerified, "7744 read-backs"),
	}, true)

	// a later run where neither is recomputed only reports the checks that ran
	v.finish(ctx, []verifyCheck{passed(checkReadable, "48 snapshots"), passed(checkRecent, "ok")}, false)

	st := v.getStatus()
	names := make([]string, 0, len(st.Checks))

	for _, c := range st.Checks {
		names = append(names, c.Name)
		require.False(t, c.CheckedAt.IsZero(), c.Name)
	}

	require.Equal(t, []string{checkReadable, checkRecent, checkExclusions, checkVerified}, names, "listed in a fixed order, optional checks' results kept")

	// a failed optional check stays failing until it's recomputed and passes; a run that leaves it out does not clear it
	v.finish(ctx, []verifyCheck{failed(checkVerified, "differs")}, true)
	v.finish(ctx, []verifyCheck{passed(checkReadable, "48 snapshots")}, false)
	require.Equal(t, "failing", v.getStatus().State)

	v.finish(ctx, []verifyCheck{passed(checkVerified, "matches")}, true)
	require.Equal(t, "ok", v.getStatus().State)
}

func TestVerifierStateSurvivesARestartWithoutRepeatingAlerts(t *testing.T) {
	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	n1 := &recordingNotifier{}
	v1 := &verifier{srv: &Server{options: Options{LocalDB: db}, notifier: n1}, known: map[string]verifyCheck{}}
	v1.status.State = "unknown"

	v1.finish(ctx, []verifyCheck{passed(checkExclusions, "3 rules, all in force"), failed(checkVerified, "differs")}, true)
	require.Len(t, n1.got, 1)

	// the server restarts, same db, fresh Server/verifier
	n2 := &recordingNotifier{}
	v2 := &verifier{srv: &Server{options: Options{LocalDB: db}, notifier: n2}, known: map[string]verifyCheck{}}
	v2.status.State = "unknown"
	v2.loadState(ctx)

	st := v2.getStatus()
	require.Equal(t, "failing", st.State)
	require.Len(t, st.Checks, 2, "the results of the last full check are shown after the restart")

	// the same problem is found again by the first quick run: it is reported again, and the hub's persistent
	// repeat state (tested there) keeps the destinations from being told twice
	v2.finish(ctx, []verifyCheck{passed(checkReadable, "48 snapshots")}, false)
	require.Len(t, n2.got, 1)
	require.Contains(t, n2.got[0], "Stored data failed verification")

	// damaged stored state is ignored
	require.NoError(t, db.SetState(verifierStateKey, []byte("{broken")))

	v3 := &verifier{srv: &Server{options: Options{LocalDB: db}, notifier: &recordingNotifier{}}, known: map[string]verifyCheck{}}
	v3.loadState(ctx)
	require.Empty(t, v3.getStatus().Checks)
}

// TestLoadStateDropsCheckNamesThisBuildNoLongerComputes covers a deploy that renames or removes a check
// (like checkNewData/checkSample/checkRestore merging into checkVerified): a persisted entry under the old
// name must not sit in v.known forever showing an ever-staler result nothing will ever refresh or clear.
func TestLoadStateDropsCheckNamesThisBuildNoLongerComputes(t *testing.T) {
	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	raw, err := json.Marshal(persistedVerifier{
		Checks: []verifyCheck{
			passed(checkReadable, "48 snapshots"),
			passed("A random file restores identically", "stale from a previous build"),
		},
		State: "ok",
	})
	require.NoError(t, err)
	require.NoError(t, db.SetState(verifierStateKey, raw))

	v := &verifier{srv: &Server{options: Options{LocalDB: db}}, known: map[string]verifyCheck{}}
	v.loadState(ctx)

	names := make([]string, 0, len(v.getStatus().Checks))
	for _, c := range v.getStatus().Checks {
		names = append(names, c.Name)
	}

	require.Equal(t, []string{checkReadable}, names, "the obsolete name is dropped on load, not kept forever")
}

func TestTaskErrorSummaryIsNamesOnlyUnlikeFailedSummary(t *testing.T) {
	checks := []verifyCheck{
		passed(checkReadable, "48 snapshots"),
		failed(checkFailedFilesName, "/home: failed files went from 2 to 15"),
		failed(checkVerified, "1 of 53 read-backs in the last 24 hours found data that does not read back: /Applications (Oct 26, 9:00 PM)"),
	}

	require.Equal(t,
		"Snapshots skip no unexpected files: /home: failed files went from 2 to 15; "+
			"Snapshot data verifies: 1 of 53 read-backs in the last 24 hours found data that does not read back: /Applications (Oct 26, 9:00 PM)",
		failedSummary(checks), "the full signature keeps every detail, so a notification still reflects a worsening failure")

	require.Equal(t, "Snapshots skip no unexpected files; Snapshot data verifies", taskErrorSummary(checks),
		"the task's own error is just the names, so it reads well in the Tasks list; the detail is already in the task's log lines")
}

// TestFailedSummarySignatureDoesNotDriftWithAge is the churn-bug fix: checkFreshness's Detail embeds the
// stale source's age rounded to the minute, which changes on every 10-minute quick tick even though nothing
// about the failure changed -- that used to defeat finish()'s "only notify when it changes" dedup and fire a
// new Tasks row every tick instead of the intended 12h reminder. The same source staying stale across two
// ticks must produce the same signature even though its Detail text (and thus age) differs.
func TestFailedSummarySignatureDoesNotDriftWithAge(t *testing.T) {
	apps := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/Applications"}

	tick1 := failed(checkRecent, "/Applications: newest snapshot is 16h0m0s old")
	tick1.Sources = []snapshot.SourceInfo{apps}

	tick2 := failed(checkRecent, "/Applications: newest snapshot is 16h10m0s old")
	tick2.Sources = []snapshot.SourceInfo{apps}

	require.Equal(t, failedSummary([]verifyCheck{tick1}), failedSummary([]verifyCheck{tick2}),
		"the same stale source 10 minutes later must keep the same signature despite the age text changing")

	// a genuinely different set of affected sources must still be treated as a change
	other := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/Users/markmalamut"}
	tick3 := failed(checkRecent, "/Applications: newest snapshot is 16h20m0s old; /Users/markmalamut: newest snapshot is 5h old")
	tick3.Sources = []snapshot.SourceInfo{apps, other}

	require.NotEqual(t, failedSummary([]verifyCheck{tick1}), failedSummary([]verifyCheck{tick3}),
		"a newly-affected source is a real change and must still be reported at once")
}

// TestVerifierChecksDismissHidesUntilItChangesOrClears covers the banner's per-check dismiss: hides a
// failing check from getStatus() until its signature changes or it passes again, and never permanently
// suppresses a later, different failure of the same check.
func TestVerifierChecksDismissHidesUntilItChangesOrClears(t *testing.T) {
	v := &verifier{srv: &Server{notifier: &recordingNotifier{}}, known: map[string]verifyCheck{}}
	v.status.State = "unknown"
	ctx := context.Background()

	stale := failed(checkRecent, "/Applications: newest snapshot is 16h old")
	stale.Sources = []snapshot.SourceInfo{{Host: "h", UserName: "u", Path: "/Applications"}}
	v.finish(ctx, []verifyCheck{stale}, true)

	st := v.getStatus()
	require.False(t, st.Checks[0].Dismissed)

	v.dismiss(ctx, []string{checkRecent})
	require.True(t, v.getStatus().Checks[0].Dismissed, "dismissed while the same failure persists")

	// the same failure again (e.g. the next quick tick) stays dismissed
	v.finish(ctx, []verifyCheck{stale}, true)
	require.True(t, v.getStatus().Checks[0].Dismissed)

	// a worsening/changed failure of the same check is not suppressed by the stale dismiss entry
	v.finish(ctx, []verifyCheck{failed(checkRecent, "/Applications: newest snapshot is 20h old; /home: newest snapshot is 9h old")}, true)
	require.False(t, v.getStatus().Checks[0].Dismissed, "a changed failure must not stay hidden behind an old dismiss")

	v.dismiss(ctx, []string{checkRecent})
	require.True(t, v.getStatus().Checks[0].Dismissed)

	// clearing drops the dismiss entry, so a brand new failure later is not hidden either
	v.finish(ctx, []verifyCheck{passed(checkRecent, "ok")}, true)
	v.finish(ctx, []verifyCheck{stale}, true)
	require.False(t, v.getStatus().Checks[0].Dismissed, "a failure after a real recovery must not stay hidden behind the old dismiss")
}

// TestProblemFoundTaskCountersNameTheFailingSource is step 5 of the Tasks-page redesign: the Tasks list has
// no other way to know which source a repo-wide "Backup health check" task is about, so finish() flags the
// task with a Source counter per affected source, the same idiom source_manager.go already uses for "No
// changes".
func TestProblemFoundTaskCountersNameTheFailingSource(t *testing.T) {
	s, _, _ := newHistoryServer(t)
	v := &verifier{id: LegacyRepoID, srv: s, known: map[string]verifyCheck{}}
	v.status.State = "unknown"

	ctx := context.Background()

	c := failed(checkRecent, "/Applications: newest snapshot is 16h old")
	c.Sources = []snapshot.SourceInfo{{Host: "host", UserName: "mark", Path: "/Applications"}}

	v.finish(ctx, []verifyCheck{c}, false)

	tasks, _, err := s.taskmgr.QueryTasks(ctx, uitask.TaskQuery{Kind: "Verify", Limit: 10})
	require.NoError(t, err)
	require.NotEmpty(t, tasks)
	require.Contains(t, tasks[0].Counters, "Source: mark@host:/Applications")
}

// An alert about a stale source has to say which folder and why: how old, what the limit was, and the last
// attempt's own error when that is what went wrong.
func TestStaleSourceItemsSayHowOldAndWhyTheLastAttemptFailed(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	docs := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/docs"}
	pics := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/pics"}

	by := newestFirst([]*snapshot.Manifest{manifestAt(docs, now.Add(-5*time.Hour), 0), manifestAt(pics, now.Add(-6*time.Hour), 0)})
	failures := []taskstore.TaskFailure{{Source: docs.String(), Status: "FAILED", Error: "no response from storage"}}

	c := checkFreshness(now, by, defaultLimit, noRun, failures)
	require.False(t, c.OK)
	require.Len(t, c.Items, 2)

	byPath := map[string]string{}
	for _, it := range c.Items {
		byPath[it.Source] = it.Reason
	}

	require.Contains(t, byPath["/docs"], "newest snapshot is 5 h old")
	require.Contains(t, byPath["/docs"], "the last attempt failed: no response from storage")
	require.Contains(t, byPath["/pics"], "newest snapshot is 6 h old")
	require.NotContains(t, byPath["/pics"], "last attempt failed")
}
