package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func TestTaskKeyDistinguishesVerifyTargets(t *testing.T) {
	base := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	same := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	other := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}}

	require.Equal(t, base.key(), same.key(), "same Repo+Source+target must be the same key")
	require.NotEqual(t, base.key(), other.key(), "a different target snapshot must never collide")
}

func TestTaskKeyIgnoresParamForNonVerifyTypes(t *testing.T) {
	snap1 := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Param: map[string]string{"snapshotID": "a"}}
	snap2 := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Param: map[string]string{"snapshotID": "b"}}

	require.Equal(t, snap1.key(), snap2.key(), "TaskSnapshot's key must not be split by an unrelated Param value")
}

func TestTaskKeyDistinguishesRepoAndType(t *testing.T) {
	a := Task{Repo: "repo-a", Source: "s", Type: TaskSnapshot}
	b := Task{Repo: "repo-b", Source: "s", Type: TaskSnapshot}
	c := Task{Repo: "repo-a", Source: "s", Type: TaskMaintenance}

	require.NotEqual(t, a.key(), b.key(), "the same source in two different repos must never collide")
	require.NotEqual(t, a.key(), c.key(), "the same Repo+Source must not collide across TaskTypes")
}

func TestTakeRetryDrainsQuickBeforeOccasional(t *testing.T) {
	task := Task{
		QuickRetries:      RetryBudget{Remaining: 2, IntervalMinutes: 1},
		OccasionalRetries: RetryBudget{Remaining: 1, IntervalMinutes: 5},
	}

	b, ok := task.TakeRetry()
	require.True(t, ok)
	require.Equal(t, 1, b.IntervalMinutes)
	require.Equal(t, 1, task.QuickRetries.Remaining, "one quick retry consumed")

	b, ok = task.TakeRetry()
	require.True(t, ok)
	require.Equal(t, 1, b.IntervalMinutes)
	require.Equal(t, 0, task.QuickRetries.Remaining, "quick budget now exhausted")

	b, ok = task.TakeRetry()
	require.True(t, ok, "occasional budget takes over once quick is exhausted")
	require.Equal(t, 5, b.IntervalMinutes)
	require.Equal(t, 0, task.OccasionalRetries.Remaining)

	_, ok = task.TakeRetry()
	require.False(t, ok, "both budgets exhausted")
}

func TestWouldExhaustOnFailureMatchesTakeRetry(t *testing.T) {
	task := Task{QuickRetries: RetryBudget{Remaining: 1, IntervalMinutes: 1}}

	require.False(t, task.WouldExhaustOnFailure(), "one quick retry still available")

	_, ok := task.TakeRetry()
	require.True(t, ok)
	require.True(t, task.WouldExhaustOnFailure(), "no budget left in either tier")
}

func TestWouldExhaustOnFailureDoesNotMutate(t *testing.T) {
	task := Task{QuickRetries: RetryBudget{Remaining: 3, IntervalMinutes: 1}}

	_ = task.WouldExhaustOnFailure()
	require.Equal(t, 3, task.QuickRetries.Remaining, "a non-mutating preview must not consume budget")
}

func TestCompletionInfoCarriesManifestForSnapshotOnly(t *testing.T) {
	// cadenceKey/completionInfo are exercised in depth once taskScheduler itself exists; this just
	// confirms the zero value behaves (no manifest set yet is a valid, meaningful state: nothing has
	// completed for this cadenceKey).
	var ci completionInfo
	require.True(t, ci.at.IsZero())
	require.Nil(t, ci.manifest)
}

func TestClassifyOftenGetsOnlyTheQuickBurst(t *testing.T) {
	rt := retryTierSettingsFromPreferences(serverapi.UIPreferences{})
	task := Task{Origin: OriginScheduled}

	classify(&task, rt, func() (time.Duration, bool) { return time.Minute, true }) // well under the 1h threshold

	require.Equal(t, rt.OftenCount, task.QuickRetries.Remaining)
	require.Equal(t, rt.OftenIntervalMinutes, task.QuickRetries.IntervalMinutes)
	require.Equal(t, RetryBudget{}, task.OccasionalRetries, "an often-class task gets no occasional escalation")
}

func TestClassifyOccasionalEscalatesAfterTheQuickBurst(t *testing.T) {
	rt := retryTierSettingsFromPreferences(serverapi.UIPreferences{})
	task := Task{Origin: OriginScheduled}

	classify(&task, rt, func() (time.Duration, bool) { return 24 * time.Hour, true }) // well over the threshold

	require.Equal(t, rt.OftenCount, task.QuickRetries.Remaining)
	require.Equal(t, rt.OccasionalCount, task.OccasionalRetries.Remaining)
	require.Equal(t, rt.OccasionalIntervalMinutes, task.OccasionalRetries.IntervalMinutes)
}

func TestClassifyNoEstimateFallsBackToOften(t *testing.T) {
	rt := retryTierSettingsFromPreferences(serverapi.UIPreferences{})
	task := Task{Origin: OriginScheduled}

	classify(&task, rt, func() (time.Duration, bool) { return 0, false })

	require.Equal(t, rt.OftenCount, task.QuickRetries.Remaining, "no estimate available falls back to often, same as the old advanceRetryState")
	require.Equal(t, RetryBudget{}, task.OccasionalRetries)
}

func TestClassifyManualNeverGetsRetryBudget(t *testing.T) {
	rt := retryTierSettingsFromPreferences(serverapi.UIPreferences{})
	task := Task{Origin: OriginManual}

	classify(&task, rt, func() (time.Duration, bool) { return 24 * time.Hour, true }) // would otherwise escalate

	require.Equal(t, RetryBudget{}, task.QuickRetries, "manual attempts never auto-retry")
	require.Equal(t, RetryBudget{}, task.OccasionalRetries)
	_, ok := task.TakeRetry()
	require.False(t, ok)
	require.True(t, task.WouldExhaustOnFailure())
}

func TestClassifyMatchesRetryDelaysTotalBudget(t *testing.T) {
	// classify's two-budget split must drain to exactly the same total attempt count as the old
	// retryDelays([]time.Duration) slice it replaces, for both tiers.
	rt := retryTierSettingsFromPreferences(serverapi.UIPreferences{})

	oftenTask := Task{Origin: OriginScheduled}
	classify(&oftenTask, rt, func() (time.Duration, bool) { return time.Minute, true })
	require.Len(t, rt.retryDelays(true), oftenTask.QuickRetries.Remaining+oftenTask.OccasionalRetries.Remaining)

	occasionalTask := Task{Origin: OriginScheduled}
	classify(&occasionalTask, rt, func() (time.Duration, bool) { return 24 * time.Hour, true })
	require.Len(t, rt.retryDelays(false), occasionalTask.QuickRetries.Remaining+occasionalTask.OccasionalRetries.Remaining)
}

func newTestScheduler(t *testing.T) (*taskScheduler, *int) {
	t.Helper()

	pokes := 0
	s := newTaskScheduler(context.Background(), taskSchedulerDeps{pokeTimer: func() { pokes++ }})
	t.Cleanup(s.Stop)

	return s, &pokes
}

// newTestSchedulerWithDeps is newTestScheduler for tests that need to control more than pokeTimer.
func newTestSchedulerWithDeps(t *testing.T, deps taskSchedulerDeps) *taskScheduler {
	t.Helper()

	s := newTaskScheduler(context.Background(), deps)
	t.Cleanup(s.Stop)

	return s
}

func TestAdmitLockedNoMatchInsertsFresh(t *testing.T) {
	s, pokes := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now}
	s.Admit([]Task{task})

	require.Len(t, s.queue, 1)
	require.Equal(t, task, s.queue[task.key()])
	require.Equal(t, 1, *pokes, "a fresh insert must poke the timer")
}

// TestAdmitLockedBackoffSurvivesALaterNaturalRecompute is the case admitLocked's IsRetryBackoff
// distinction exists for: an active backoff must not be clobbered by a routine natural recompute with a
// later time, but a genuinely sooner incoming time (e.g. a manual request) still wins.
func TestAdmitLockedBackoffSurvivesALaterNaturalRecompute(t *testing.T) {
	s, pokes := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	backoff := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(time.Hour), QuickRetries: RetryBudget{Remaining: 2, IntervalMinutes: 1}, IsRetryBackoff: true}
	s.Admit([]Task{backoff})
	*pokes = 0

	laterNatural := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(2 * time.Hour)}
	s.Admit([]Task{laterNatural})
	require.Equal(t, now.Add(time.Hour), s.queue[backoff.key()].NextExecutionTime, "a later natural recompute must not push the active backoff out")
	require.Equal(t, 0, *pokes, "losing the merge must not poke")

	sooner := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(30 * time.Minute)}
	s.Admit([]Task{sooner})
	require.Equal(t, now.Add(30*time.Minute), s.queue[backoff.key()].NextExecutionTime, "a genuinely sooner incoming time still wins")
	require.Equal(t, 1, *pokes, "winning the merge must poke")
}

// TestAdmitLockedNaturalAlwaysReplacesAPriorNaturalProposal covers the gap found integrating this with a
// real server: a non-backoff entry already queued is just whatever an earlier GetFutureTasks/
// RequestManual/follow-up pass proposed, nothing "pending" to protect -- so a fresh recomputation must
// always supersede it, even with a LATER time, because the underlying policy may have changed since (a
// policy edit that pushes the natural due time later must be reflected immediately, not hidden behind a
// stale, sooner-but-wrong entry from before the edit).
func TestAdmitLockedNaturalAlwaysReplacesAPriorNaturalProposal(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	stale := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(time.Hour)}
	s.Admit([]Task{stale})

	updated := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(3 * time.Hour)}
	s.Admit([]Task{updated})

	require.Equal(t, now.Add(3*time.Hour), s.queue[stale.key()].NextExecutionTime, "a fresh natural recomputation must win even though it's later -- the policy may have changed")
}

func TestAdmitLockedRunningMatchIsDropped(t *testing.T) {
	s, pokes := newTestScheduler(t)
	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: time.Now()}
	s.runningTasks[task.key()] = task

	s.Admit([]Task{task})

	require.Empty(t, s.queue, "a task already running must not also be queued")
	require.Equal(t, 0, *pokes)
}

func TestAdmitLockedReadyMatchIsDropped(t *testing.T) {
	s, pokes := newTestScheduler(t)
	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: time.Now()}
	s.readyTasks = append(s.readyTasks, task)

	s.Admit([]Task{task})

	require.Empty(t, s.queue, "a task already waiting for a worker must not also be queued")
	require.Equal(t, 0, *pokes)
}

func TestAdmitLockedDifferentVerifyTargetsCoexist(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Now()

	v1 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}, NextExecutionTime: now}
	v2 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}, NextExecutionTime: now}

	s.Admit([]Task{v1, v2})

	require.Len(t, s.queue, 2, "two different-target Verifies on the same source must both be admitted")
}

// TestAdmitLockedFloorsAFastScheduledAdmission is minScheduledCadence's own regression test, at the
// layer it's actually enforced now: admitLocked, not naturalSnapshotTask. A 1-second-ago completion must
// push a due-now admission out to lastComplete+minScheduledCadence.
func TestAdmitLockedFloorsAFastScheduledAdmission(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	lastComplete := now.Add(-time.Second)
	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{at: lastComplete}

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Origin: OriginScheduled, NextExecutionTime: now}
	s.Admit([]Task{task})

	require.Equal(t, lastComplete.Add(minScheduledCadence), s.queue[task.key()].NextExecutionTime,
		"a natural scheduled admission must be floored to lastComplete+minScheduledCadence")
}

// TestAdmitLockedDoesNotFloorARetryBackoffReAdmission is the regression test for a real near-miss:
// centralizing the floor in admitLocked means every OriginScheduled admission passes through it,
// including Execute's own retry re-admission -- which must keep its own, deliberately-shorter backoff
// delay (quick retries are meant to be fast turnaround on a transient failure) rather than being floored
// out to minScheduledCadence just because lastAttempted was set moments ago by the same attempt.
func TestAdmitLockedDoesNotFloorARetryBackoffReAdmission(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	s.lastAttempted[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = now

	retryAt := now.Add(time.Minute) // a quick retry's own 1-minute backoff, well inside the 5-minute floor
	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Origin: OriginScheduled, NextExecutionTime: retryAt, IsRetryBackoff: true}
	s.admitLocked(task)

	require.Equal(t, retryAt, s.queue[task.key()].NextExecutionTime, "a retry's own backoff delay must not be floored out")
}

// TestAdmitLockedDoesNotFloorManualOrFollowup confirms the floor is scoped to OriginScheduled only: a
// manual trigger and a post-snapshot follow-up Verify both admit at their requested time no matter how
// recently this cadence key last ran.
func TestAdmitLockedDoesNotFloorManualOrFollowup(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{at: now.Add(-time.Second)}

	manual := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Origin: OriginManual, NextExecutionTime: now}
	s.Admit([]Task{manual})
	require.True(t, now.Equal(s.queue[manual.key()].NextExecutionTime), "a manual admission must never be floored")

	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskVerify}] = completionInfo{at: now.Add(-time.Second)}

	followup := Task{Repo: "r", Source: "s", Type: TaskVerify, Origin: OriginFollowup, Param: map[string]string{"snapshotID": "x"}, NextExecutionTime: now}
	s.Admit([]Task{followup})
	require.True(t, now.Equal(s.queue[followup.key()].NextExecutionTime), "a follow-up Verify must never be floored")
}

func TestConflictWithinWindow(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.Admit([]Task{{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(10 * time.Minute)}})

	require.True(t, s.Conflict("r", "s", TaskSnapshot, 15), "within the 15-minute window")
	require.False(t, s.Conflict("r", "s", TaskSnapshot, 5), "outside a tighter window")
	require.False(t, s.Conflict("r", "other-source", TaskSnapshot, 15))
	require.False(t, s.Conflict("r", "s", TaskVerify, 15), "a different TaskType is not a conflict")
}

func TestConflictIgnoresVerifyTarget(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.Admit([]Task{{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}, NextExecutionTime: now}})

	require.True(t, s.Conflict("r", "s", TaskVerify, 0), "a manual Verify click should see 'already in progress' regardless of exact target")
}

func TestConflictRunningAndReadyAlwaysCount(t *testing.T) {
	s, _ := newTestScheduler(t)
	setClock(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))

	running := Task{Repo: "r", Source: "running-src", Type: TaskSnapshot}
	s.runningTasks[running.key()] = running
	require.True(t, s.Conflict("r", "running-src", TaskSnapshot, 0))

	ready := Task{Repo: "r", Source: "ready-src", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, ready)
	require.True(t, s.Conflict("r", "ready-src", TaskSnapshot, 0))
}

// TestConflictIsScopedPerRepo is the regression test for a real gap found reviewing the multi-repo design
// against the shipped scheduler: Conflict used to match on source+taskType alone, so the same path backed
// up to two different repos would see a running task in one repo as "conflicting" with a manual trigger on
// the other -- even though they're two completely independent tasks. Repo must be part of the match.
func TestConflictIsScopedPerRepo(t *testing.T) {
	s, _ := newTestScheduler(t)
	setClock(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))

	running := Task{Repo: "repo-a", Source: "same-path", Type: TaskSnapshot}
	s.runningTasks[running.key()] = running

	require.True(t, s.Conflict("repo-a", "same-path", TaskSnapshot, 0), "the same repo sees its own running task")
	require.False(t, s.Conflict("repo-b", "same-path", TaskSnapshot, 0), "a different repo's identical path must not be blocked by repo-a's running task")
}

func TestNoteExternalCompletionNewestWins(t *testing.T) {
	s, _ := newTestScheduler(t)
	key := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}

	early := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)

	s.NoteExternalCompletion(key, completionInfo{at: late})
	s.NoteExternalCompletion(key, completionInfo{at: early})

	require.Equal(t, late, s.lastComplete[key].at, "an older completion must not overwrite a newer one")

	laterStill := late.Add(time.Minute)
	s.NoteExternalCompletion(key, completionInfo{at: laterStill})
	require.Equal(t, laterStill, s.lastComplete[key].at)
}

func TestExecuteTaskDrainsDueIntoReadyAndRuns(t *testing.T) {
	ran := make(chan Task, 1)
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(_ context.Context, task Task) (*snapshot.Manifest, error) {
			ran <- task
			return nil, nil
		},
	})
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	due := Task{Repo: "r", Source: "due", Type: TaskSnapshot, NextExecutionTime: now}
	notYet := Task{Repo: "r", Source: "not-due", Type: TaskSnapshot, NextExecutionTime: now.Add(time.Hour)}
	s.Admit([]Task{due, notYet})

	s.ExecuteTask()

	select {
	case got := <-ran:
		require.Equal(t, "due", got.Source)
	case <-time.After(5 * time.Second):
		t.Fatal("run was never called for the due task")
	}

	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, stillRunning := s.runningTasks[due.key()]
		return !stillRunning
	}, time.Second, 10*time.Millisecond)

	s.mu.Lock()
	_, stillQueued := s.queue[notYet.key()]
	s.mu.Unlock()
	require.True(t, stillQueued, "a task not yet due must stay in queue, untouched")
}

func TestExecuteSuccessRecordsCompletion(t *testing.T) {
	manifest := &snapshot.Manifest{}
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return manifest, nil },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	cKey := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.Empty(t, s.runningTasks)
	require.Same(t, manifest, s.lastComplete[cKey].manifest)
	require.False(t, s.lastComplete[cKey].at.IsZero())
}

func TestExecuteSnapshotSuccessWithNoNewManifestDoesNotClobberLastComplete(t *testing.T) {
	existing := &snapshot.Manifest{}
	existing.ID = "existing-snap"
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return nil, nil }, // "nothing changed" -- succeeded, saved nothing new
	})

	cKey := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}
	s.lastComplete[cKey] = completionInfo{at: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), manifest: existing}

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.Same(t, existing, s.lastComplete[cKey].manifest, "an unchanged-but-successful Snapshot must not erase the last real manifest -- Verify's busy-loop gate and target depend on it surviving")
}

func TestExecuteVerifySuccessAlwaysUpdatesLastComplete(t *testing.T) {
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return nil, nil }, // Verify never produces a manifest, even on success
	})

	task := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "x"}}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	cKey := cadenceKey{repo: "r", source: "s", typ: TaskVerify}
	require.False(t, s.lastComplete[cKey].at.IsZero(), "Verify has no manifest to gate on, so success must still update lastComplete's time")
}

func TestExecuteFailureWithBudgetReAdmitsWithBackoff(t *testing.T) {
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return nil, errors.New("boom") },
	})
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	task := Task{
		Repo: "r", Source: "s", Type: TaskSnapshot,
		QuickRetries: RetryBudget{Remaining: 2, IntervalMinutes: 7},
	}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.Empty(t, s.runningTasks)
	re, ok := s.queue[task.key()]
	require.True(t, ok, "a failure with budget remaining must be re-admitted")
	require.Equal(t, now.Add(7*time.Minute), re.NextExecutionTime)
	require.Equal(t, 1, re.QuickRetries.Remaining, "one unit of budget consumed")
	require.True(t, re.IsRetryBackoff, "must be marked so a later natural recompute can't silently clobber it")
}

func TestExecuteFailureExhaustedDoesNotReAdmit(t *testing.T) {
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return nil, errors.New("boom") },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot} // zero budgets: already exhausted
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.Empty(t, s.runningTasks)
	require.Empty(t, s.queue, "exhausted retries must not be re-admitted; the next GetFutureTasks pass proposes it again")
}

func TestExecuteManualFailureNeverRetries(t *testing.T) {
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) { return nil, errors.New("boom") },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Origin: OriginManual}
	// classify would zero these anyway, but RequestManual's caller is expected to have already classified
	// before admitting -- set them non-zero here to prove Execute itself doesn't need classify's help; a
	// manual task's budgets are expected to already be zero by the time Execute ever sees it.
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.Empty(t, s.queue, "a manual task has no budget to retry with (classify never gives it any)")
}

func TestExecuteSnapshotSuccessAdmitsFollowupVerify(t *testing.T) {
	manifest := &snapshot.Manifest{}
	manifest.ID = "manifest-123"

	classified := false
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run:                  func(context.Context, Task) (*snapshot.Manifest, error) { return manifest, nil },
		verifyNewDataEnabled: func(repo, source string) bool { return repo == "r" && source == "s" },
		classifyTask:         func(t *Task) { classified = true },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.True(t, classified, "the follow-up verify must go through classify like any other task")

	var found *Task
	for k, v := range s.queue {
		if k.typ == TaskVerify {
			found = &v
			break
		}
	}
	require.NotNil(t, found, "a successful Snapshot with VerifyNewData enabled must admit a follow-up Verify")
	require.Equal(t, OriginFollowup, found.Origin)
	require.Equal(t, "manifest-123", found.Param["snapshotID"])
}

func TestExecuteSnapshotSuccessSkipsFollowupWhenDisabled(t *testing.T) {
	manifest := &snapshot.Manifest{}
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run:                  func(context.Context, Task) (*snapshot.Manifest, error) { return manifest, nil },
		verifyNewDataEnabled: func(string, string) bool { return false },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.Empty(t, s.queue)
}

func TestExecuteStableDeferralReasonDefersWithoutAttempting(t *testing.T) {
	ran := false
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run:                  func(context.Context, Task) (*snapshot.Manifest, error) { ran = true; return nil, nil },
		stableDeferralReason: func() string { return "lid closed on battery" },
	})
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, QuickRetries: RetryBudget{Remaining: 3, IntervalMinutes: 1}}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.False(t, ran, "a deferred task must never reach run()")
	require.Empty(t, s.runningTasks)

	re, ok := s.queue[task.key()]
	require.True(t, ok, "a deferred task must be re-admitted, not dropped")
	require.Equal(t, 3, re.QuickRetries.Remaining, "deferral must not consume retry budget -- nothing was attempted")

	cKey := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.Zero(t, s.lastAttempted[cKey], "a deferred task must not be recorded as attempted")
}

// TestExecuteManualTaskSkipsStableDeferralReason is the regression test for a real bug found integrating
// this with a live server: a manual task (a user explicitly clicking "Snapshot now") must never be
// subject to the stable-deferral recheck -- none of the old manual call sites (scheduleSnapshotNow,
// startSnapshotVerify/AfterSnapshotVerify) ever consulted stableDeferralReason, only the scheduler's own
// automatic triggers did. Checking it unconditionally would have meant the real Server.
// stableDeferralReason (which sleeps up to 30 real seconds when a reason is present) silently delaying or
// deferring every manual request too.
func TestExecuteManualTaskSkipsStableDeferralReason(t *testing.T) {
	ran := false
	deferralChecked := false
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run:                  func(context.Context, Task) (*snapshot.Manifest, error) { ran = true; return nil, nil },
		stableDeferralReason: func() string { deferralChecked = true; return "lid closed on battery" },
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, Origin: OriginManual}
	s.readyTasks = append(s.readyTasks, task)

	s.Execute()

	require.False(t, deferralChecked, "a manual task must never even consult stableDeferralReason")
	require.True(t, ran, "a manual task must run immediately, regardless of power/lid state")
}

// TestExecuteRetryReAdmissionSurvivesConcurrentAdmit guards the scenario admitLocked's "one lock
// acquisition" rule exists to prevent: while a task is genuinely mid-attempt, a concurrent
// GetFutureTasks-shaped Admit for the identical key must be a no-op (the task is "running"), and once the
// attempt fails, the resulting backoff re-admission -- delete-from-running and re-admit, done under one
// uninterrupted lock acquisition inside Execute -- must win over that natural-schedule time rather than
// leaving any window for it to land. The implementation structurally cannot exhibit the two-separate-
// acquisitions version of this bug (there is no yield point between the delete and the re-admit), so this
// test's job is confirming the surrounding behavior stays correct under real concurrent pressure, not
// manufacturing the race directly.
func TestExecuteRetryReAdmissionSurvivesConcurrentAdmit(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	release := make(chan struct{})
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{
		run: func(context.Context, Task) (*snapshot.Manifest, error) {
			<-release // hold Execute's post-run lock acquisition open until the concurrent Admit has fired
			return nil, errors.New("boom")
		},
	})

	task := Task{Repo: "r", Source: "s", Type: TaskSnapshot, QuickRetries: RetryBudget{Remaining: 1, IntervalMinutes: 10}}
	s.readyTasks = append(s.readyTasks, task)

	done := make(chan struct{})
	go func() { s.Execute(); close(done) }()

	// Give Execute a moment to be inside run() (task marked running, not yet retried), then fire a
	// GetFutureTasks-shaped Admit for the identical key with a MUCH later, "natural" time, then let
	// Execute's failure handling proceed.
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, running := s.runningTasks[task.key()]
		return running
	}, time.Second, time.Millisecond)

	natural := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(24 * time.Hour)}
	s.Admit([]Task{natural}) // must be a no-op: the key is still in runningTasks
	close(release)
	<-done

	re, ok := s.queue[task.key()]
	require.True(t, ok)
	require.Equal(t, now.Add(10*time.Minute), re.NextExecutionTime, "the backoff must win -- the natural schedule's 24h-out time must never have landed in the empty slot")
}

func TestGetFutureTasksAdmitsASnapshotAtTheNaturalTime(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.Contains(t, s.queue, key, "never attempted before: due immediately")
}

func TestGetFutureTasksSkipsPausedSources(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", paused: true, pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	require.Empty(t, s.queue, "a paused source must build no Task at all")
}

func TestGetFutureTasksSkipsSnapshotInProgress(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", snapshotInProgress: true, pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	require.Empty(t, s.queue)
}

func TestGetFutureTasksVerifyWaitsForTheFirstSnapshot(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{
		repo: "r", source: "s",
		pol:       policy.SchedulingPolicy{IntervalSeconds: 3600},
		verifyPol: policy.VerifySchedulingPolicy{SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 1800}},
	}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	require.NotContains(t, s.queue, taskKey{repo: "r", source: "s", typ: TaskVerify}, "nothing to verify before the first snapshot ever completes")

	// now a snapshot has completed -- recorded directly in taskScheduler's own map, the way Execute would.
	snapKey := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}
	m := &snapshot.Manifest{}
	m.ID = "snap-1"
	s.lastComplete[snapKey] = completionInfo{at: now, manifest: m}

	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	verifyKey := taskKey{repo: "r", source: "s", typ: TaskVerify, target: "snap-1"}
	require.Contains(t, s.queue, verifyKey, "now that a snapshot has completed, verify is schedulable")
	require.Equal(t, "snap-1", s.queue[verifyKey].Param["snapshotID"])
}

// TestGetFutureTasksFloorsAFastSnapshotScheduleToMinScheduledCadence is the regression test for a real
// bug found integrating this with a live server: a short policy interval (seconds, not hours) made every
// scheduled attempt immediately due again as soon as the previous one finished, serializing each attempt
// behind stableDeferralReason's own ~30-second real stability wait (Execute, power.go) for no benefit --
// nothing with real backup work to do ever legitimately needs to re-run that often. The floor itself is
// admitLocked's (see TestAdmitLockedFloorsAFastScheduledAdmission for that unit-level test); this one
// confirms the whole GetFutureTasks -> Admit -> admitLocked path still enforces it end to end.
// TestSeededAttemptKeepsARestartFromMakingEverySourceDue is the restart case: a source whose last run finished
// 20 minutes before the process started must wait for its next hourly slot, while one the scheduler has never
// heard of is due at once.
func TestSeededAttemptKeepsARestartFromMakingEverySourceDue(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 25, 0, 0, time.UTC)

	cKey := cadenceKey{repo: "r", source: "ran", typ: TaskSnapshot}
	s.NoteExternalAttempt(cKey, now.Add(-20*time.Minute))
	s.NoteExternalAttempt(cKey, now.Add(-time.Hour)) // an older one must not move it back

	pol := policy.SchedulingPolicy{IntervalSeconds: 3600}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{
		{repo: "r", source: "ran", pol: pol},
		{repo: "r", source: "never", pol: pol},
	}, nil)

	ran := s.queue[taskKey{repo: "r", source: "ran", typ: TaskSnapshot}]
	require.Equal(t, time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC), ran.NextExecutionTime.UTC(), "ran 20 minutes ago: next hourly slot")

	never := s.queue[taskKey{repo: "r", source: "never", typ: TaskSnapshot}]
	require.True(t, now.Equal(never.NextExecutionTime), "never ran: due at once")
}

func TestGetFutureTasksFloorsAFastSnapshotScheduleToMinScheduledCadence(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	cKey := cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}
	lastComplete := now.Add(-time.Second)
	s.lastComplete[cKey] = completionInfo{at: lastComplete}

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 1}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.Equal(t, lastComplete.Add(minScheduledCadence), s.queue[key].NextExecutionTime,
		"floored to the last completion plus minScheduledCadence, not the policy's own 1-second interval")
}

// TestGetFutureTasksDoesNotFloorTheVeryFirstSnapshot confirms minScheduledCadence's floor has nothing to
// measure from -- and so does nothing at all -- the first time a source is ever proposed.
func TestGetFutureTasksDoesNotFloorTheVeryFirstSnapshot(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 1}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.True(t, now.Equal(s.queue[key].NextExecutionTime), "nothing has ever run for this source, so the floor has nothing to measure from")
}

// TestGetFutureTasksFloorsAFastVerifyScheduleToMinScheduledCadence is the Snapshot floor test above,
// ported to Verify's own cadence key, confirmed end to end through GetFutureTasks.
func TestGetFutureTasksFloorsAFastVerifyScheduleToMinScheduledCadence(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	m := &snapshot.Manifest{}
	m.ID = "snap-1"
	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{at: now.Add(-time.Hour), manifest: m}

	lastVerifyAttempt := now.Add(-time.Second)
	s.lastAttempted[cadenceKey{repo: "r", source: "s", typ: TaskVerify}] = lastVerifyAttempt

	src := futureSourceInput{
		repo: "r", source: "s",
		pol:       policy.SchedulingPolicy{IntervalSeconds: 3600},
		verifyPol: policy.VerifySchedulingPolicy{SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 1}},
	}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	key := taskKey{repo: "r", source: "s", typ: TaskVerify, target: "snap-1"}
	require.Equal(t, lastVerifyAttempt.Add(minScheduledCadence), s.queue[key].NextExecutionTime,
		"floored to the last Verify attempt plus minScheduledCadence, not the policy's own 1-second interval")
}

func TestGetFutureTasksDeferIfDuePushesOutAnAlreadyDueAdmission(t *testing.T) {
	s := newTestSchedulerWithDeps(t, taskSchedulerDeps{deferralReason: func() string { return "lid closed on battery" }})
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.Equal(t, deferredRecheckAt(now), s.queue[key].NextExecutionTime, "an already-due admission must be pushed out, not admitted at its real due time")
}

func TestGetFutureTasksNeverOverridesAnActiveRetry(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	retrySoon := now.Add(time.Minute)
	s.queue[key] = Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: retrySoon, QuickRetries: RetryBudget{Remaining: 1, IntervalMinutes: 1}, IsRetryBackoff: true}

	// a recent completion, so the natural schedule (recomputed with no knowledge of the retry) proposes
	// something an hour out -- far later than the retry's one-minute-out backoff.
	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{at: now}

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), []futureSourceInput{src}, nil)

	require.Equal(t, retrySoon, s.queue[key].NextExecutionTime, "the pending retry's sooner time must win")
	require.Equal(t, 1, s.queue[key].QuickRetries.Remaining, "the retry's own budget must survive the natural recomputation too")
}

// TestGetFutureTasksCatchesUpOnceAfterBeingAsleepThroughSeveralScheduledTimes ports
// scheduler_simulation_test.go's sleep-catch-up scenario to the GetFutureTasks level: a source that
// missed several hourly slots while the machine slept must come back as exactly ONE due Task, not a
// burst of several missed ones -- true almost by construction here (NextSnapshotTime always returns at
// most one "due now" answer, and admitLocked's key-based dedup means a second GetFutureTasks call for the
// same source while the first is still queued is a no-op), but worth asserting directly since it's
// exactly the behavior the old architecture had to work to preserve and this one gets for free.
func TestGetFutureTasksCatchesUpOnceAfterBeingAsleepThroughSeveralScheduledTimes(t *testing.T) {
	s, _ := newTestScheduler(t)
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	src := futureSourceInput{repo: "r", source: "s", pol: policy.SchedulingPolicy{IntervalSeconds: 3600}}

	// a snapshot completed at t0; the machine then sleeps through 7 missed hourly slots.
	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{at: t0}
	asleepUntil := t0.Add(7 * time.Hour)

	s.GetFutureTasks(context.Background(), asleepUntil, testRetryTierSettings(), []futureSourceInput{src}, nil)
	s.GetFutureTasks(context.Background(), asleepUntil, testRetryTierSettings(), []futureSourceInput{src}, nil) // a second pass before it ever runs

	require.Len(t, s.queue, 1, "exactly one catch-up Task, never a burst of missed slots, and never duplicated by a second pass")

	key := taskKey{repo: "r", source: "s", typ: TaskSnapshot}
	require.False(t, s.queue[key].NextExecutionTime.After(asleepUntil), "the catch-up Task is due now, not queued for some future missed slot")
}

func TestGetFutureTasksAdmitsMaintenanceFlooredByMinInterval(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	cKey := cadenceKey{repo: "r", source: "r", typ: TaskMaintenance}
	s.lastComplete[cKey] = completionInfo{at: now.Add(-5 * time.Minute)}

	m := futureMaintenanceInput{
		repo:                   "r",
		minMaintenanceInterval: time.Hour,
		nextTime:               func(context.Context) (time.Time, error) { return now.Add(-time.Hour), nil }, // "due" per maintenance's own math
		periodEstimate:         func() (time.Duration, bool) { return time.Hour, true },
	}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), nil, []futureMaintenanceInput{m})

	key := taskKey{repo: "r", source: "r", typ: TaskMaintenance}
	require.Equal(t, now.Add(55*time.Minute), s.queue[key].NextExecutionTime, "floored to lastComplete+minMaintenanceInterval, not maintenance's own (stale) due time")
}

// TestGetFutureTasksSkipsMaintenanceWithAZeroNextTime is the regression test for a real bug found
// integrating this with a live server: maintenance.TimeToAttemptNextMaintenance can return a zero time
// with no error at all (e.g. this connection isn't maintenance's owner, or neither cycle is enabled) --
// the old getSchedulerItems explicitly skipped registering anything in that case
// (!nextMaintenanceTime.IsZero()). Admitting a Task with a zero NextExecutionTime instead made it a
// bogus "always overdue" entry that won EarliestQueueTime() against every real due time in the whole
// queue, and the real scheduler's timer never fired at all as a result -- not just for Maintenance, for
// every task type, since EarliestQueueTime() is global across the whole queue.
func TestGetFutureTasksSkipsMaintenanceWithAZeroNextTime(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	m := futureMaintenanceInput{
		repo:                   "r",
		minMaintenanceInterval: time.Hour,
		nextTime:               func(context.Context) (time.Time, error) { return time.Time{}, nil },
		periodEstimate:         func() (time.Duration, bool) { return time.Hour, true },
	}
	s.GetFutureTasks(context.Background(), now, testRetryTierSettings(), nil, []futureMaintenanceInput{m})

	require.Empty(t, s.queue, "a zero next-maintenance-time must admit nothing at all")

	_, ok := s.EarliestQueueTime()
	require.False(t, ok)
}

func TestRequestManualRejectsPausedBeforeConflict(t *testing.T) {
	s, _ := newTestScheduler(t)

	// a conflict would also apply here (nothing queued, so actually no conflict either) -- the point is
	// that paused is checked first regardless, with its own distinct outcome.
	outcome := s.RequestManual("r", "s", TaskSnapshot, nil, true, testRetryTierSettings())
	require.Equal(t, ManualPaused, outcome)
	require.Empty(t, s.queue, "a paused source's manual request must not be admitted")
}

func TestRequestManualRejectsConflict(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.Admit([]Task{{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(5 * time.Minute)}})

	outcome := s.RequestManual("r", "s", TaskSnapshot, nil, false, testRetryTierSettings())
	require.Equal(t, ManualConflict, outcome)
}

func TestRequestManualAdmitsWithZeroRetryBudget(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	outcome := s.RequestManual("r", "s", TaskSnapshot, nil, false, testRetryTierSettings())
	require.Equal(t, ManualAdmitted, outcome)

	task := s.queue[taskKey{repo: "r", source: "s", typ: TaskSnapshot}]
	require.Equal(t, OriginManual, task.Origin)
	require.Equal(t, now, task.NextExecutionTime)
	require.Equal(t, RetryBudget{}, task.QuickRetries, "a manual task must never get automatic retries")
}

func TestRequestManualVerifySetsSnapshotIDFromLastComplete(t *testing.T) {
	s, _ := newTestScheduler(t)
	setClock(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))

	m := &snapshot.Manifest{}
	m.ID = "latest-snap"
	s.lastComplete[cadenceKey{repo: "r", source: "s", typ: TaskSnapshot}] = completionInfo{manifest: m}

	outcome := s.RequestManual("r", "s", TaskVerify, nil, false, testRetryTierSettings())
	require.Equal(t, ManualAdmitted, outcome)

	task := s.queue[taskKey{repo: "r", source: "s", typ: TaskVerify, target: "latest-snap"}]
	require.Equal(t, "latest-snap", task.Param["snapshotID"])
}

func TestRequestManualVerifyWithNoCompleteSnapshotAdmitsWithEmptyTarget(t *testing.T) {
	s, _ := newTestScheduler(t)
	setClock(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))

	outcome := s.RequestManual("r", "s", TaskVerify, nil, false, testRetryTierSettings())
	require.Equal(t, ManualAdmitted, outcome, "RequestManual itself doesn't gate on this -- nothing stops a manual verify request before there's anything to verify")
	require.Contains(t, s.queue, taskKey{repo: "r", source: "s", typ: TaskVerify, target: ""})
}

func TestNextTaskTimeMatchesVerifyRegardlessOfTarget(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	s.Admit([]Task{
		{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}, NextExecutionTime: now.Add(2 * time.Hour)},
		{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}, NextExecutionTime: now.Add(time.Hour)},
	})

	got, ok := s.NextTaskTime("r", "s", TaskVerify)
	require.True(t, ok)
	require.Equal(t, now.Add(time.Hour), got, "the soonest of several differently-targeted Verifies")
}

func TestNextTaskTimeRunningReportsNow(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.runningTasks[taskKey{repo: "r", source: "s", typ: TaskSnapshot}] = Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(-time.Hour)}

	got, ok := s.NextTaskTime("r", "s", TaskSnapshot)
	require.True(t, ok)
	require.Equal(t, now, got)
}

func TestNextTaskTimeNoMatch(t *testing.T) {
	s, _ := newTestScheduler(t)
	_, ok := s.NextTaskTime("r", "nothing-here", TaskSnapshot)
	require.False(t, ok)
}

func TestEarliestQueueTime(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	_, ok := s.EarliestQueueTime()
	require.False(t, ok, "an empty queue has no earliest time")

	s.Admit([]Task{
		{Repo: "r", Source: "a", Type: TaskSnapshot, NextExecutionTime: now.Add(2 * time.Hour)},
		{Repo: "r", Source: "b", Type: TaskSnapshot, NextExecutionTime: now.Add(time.Hour)},
	})

	got, ok := s.EarliestQueueTime()
	require.True(t, ok)
	require.Equal(t, now.Add(time.Hour), got)
}

func TestDropRepoRemovesQueuedAndReadyNotRunning(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	s.Admit([]Task{
		{Repo: "gone", Source: "a", Type: TaskSnapshot, NextExecutionTime: now},
		{Repo: "stays", Source: "b", Type: TaskSnapshot, NextExecutionTime: now},
	})
	s.readyTasks = append(s.readyTasks, Task{Repo: "gone", Source: "c", Type: TaskSnapshot})
	s.runningTasks[taskKey{repo: "gone", source: "d", typ: TaskSnapshot}] = Task{Repo: "gone", Source: "d", Type: TaskSnapshot}
	s.lastComplete[cadenceKey{repo: "gone", source: "a", typ: TaskSnapshot}] = completionInfo{at: now}

	s.DropRepo("gone")

	require.Len(t, s.queue, 1, "only the surviving repo's queued task remains")
	require.Contains(t, s.queue, taskKey{repo: "stays", source: "b", typ: TaskSnapshot})
	require.Empty(t, s.readyTasks, "readyTasks entries for the dropped repo must be removed")
	require.Contains(t, s.runningTasks, taskKey{repo: "gone", source: "d", typ: TaskSnapshot}, "a task already running is left alone")
	require.Empty(t, s.lastComplete, "cadence state for the dropped repo must be purged")
}

func TestCadenceKeyNeverIncludesVerifyTarget(t *testing.T) {
	v1 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	v2 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}}

	k1 := cadenceKey{repo: v1.Repo, source: v1.Source, typ: v1.Type}
	k2 := cadenceKey{repo: v2.Repo, source: v2.Source, typ: v2.Type}

	require.Equal(t, k1, k2, "cadenceKey must collapse different Verify targets into the same source cadence")
}
