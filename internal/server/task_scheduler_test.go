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

func TestCadenceKeyNeverIncludesVerifyTarget(t *testing.T) {
	v1 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	v2 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}}

	k1 := cadenceKey{repo: v1.Repo, source: v1.Source, typ: v1.Type}
	k2 := cadenceKey{repo: v2.Repo, source: v2.Source, typ: v2.Type}

	require.Equal(t, k1, k2, "cadenceKey must collapse different Verify targets into the same source cadence")
}
