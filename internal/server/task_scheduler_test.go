package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/serverapi"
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
	s := newTaskScheduler(func() { pokes++ })

	return s, &pokes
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

func TestAdmitLockedQueuedMatchKeepsSoonerTime(t *testing.T) {
	s, pokes := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	original := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(time.Hour), QuickRetries: RetryBudget{Remaining: 2, IntervalMinutes: 1}}
	s.Admit([]Task{original})
	*pokes = 0

	later := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(2 * time.Hour)}
	s.Admit([]Task{later})
	require.Equal(t, now.Add(time.Hour), s.queue[original.key()].NextExecutionTime, "a later admission must not push the time out")
	require.Equal(t, 0, *pokes, "losing the merge must not poke")

	sooner := Task{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(30 * time.Minute)}
	s.Admit([]Task{sooner})
	require.Equal(t, now.Add(30*time.Minute), s.queue[original.key()].NextExecutionTime, "sooner wins")
	require.Equal(t, 2, s.queue[original.key()].QuickRetries.Remaining, "winning on time must not clobber the existing entry's own retry budget with the new admission's")
	require.Equal(t, 1, *pokes, "winning the merge must poke")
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

func TestConflictWithinWindow(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.Admit([]Task{{Repo: "r", Source: "s", Type: TaskSnapshot, NextExecutionTime: now.Add(10 * time.Minute)}})

	require.True(t, s.Conflict("s", TaskSnapshot, 15), "within the 15-minute window")
	require.False(t, s.Conflict("s", TaskSnapshot, 5), "outside a tighter window")
	require.False(t, s.Conflict("other-source", TaskSnapshot, 15))
	require.False(t, s.Conflict("s", TaskVerify, 15), "a different TaskType is not a conflict")
}

func TestConflictIgnoresVerifyTarget(t *testing.T) {
	s, _ := newTestScheduler(t)
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	setClock(t, now)

	s.Admit([]Task{{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}, NextExecutionTime: now}})

	require.True(t, s.Conflict("s", TaskVerify, 0), "a manual Verify click should see 'already in progress' regardless of exact target")
}

func TestConflictRunningAndReadyAlwaysCount(t *testing.T) {
	s, _ := newTestScheduler(t)
	setClock(t, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))

	running := Task{Repo: "r", Source: "running-src", Type: TaskSnapshot}
	s.runningTasks[running.key()] = running
	require.True(t, s.Conflict("running-src", TaskSnapshot, 0))

	ready := Task{Repo: "r", Source: "ready-src", Type: TaskSnapshot}
	s.readyTasks = append(s.readyTasks, ready)
	require.True(t, s.Conflict("ready-src", TaskSnapshot, 0))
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

func TestCadenceKeyNeverIncludesVerifyTarget(t *testing.T) {
	v1 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	v2 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}}

	k1 := cadenceKey{repo: v1.Repo, source: v1.Source, typ: v1.Type}
	k2 := cadenceKey{repo: v2.Repo, source: v2.Source, typ: v2.Type}

	require.Equal(t, k1, k2, "cadenceKey must collapse different Verify targets into the same source cadence")
}
