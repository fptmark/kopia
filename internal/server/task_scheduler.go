package server

import (
	"sync"
	"time"

	"github.com/kopia/kopia/internal/clock"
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

// classify sets t's retry budgets, the same way for every TaskType -- "a failure is a failure, regardless
// of task type" (scheduler-design.md). Called exactly once, at build time, by every task-building caller
// (GetFutureTasks, RequestManual, Execute's follow-up-verify build) -- never twice for the same Task value.
//
// periodEstimate estimates how far apart this task's own regular occurrences are (schedulePeriodEstimate,
// reused unchanged from retry_tier.go); for TaskMaintenance the input is maintenance's own cycle spacing
// instead of a source's schedule, but the same classification formula applies. ok==false (no estimate
// available) is treated the same as isOften returning true, matching the old advanceRetryState's
// `rs.often = !ok || rt.isOften(period)` fallback exactly.
//
// A manual task (Origin == OriginManual) gets zero budget in both tiers, so TakeRetry immediately reports
// exhausted and WouldExhaustOnFailure immediately reports true -- manual attempts never auto-retry, the
// same rule advanceRetryState enforced today (`if !scheduled { return rs }`). The design doc's own
// Execute/TakeRetry pseudocode has no such check anywhere; without it, a failed manual snapshot would
// silently gain automatic retries it never had before. OriginFollowup (the automatic post-snapshot Verify)
// is NOT exempted -- nothing in the design or the old code suggests a follow-up verify shouldn't retry
// like any other scheduled task.
func classify(t *Task, rt retryTierSettings, periodEstimate func() (time.Duration, bool)) {
	if t.Origin == OriginManual {
		t.QuickRetries = RetryBudget{}
		t.OccasionalRetries = RetryBudget{}

		return
	}

	period, ok := periodEstimate()
	often := !ok || rt.isOften(period)

	t.QuickRetries = RetryBudget{Remaining: rt.OftenCount, IntervalMinutes: rt.OftenIntervalMinutes}

	if often {
		t.OccasionalRetries = RetryBudget{}
	} else {
		t.OccasionalRetries = RetryBudget{Remaining: rt.OccasionalCount, IntervalMinutes: rt.OccasionalIntervalMinutes}
	}
}

// taskScheduler is the single, centralized admission/execution engine for Snapshot, Verify, and
// Maintenance tasks, replacing sourceManager's and srvMaintenance's separate dispatch. See
// scheduler-design.md. mu guards every field below it; there is no other locking inside this type --
// everything that isn't mu itself is either immutable after construction (pokeTimer, run) or only ever
// touched under mu.
type taskScheduler struct {
	mu sync.Mutex

	// +checklocks:mu
	queue map[taskKey]Task
	// +checklocks:mu
	readyTasks []Task
	// +checklocks:mu
	runningTasks map[taskKey]Task

	// +checklocks:mu
	lastAttempted map[cadenceKey]time.Time
	// +checklocks:mu
	lastComplete map[cadenceKey]completionInfo

	// pokeTimer is a non-blocking "re-evaluate now" signal -- wired in the real server to the existing
	// Server.refreshScheduler/schedulerRefresh channel (already a buffered-size-1, select/default send;
	// nothing new to invent here). Called while admitLocked still holds mu, so it must never itself block
	// or try to take mu.
	pokeTimer func()
}

// newTaskScheduler builds an empty taskScheduler. pokeTimer must be non-blocking (see its doc comment).
func newTaskScheduler(pokeTimer func()) *taskScheduler {
	return &taskScheduler{
		queue:         map[taskKey]Task{},
		runningTasks:  map[taskKey]Task{},
		lastAttempted: map[cadenceKey]time.Time{},
		lastComplete:  map[cadenceKey]completionInfo{},
		pokeTimer:     pokeTimer,
	}
}

// Admit is the one rule every task, every origin, follows: at most one Task per key(), across
// queue/readyTasks/runningTasks, ever. Takes mu once for the whole batch, then delegates per-task to
// admitLocked. Called by GetFutureTasks (bulk), RequestManual (single), and Execute's follow-up-verify
// build (single) -- never by Execute's own same-key retry re-insertion, which calls admitLocked directly
// (see admitLocked's doc comment for why).
func (s *taskScheduler) Admit(tasks []Task) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, t := range tasks {
		s.admitLocked(t)
	}
}

// admitLocked applies the three-bullet merge rule by key(): a match already running is dropped (the next
// natural run covers it); a match already waiting in readyTasks is dropped (nothing can be sooner than
// "already waiting for a worker"); a match already queued keeps whichever NextExecutionTime is SOONER, not
// whichever was computed most recently -- this is what lets GetFutureTasks stay naive about an active
// retry, recomputing the natural schedule every period without ever clobbering a pending backoff; no match
// anywhere adds fresh to queue. Caller must already hold mu.
//
// Called directly (not via Admit, which takes its own lock) by Execute's same-key retry re-insertion: that
// removal-then-possible-re-add must happen under the SAME lock acquisition as the runningTasks delete it
// follows, or a window opens where the task exists in none of the three maps -- long enough for a
// concurrent GetFutureTasks pass to admit a natural-schedule time into the now-empty slot, silently
// erasing the backoff delay once the retry's own (now blocked) admission finally lands.
func (s *taskScheduler) admitLocked(t Task) {
	key := t.key()

	if _, ok := s.runningTasks[key]; ok {
		return
	}

	if s.readyTasksHasLocked(key) {
		return
	}

	if e, ok := s.queue[key]; ok {
		if t.NextExecutionTime.Before(e.NextExecutionTime) {
			e.NextExecutionTime = t.NextExecutionTime
			s.queue[key] = e
			s.pokeTimer()
		}

		return
	}

	s.queue[key] = t
	s.pokeTimer()
}

// +checklocksread:mu
func (s *taskScheduler) readyTasksHasLocked(key taskKey) bool {
	for _, r := range s.readyTasks {
		if r.key() == key {
			return true
		}
	}

	return false
}

// Conflict reports whether a task for source+taskType already exists in queue, readyTasks, or
// runningTasks whose time falls within withinMinutes of now, in either direction (withinMinutes==0 means
// "exists right now, no window"). Deliberately ignores a Verify's target snapshot -- a user clicking
// "Verify" should see "already in progress" regardless of exactly which snapshot is being checked. A task
// in runningTasks or readyTasks always counts, regardless of window, since both represent "happening now"
// for this purpose. Used only by RequestManual, as a pre-admission gate.
func (s *taskScheduler) Conflict(source string, taskType TaskType, withinMinutes int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := clock.Now()
	window := time.Duration(withinMinutes) * time.Minute

	for _, t := range s.queue {
		if t.Source != source || t.Type != taskType {
			continue
		}

		d := t.NextExecutionTime.Sub(now)
		if d < 0 {
			d = -d
		}

		if d <= window {
			return true
		}
	}

	for _, t := range s.readyTasks {
		if t.Source == source && t.Type == taskType {
			return true
		}
	}

	for _, t := range s.runningTasks {
		if t.Source == source && t.Type == taskType {
			return true
		}
	}

	return false
}

// NoteExternalCompletion merges a cadenceKey's completion info learned some other way (today:
// sourceManager.refreshStatus re-reading lastCompleteSnapshot off disk) into lastComplete, newest-wins:
// never let a periodic disk-refresh clobber what Execute just wrote moments ago, and never let a stale
// disk-refresh lose to a newer Execute write landing concurrently. Exists because lastComplete starts
// empty on every process restart; without this, GetFutureTasks's natural-schedule anchor and a fresh
// TaskVerify's Param["snapshotID"] would see nothing until the first task completes post-restart --
// exactly the staleness class of bug this whole redesign exists to close, just moved to a new seam.
func (s *taskScheduler) NoteExternalCompletion(key cadenceKey, info completionInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.lastComplete[key]; ok && !info.at.After(existing.at) {
		return
	}

	s.lastComplete[key] = info
}
