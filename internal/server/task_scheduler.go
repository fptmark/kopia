package server

import (
	"time"

	"github.com/kopia/kopia/snapshot"
)

// TaskType is which of the three kinds of work a Task represents.
type TaskType int

const (
	TaskSnapshot TaskType = iota
	TaskVerify
	TaskMaintenance
)

// TaskOrigin is how a Task came to exist. It's display-only -- nothing branches on it except classify,
// which zeroes retry budgets for OriginManual (manual attempts never auto-retry; see classify's own
// comment).
type TaskOrigin int

const (
	OriginScheduled TaskOrigin = iota
	OriginManual
	OriginFollowup
)

// RetryBudget is a tier's remaining automatic-retry count and the interval between them.
type RetryBudget struct {
	Remaining       int
	IntervalMinutes int
}

// Task is one admitted unit of scheduled work: a Snapshot, a Verify of one specific target, or a
// Maintenance run. See scheduler-design.md.
type Task struct {
	Repo   string
	Source string
	Type   TaskType
	Origin TaskOrigin

	QuickRetries      RetryBudget
	OccasionalRetries RetryBudget

	NextExecutionTime time.Time

	// Param carries per-task data that isn't part of the source's general policy. The one thing every
	// TaskVerify sets: Param["snapshotID"], the manifest ID it targets -- part of this task's identity (see
	// key()), not just a follow-up detail. Verify's mode/percent are deliberately NOT carried here; run(task)
	// re-reads those fresh from the source's current policy at execution time.
	Param map[string]string
}

// taskKey identifies a Task for admission/dedup purposes: Repo+Source+Type, additionally distinguished by
// target snapshot for TaskVerify (two Verifies of different snapshots on the same source are never
// duplicates of each other, so must never collide).
type taskKey struct {
	repo   string
	source string
	typ    TaskType
	target string
}

// key returns t's identity key. See taskKey's own doc comment for why Verify's target is included and
// Repo is included for every type.
func (t Task) key() taskKey {
	target := ""
	if t.Type == TaskVerify {
		target = t.Param["snapshotID"]
	}

	return taskKey{repo: t.Repo, source: t.Source, typ: t.Type, target: target}
}

// cadenceKey identifies a source's general attempt/completion cadence for natural-schedule purposes --
// deliberately narrower than taskKey: it never includes a Verify's target, since the natural schedule
// doesn't care which exact snapshot the last Verify happened to check, only when it last ran.
type cadenceKey struct {
	repo   string
	source string
	typ    TaskType
}

// completionInfo records when a cadenceKey last completed, and (for TaskSnapshot only) the manifest that
// completion produced -- what a follow-up Verify's Param["snapshotID"] is built from.
type completionInfo struct {
	at       time.Time
	manifest *snapshot.Manifest
}

// TakeRetry consumes one unit of retry budget -- QuickRetries first, then OccasionalRetries -- and
// returns the budget it drew from (so the caller can read IntervalMinutes) and whether any budget was
// available at all. ok==false means exhausted: nothing left to retry with, and the caller must not
// re-admit this task itself (the next natural GetFutureTasks pass is what eventually re-proposes it).
func (t *Task) TakeRetry() (RetryBudget, bool) {
	if t.QuickRetries.Remaining > 0 {
		t.QuickRetries.Remaining--
		return t.QuickRetries, true
	}

	if t.OccasionalRetries.Remaining > 0 {
		t.OccasionalRetries.Remaining--
		return t.OccasionalRetries, true
	}

	return RetryBudget{}, false
}

// WouldExhaustOnFailure reports whether a failure of this attempt would leave no retry budget, without
// mutating QuickRetries/OccasionalRetries -- the non-mutating counterpart to TakeRetry, needed before the
// attempt's outcome is known (alert-suppression must decide this before run() returns, same role
// wouldExhaustOnFailure played for the old per-source retryState).
func (t Task) WouldExhaustOnFailure() bool {
	return t.QuickRetries.Remaining == 0 && t.OccasionalRetries.Remaining == 0
}
