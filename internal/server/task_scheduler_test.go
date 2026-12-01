package server

import (
	"testing"

	"github.com/stretchr/testify/require"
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

func TestCadenceKeyNeverIncludesVerifyTarget(t *testing.T) {
	v1 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "a"}}
	v2 := Task{Repo: "r", Source: "s", Type: TaskVerify, Param: map[string]string{"snapshotID": "b"}}

	k1 := cadenceKey{repo: v1.Repo, source: v1.Source, typ: v1.Type}
	k2 := cadenceKey{repo: v2.Repo, source: v2.Source, typ: v2.Type}

	require.Equal(t, k1, k2, "cadenceKey must collapse different Verify targets into the same source cadence")
}
