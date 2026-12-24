package server

import (
	"context"
	"sync"
	"time"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// deferRecheckInterval is how soon an admission held back by Server.deferralReason (a lid-closed power
// state keepAwake cannot override), or an Execute attempt held back by stableDeferralReason, asks to be
// checked again. Short enough that the very next qualifying wake or plug-in is noticed promptly; long
// enough that this isn't effectively a busy-loop (currentPowerState's own cache already bounds the real
// cost regardless, but there's no reason to re-enter this path constantly). Var, not const, so a test can
// shorten it.
var deferRecheckInterval = 5 * time.Minute

// deferredRecheckAt is the next-check time a deferral pushes an otherwise-due moment out to. Shared by
// taskScheduler.deferIfDue (GetFutureTasks's admission-timing check) and Execute's own stableDeferralReason
// recheck immediately before run().
func deferredRecheckAt(now time.Time) time.Time {
	return now.Add(deferRecheckInterval)
}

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

	// IsRetryBackoff is true when NextExecutionTime was computed as a retry-tier backoff delay after a
	// failed attempt (set only by Execute's own re-admission, never by GetFutureTasks/RequestManual/the
	// follow-up-verify build). admitLocked's queued-match merge uses this to decide whether an incoming
	// recomputation may replace what's already queued even when its time is LATER: a natural
	// recomputation must always win over a stale prior natural proposal (the underlying policy may have
	// changed since), but must never silently clobber a genuinely active backoff -- unless the incoming
	// time is sooner still, which still wins (e.g. a manual click while a backoff is pending).
	IsRetryBackoff bool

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

// taskSchedulerDeps are the real-server hooks taskScheduler needs, injected so the engine itself has zero
// dependency on *Server and can be built and fully tested dark (see scheduler-design.md and this port's
// staged plan). Every field defaults to a harmless no-op if left nil, so a test only has to set the ones
// it actually exercises.
type taskSchedulerDeps struct {
	// pokeTimer is a non-blocking "re-evaluate now" signal -- wired in the real server to the existing
	// Server.refreshScheduler/schedulerRefresh channel (already a buffered-size-1, select/default send;
	// nothing new to invent here). Called while admitLocked still holds mu, so it must never itself block
	// or try to take mu.
	pokeTimer func()

	// run performs the real attempt for a Type-dispatched task, called OUTSIDE mu -- the real attempt can
	// take arbitrarily long and must never be made to hold the scheduler's lock. Returns the manifest a
	// successful TaskSnapshot produced (nil for every other case, and for a failed TaskSnapshot).
	run func(ctx context.Context, t Task) (*snapshot.Manifest, error)

	// verifyNewDataEnabled reports whether a just-completed TaskSnapshot on this Repo+Source should get an
	// automatic follow-up TaskVerify (today's AfterSnapshotVerify/VerifyNewData preference).
	verifyNewDataEnabled func(repo, source string) bool

	// classifyTask sets a freshly-built Task's retry budgets -- normally the package-level classify,
	// wrapped with real retry-tier settings and a task-specific period estimate. Called by Execute for the
	// one follow-up Verify it builds itself; GetFutureTasks and RequestManual call classify directly since
	// they already have the settings/estimate in hand when they build a Task.
	classifyTask func(t *Task)

	// stableDeferralReason is Server.stableDeferralReason: a non-empty result means the OS won't reliably
	// keep running right now (lid closed on battery, etc.) -- don't start this attempt. See Execute's own
	// doc comment for why this check lives here, immediately before run(), rather than in GetFutureTasks.
	stableDeferralReason func() string

	// deferralReason is Server.deferralReason: the cheap, uncached counterpart to stableDeferralReason,
	// used by GetFutureTasks to push an already-due admission out by deferredRecheckAt rather than admit it
	// -- see GetFutureTasks's own doc comment for why the real 30-second recheck belongs in Execute instead.
	deferralReason func() string

	// onTaskFinished is called synchronously by Execute after every attempt finishes -- success, a retry
	// re-admission, or exhausted -- to narrowly re-admit just this one Repo+Source+Type's natural next
	// occurrence immediately, the same way the old runAttempt's refreshScheduler(kind+" finished") call
	// triggered an immediate, always-fresh due-time recompute in the old architecture. Without this, a
	// recurring schedule's next cycle wouldn't be proposed until the next periodic GetFutureTasks pass
	// (which exists for picking up policy changes/newly-eligible repos, not for driving every cycle) --
	// meaning any interval shorter than that poll period could never actually keep repeating on time.
	// Confirmed live: a 1-second test schedule produced one snapshot total in 10 seconds without this.
	// Safe to call even when a retry backoff is pending for this key: admitLocked's IsRetryBackoff rule
	// means the natural proposal this computes simply loses the merge and nothing changes.
	onTaskFinished func(repo, source string, typ TaskType)
}

func (d *taskSchedulerDeps) setDefaults() {
	if d.pokeTimer == nil {
		d.pokeTimer = func() {}
	}

	if d.run == nil {
		d.run = func(context.Context, Task) (*snapshot.Manifest, error) { return nil, nil }
	}

	if d.verifyNewDataEnabled == nil {
		d.verifyNewDataEnabled = func(string, string) bool { return false }
	}

	if d.classifyTask == nil {
		d.classifyTask = func(*Task) {}
	}

	if d.stableDeferralReason == nil {
		d.stableDeferralReason = func() string { return "" }
	}

	if d.deferralReason == nil {
		d.deferralReason = func() string { return "" }
	}

	if d.onTaskFinished == nil {
		d.onTaskFinished = func(string, string, TaskType) {}
	}
}

// taskScheduler is the single, centralized admission/execution engine for Snapshot, Verify, and
// Maintenance tasks, replacing sourceManager's and srvMaintenance's separate dispatch. See
// scheduler-design.md. mu guards every field below it; there is no other locking inside this type --
// everything that isn't mu itself is either immutable after construction (deps, baseCtx, cancel) or only
// ever touched under mu.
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

	deps taskSchedulerDeps

	// baseCtx is the context every Execute goroutine's real attempt runs under; cancel stops every
	// in-flight attempt at once on shutdown -- there's no fixed worker pool to shut down instead (see
	// ExecuteTask's doc comment for why there's no pool at all).
	baseCtx context.Context //nolint:containedctx
	cancel  context.CancelFunc
}

// newTaskScheduler builds an empty taskScheduler. ctx is the parent for every attempt's context; call
// Stop to cancel them all (e.g. from Server.Close).
func newTaskScheduler(ctx context.Context, deps taskSchedulerDeps) *taskScheduler {
	deps.setDefaults()

	baseCtx, cancel := context.WithCancel(ctx)

	return &taskScheduler{
		queue:         map[taskKey]Task{},
		runningTasks:  map[taskKey]Task{},
		lastAttempted: map[cadenceKey]time.Time{},
		lastComplete:  map[cadenceKey]completionInfo{},
		deps:          deps,
		baseCtx:       baseCtx,
		cancel:        cancel,
	}
}

// Stop cancels every in-flight Execute goroutine's context. Safe to call once, from Server.Close.
func (s *taskScheduler) Stop() {
	s.cancel()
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

// minScheduledCadence is a hard floor on how soon an automatic (OriginScheduled) Snapshot or Verify can be
// admitted again after its own previous attempt/completion, no matter how short the configured policy
// interval is -- a user-configured 1-second interval is still never allowed to admit more than once every
// minScheduledCadence. This is deliberately independent of, and in addition to, rt.floor's own
// occasional-class floor inside naturalSnapshotTask/naturalVerifyTask (which only protects a completed
// cycle from being re-proposed too soon, and does nothing for "often"-class schedules at all): without
// this, a fast schedule serializes every attempt behind stableDeferralReason's own ~30-second stability
// wait (Execute, power.go) for no benefit, since nothing with a real backup to do ever legitimately needs
// to re-run that often. Deliberately checked here, in admitLocked, rather than inside each natural*Task
// function: this is the one gate every natural Snapshot/Verify admission already passes through
// regardless of where it was proposed from, the same way the dedup checks just above are. TaskMaintenance
// keeps its own, separate, user-configurable floor (naturalMaintenanceTask's minMaintenanceInterval)
// rather than sharing this constant. Three admissions deliberately skip this check entirely: RequestManual
// (OriginManual) and the post-snapshot follow-up Verify (OriginFollowup) have no time floor at all, only
// the dedup checks just above it; and a quick retry's own IsRetryBackoff re-admission (still
// OriginScheduled) carries its own, intentionally shorter backoff delay that this floor must not
// override. A follow-up Verify is a direct, intentional consequence of the Snapshot that just
// succeeded, not a periodic proposal.
const minScheduledCadence = 5 * time.Minute

// floorScheduledCadenceLocked pulls t's NextExecutionTime forward to at least this cadence key's own
// lastAttempted/lastComplete plus minScheduledCadence, unless neither has ever been recorded (nothing to
// floor against, so the very first automatic run for this key is never delayed). Deliberately reads
// lastAttempted/lastComplete rather than tracking a separate "last admitted" time: admitLocked runs on
// every GetFutureTasks pass, including ones that just re-propose an unchanged, not-yet-due time for a key
// that hasn't actually run -- if admission itself reset the floor's clock, a task sitting in queue would
// never actually become due. lastAttempted/lastComplete only move when Execute really starts/finishes an
// attempt, which is the one signal that correctly means "5 minutes must now pass before the next one."
// +checklocksread:mu
func (s *taskScheduler) floorScheduledCadenceLocked(t Task) time.Time {
	cKey := cadenceKey{repo: t.Repo, source: t.Source, typ: t.Type}

	previous := s.lastComplete[cKey].at
	if la := s.lastAttempted[cKey]; la.After(previous) {
		previous = la
	}

	if previous.IsZero() {
		return t.NextExecutionTime
	}

	if floor := previous.Add(minScheduledCadence); floor.After(t.NextExecutionTime) {
		return floor
	}

	return t.NextExecutionTime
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

	// IsRetryBackoff is excluded deliberately: a quick retry's own 1-minute backoff (shorter than
	// minScheduledCadence on purpose, for fast turnaround on a transient failure) must not be floored
	// out to 5 minutes just because this same Execute call also just set lastAttempted to clock.Now().
	if t.Origin == OriginScheduled && !t.IsRetryBackoff && (t.Type == TaskSnapshot || t.Type == TaskVerify) {
		t.NextExecutionTime = s.floorScheduledCadenceLocked(t)
	}

	if e, ok := s.queue[key]; ok {
		// A non-backoff entry is just whatever an earlier GetFutureTasks/RequestManual/follow-up pass
		// proposed -- nothing "pending" to protect, so a fresh recomputation always supersedes it, even
		// with a later time (the natural schedule's own policy may have changed since). A backoff entry
		// is genuinely active and must survive a routine natural recompute; only an even-sooner incoming
		// time (e.g. a manual request) is allowed to override it.
		replace := !e.IsRetryBackoff || t.NextExecutionTime.Before(e.NextExecutionTime)

		if replace {
			s.queue[key] = t
			s.deps.pokeTimer()
		}

		return
	}

	s.queue[key] = t
	s.deps.pokeTimer()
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

// Conflict reports whether a task for repo+source+taskType already exists in queue, readyTasks, or
// runningTasks whose time falls within withinMinutes of now, in either direction (withinMinutes==0 means
// "exists right now, no window"). Matches on repo too, not just source+taskType: the same path backed up
// to two different repos is two independent tasks, and a manual trigger on one must never be blocked by
// the other merely in flight -- the Source string (user@host:/path) is identical in both, so repo is what
// actually distinguishes them once a source can be assigned to more than one repo. Deliberately ignores a
// Verify's target snapshot -- a user clicking "Verify" should see "already in progress" regardless of
// exactly which snapshot is being checked. A task in runningTasks or readyTasks always counts, regardless
// of window, since both represent "happening now" for this purpose. Used only by RequestManual, as a
// pre-admission gate.
func (s *taskScheduler) Conflict(repo, source string, taskType TaskType, withinMinutes int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := clock.Now()
	window := time.Duration(withinMinutes) * time.Minute

	for _, t := range s.queue {
		if t.Repo != repo || t.Source != source || t.Type != taskType {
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
		if t.Repo == repo && t.Source == source && t.Type == taskType {
			return true
		}
	}

	for _, t := range s.runningTasks {
		if t.Repo == repo && t.Source == source && t.Type == taskType {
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

// NoteExternalAttempt is NoteExternalCompletion's counterpart for lastAttempted: it seeds the natural-schedule
// anchor with a run that finished before this process started (an unchanged run saves no manifest, so
// lastComplete alone cannot say it happened), newest-wins. Without it every restart looked like "never ran"
// and made every source due at once.
func (s *taskScheduler) NoteExternalAttempt(key cadenceKey, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.lastAttempted[key]; ok && !at.After(existing) {
		return
	}

	s.lastAttempted[key] = at
}

// ExecuteTask is the one registered scheduler.Item's fire callback: drains every queue entry whose
// NextExecutionTime has arrived into readyTasks under one lock acquisition, then spawns exactly one
// goroutine per drained entry to run it.
//
// Deliberately no fixed worker pool. A pool is a SECOND concurrency limiter stacked on top of the real
// per-type gates (beginUpload/maxParallelSnapshots for Snapshot, snapVerifs.turn() one-at-a-time for
// Verify) -- and a worker blocked inside one of those gates still occupies a pool slot. Concretely: a
// pool of 2 plus three ready Verifies means both workers can end up blocked inside the Verify gate,
// leaving a due Snapshot with a free upload slot and no worker left to run it. One goroutine per task,
// no pool, lets the real gates alone be the limiter -- spawning more goroutines than there are drained
// entries is harmless; the extra ones just find nothing left in readyTasks and return.
func (s *taskScheduler) ExecuteTask() {
	s.mu.Lock()

	now := clock.Now()

	var due []Task

	for key, t := range s.queue {
		if !t.NextExecutionTime.After(now) {
			due = append(due, t)
			delete(s.queue, key)
		}
	}

	s.readyTasks = append(s.readyTasks, due...)

	s.mu.Unlock()

	for range due {
		go s.Execute()
	}
}

// +checklocks:mu
func (s *taskScheduler) popReadyLocked() (Task, bool) {
	if len(s.readyTasks) == 0 {
		return Task{}, false
	}

	t := s.readyTasks[0]
	s.readyTasks = s.readyTasks[1:]

	return t, true
}

// Execute is one spawned goroutine's full body. Pops its own entry from readyTasks (first-come; a lost
// race -- more goroutines spawned than entries drained -- just finds nothing and returns harmlessly),
// then runs it and records the outcome.
//
// Marks the task "running" immediately after popping, in the SAME lock acquisition as the pop, even
// before the stable-deferral recheck below runs -- closing a window that would otherwise exist for the
// whole (possibly ~30s) recheck: with the task in neither readyTasks nor runningTasks, a concurrent
// GetFutureTasks/Admit for the same key would see "no match anywhere" and insert a second, duplicate
// entry into queue, breaking the "at most one Task per key(), ever" invariant.
//
// The stable-deferral recheck (deps.stableDeferralReason, Server.stableDeferralReason in the real
// server) happens here, immediately before run(), rather than in GetFutureTasks's periodic admission
// pass -- deliberately relocated from the old per-trigger call sites (scheduleAutomaticSnapshot/Verify,
// srvMaintenance.trigger), which each fired directly off internal/scheduler's timer. GetFutureTasks now
// runs on its own period, independent of when a task's timer actually fires; a deferral decided there
// could go stale by the time ExecuteTask/Execute actually pop the task, which is exactly the kind of
// staleness the real stableDeferralReason's 30-second double-check exists to close (a DarkWake blip a
// few seconds long, sandwiched between long sleeps). Applies only to Origin == OriginScheduled (automatic)
// tasks, matching every old call site exactly: scheduleAutomaticSnapshot/scheduleAutomaticVerify/
// srvMaintenance.trigger were the SCHEDULER's own triggers, never consulted for a manual request
// (scheduleSnapshotNow went straight to schedule(), bypassing this check entirely) or for the
// AfterSnapshotVerify follow-up (startSnapshotVerify never touched it either). Checking it unconditionally
// here would be a real behavior change -- a user explicitly clicking "Snapshot now" waiting out, or being
// silently deferred by, a lid/power check they never had to deal with before. A deferred task is NOT
// counted as attempted (lastAttempted is not written) -- matching the old srvMaintenance.trigger's
// deferral path, which deliberately skips beforeRun() for the same reason: nothing actually ran.
//
// The runningTasks delete and any same-key retry re-admission after a real attempt happen under ONE lock
// acquisition -- see admitLocked's doc comment for why two separate acquisitions would reopen the exact
// race this design exists to close.
func (s *taskScheduler) Execute() {
	s.mu.Lock()

	task, ok := s.popReadyLocked()
	if !ok {
		s.mu.Unlock()
		return
	}

	key := task.key()
	s.runningTasks[key] = task

	s.mu.Unlock()

	if task.Origin == OriginScheduled {
		if reason := s.deps.stableDeferralReason(); reason != "" {
			task.NextExecutionTime = deferredRecheckAt(clock.Now())

			s.mu.Lock()
			delete(s.runningTasks, key)
			s.admitLocked(task)
			s.mu.Unlock()

			return
		}
	}

	cKey := cadenceKey{repo: task.Repo, source: task.Source, typ: task.Type}

	s.mu.Lock()
	s.lastAttempted[cKey] = clock.Now()
	s.mu.Unlock()

	manifest, err := s.deps.run(s.baseCtx, task)

	s.mu.Lock()

	delete(s.runningTasks, key)

	// A successful TaskSnapshot that saved nothing new (IgnoreIdenticalSnapshots) must NOT overwrite
	// lastComplete with a nil manifest: the old findClosestNextSnapshotTimeReadLocked's occasional-class
	// floor, and Verify's busy-loop gate and Param["snapshotID"] target, both anchor on the last REAL save,
	// never on a merely-successful-but-empty attempt. lastAttempted (written above, unconditionally) is
	// what correctly advances the natural-schedule anchor forward regardless -- same split the old
	// lastAttemptedSnapshotTime/lastCompleteSnapshot fields made. TaskVerify/TaskMaintenance have no
	// manifest at all and must always update on success.
	if err == nil && (task.Type != TaskSnapshot || manifest != nil) {
		s.lastComplete[cKey] = completionInfo{at: clock.Now(), manifest: manifest}
	} else if err != nil {
		if budget, ok := task.TakeRetry(); ok {
			task.NextExecutionTime = clock.Now().Add(time.Duration(budget.IntervalMinutes) * time.Minute)
			task.IsRetryBackoff = true
			s.admitLocked(task)
		}
	}

	s.mu.Unlock()

	if err == nil && task.Type == TaskSnapshot && manifest != nil && s.deps.verifyNewDataEnabled(task.Repo, task.Source) {
		verifyTask := buildFollowupVerify(task, manifest)
		s.deps.classifyTask(&verifyTask)
		s.Admit([]Task{verifyTask}) // a DIFFERENT key than the one just removed above -- never shares a slot with it
	}

	// Re-propose this key's natural next occurrence right away -- see onTaskFinished's own doc comment
	// for why waiting out the periodic GetFutureTasks pass instead would break any recurring schedule
	// faster than that pass's own interval.
	s.deps.onTaskFinished(task.Repo, task.Source, task.Type)
}

// buildFollowupVerify builds the automatic post-snapshot Verify admitted after a successful TaskSnapshot
// (today's AfterSnapshotVerify/VerifyNewData). Origin: OriginFollowup -- unlike a manual task, this still
// participates in retry classification normally; nothing in the design or the old code says a follow-up
// verify shouldn't retry like any other scheduled task.
func buildFollowupVerify(completed Task, manifest *snapshot.Manifest) Task {
	return Task{
		Repo:              completed.Repo,
		Source:            completed.Source,
		Type:              TaskVerify,
		Origin:            OriginFollowup,
		NextExecutionTime: clock.Now(),
		Param:             map[string]string{"snapshotID": string(manifest.ID)},
	}
}

// futureSourceInput is one source's policy/in-progress inputs to GetFutureTasks -- everything it needs
// that taskScheduler doesn't already track itself. Deliberately does NOT include lastAttempted/
// lastCompleteSnapshot: GetFutureTasks reads those from taskScheduler's own maps (see GetFutureTasks's own
// doc comment), replacing sourceManager's in-memory fields of the same name, which this port deletes.
//
// lastVerificationTime/hasVerification is the one exception that stays an external input rather than
// moving to taskScheduler's own lastComplete map: it's the last successful verification of this source AT
// ITS CURRENT EFFECTIVE MODE (Server.lastVerificationTime, TaskHistory-backed), and taskScheduler's
// lastComplete map has no per-mode fidelity (cadenceKey deliberately never distinguishes Verify's target,
// let alone its mode) -- this was already a disk-backed, server-level lookup in the old code too, never a
// sourceManager in-memory field, so nothing changes here.
type futureSourceInput struct {
	repo, source string

	paused             bool
	snapshotInProgress bool
	verifyInProgress   bool

	pol       policy.SchedulingPolicy
	verifyPol policy.VerifySchedulingPolicy

	lastVerificationTime time.Time
	hasVerification      bool
}

// futureMaintenanceInput is one connected repo's inputs to GetFutureTasks's Maintenance due-time
// computation. nextTime wraps maintenance.TimeToAttemptNextMaintenance against that repo's
// DirectRepository; periodEstimate is maintenance's own cycle-spacing estimate, fed to classify the same
// way a source's schedule feeds Snapshot/Verify's.
type futureMaintenanceInput struct {
	repo                   string
	minMaintenanceInterval time.Duration
	nextTime               func(ctx context.Context) (time.Time, error)
	periodEstimate         func() (time.Duration, bool)
}

// deferIfDue pushes t out to deferredRecheckAt(now) when it's already due (t <= now) and deps.
// deferralReason reports a reason -- the GetFutureTasks-side half of the admission-timing check; see
// GetFutureTasks's own doc comment for why only the cheap, uncached deferralReason is used here.
func (s *taskScheduler) deferIfDue(now, t time.Time) time.Time {
	if t.After(now) {
		return t
	}

	if reason := s.deps.deferralReason(); reason != "" {
		return deferredRecheckAt(now)
	}

	return t
}

// naturalSnapshotTask computes src's natural next Snapshot due time, ported from the old
// findClosestNextSnapshotTimeReadLocked minus its retryDueTime branch: an active retry's own due time
// already sits in queue, correctly, from Execute's own re-admission (see admitLocked's doc comment), and
// Admit's sooner-wins merge protects it from ever being overridden by this natural recomputation running
// again -- so GetFutureTasks never needs to know whether a retry is in progress at all.
func (s *taskScheduler) naturalSnapshotTask(now time.Time, rt retryTierSettings, src futureSourceInput) (Task, bool) {
	if src.paused || src.snapshotInProgress {
		return Task{}, false
	}

	cKey := cadenceKey{repo: src.repo, source: src.source, typ: TaskSnapshot}

	s.mu.Lock()
	lastAttempted := s.lastAttempted[cKey]
	complete, hasCompletion := s.lastComplete[cKey]
	s.mu.Unlock()

	previous := complete.at
	if lastAttempted.After(previous) {
		previous = lastAttempted
	}

	policyT, ok := src.pol.NextSnapshotTime(previous, now)
	if !ok {
		return Task{}, false
	}

	periodEstimate := func() (time.Duration, bool) {
		hasTimesOfDayOrCron := len(src.pol.TimesOfDay) > 0 || len(src.pol.Cron) > 0
		return schedulePeriodEstimate(src.pol.IntervalSeconds, hasTimesOfDayOrCron, src.pol.NextSnapshotTime, now)
	}

	period, periodOK := periodEstimate()
	often := !periodOK || rt.isOften(period)

	t := s.deferIfDue(now, rt.floor(policyT, complete.at, hasCompletion, often))

	task := Task{Repo: src.repo, Source: src.source, Type: TaskSnapshot, Origin: OriginScheduled, NextExecutionTime: t}
	classify(&task, rt, periodEstimate)

	return task, true
}

// naturalVerifyTask is naturalSnapshotTask's Verify counterpart, including the same busy-loop gate the
// old findClosestNextVerifyTimeReadLocked had (a source with no complete snapshot must not offer a Verify
// at all, or the scheduler would recompute "due now" forever with nothing ever advancing past it). Every
// admission -- not just a follow-up -- sets Param["snapshotID"] from the source's current last-complete
// snapshot, since that's part of this Task's identity (see Task.key()'s doc comment).
func (s *taskScheduler) naturalVerifyTask(now time.Time, rt retryTierSettings, src futureSourceInput) (Task, bool) {
	if src.verifyPol.SchedulingPolicy.Manual || src.paused || src.verifyInProgress {
		return Task{}, false
	}

	snapKey := cadenceKey{repo: src.repo, source: src.source, typ: TaskSnapshot}
	verifyAttemptKey := cadenceKey{repo: src.repo, source: src.source, typ: TaskVerify}

	s.mu.Lock()
	lastCompleteSnapshot, hasCompleteSnapshot := s.lastComplete[snapKey]
	lastAttemptedVerify := s.lastAttempted[verifyAttemptKey]
	s.mu.Unlock()

	if !hasCompleteSnapshot || lastCompleteSnapshot.manifest == nil {
		return Task{}, false // nothing to verify yet
	}

	previous := src.lastVerificationTime
	if lastAttemptedVerify.After(previous) {
		previous = lastAttemptedVerify
	}

	policyT, ok := src.verifyPol.NextVerifyTime(previous, now)
	if !ok {
		return Task{}, false
	}

	periodEstimate := func() (time.Duration, bool) {
		sp := src.verifyPol.SchedulingPolicy
		hasTimesOfDayOrCron := len(sp.TimesOfDay) > 0 || len(sp.Cron) > 0
		return schedulePeriodEstimate(sp.IntervalSeconds, hasTimesOfDayOrCron, src.verifyPol.NextVerifyTime, now)
	}

	period, periodOK := periodEstimate()
	often := !periodOK || rt.isOften(period)

	t := s.deferIfDue(now, rt.floor(policyT, src.lastVerificationTime, src.hasVerification, often))

	task := Task{
		Repo: src.repo, Source: src.source, Type: TaskVerify, Origin: OriginScheduled, NextExecutionTime: t,
		Param: map[string]string{"snapshotID": string(lastCompleteSnapshot.manifest.ID)},
	}
	classify(&task, rt, periodEstimate)

	return task, true
}

// naturalMaintenanceTask computes repo's natural next Maintenance due time: maintenance's own
// TimeToAttemptNextMaintenance, floored by minMaintenanceInterval since its last completion.
// minMaintenanceInterval has no role in retry timing anymore -- unlike the old srvMaintenance, a failed
// Maintenance task now goes through the same classify/TakeRetry tiers as everything else; this floor only
// keeps a SUCCESSFUL cycle from being proposed again too soon, the same way rt.floor does for occasional-
// class sources.
func (s *taskScheduler) naturalMaintenanceTask(ctx context.Context, now time.Time, rt retryTierSettings, m futureMaintenanceInput) (Task, bool) {
	nmt, err := m.nextTime(ctx)
	if err != nil {
		return Task{}, false
	}

	// A zero time is maintenance's own "don't run here" sentinel (e.g. this connection isn't maintenance's
	// owner) -- not an error, but not a real due time either. The old getSchedulerItems checked this
	// explicitly (!nextMaintenanceTime.IsZero()) before ever registering a scheduler.Item; admitting a
	// Task with a zero NextExecutionTime here would make it a bogus "always overdue" entry that wins
	// EarliestQueueTime() against every real due time in the queue.
	if nmt.IsZero() {
		return Task{}, false
	}

	cKey := cadenceKey{repo: m.repo, source: m.repo, typ: TaskMaintenance}

	s.mu.Lock()
	complete, hasCompletion := s.lastComplete[cKey]
	s.mu.Unlock()

	if hasCompletion {
		if floor := complete.at.Add(m.minMaintenanceInterval); floor.After(nmt) {
			nmt = floor
		}
	}

	t := s.deferIfDue(now, nmt)

	task := Task{Repo: m.repo, Source: m.repo, Type: TaskMaintenance, Origin: OriginScheduled, NextExecutionTime: t}
	classify(&task, rt, m.periodEstimate)

	return task, true
}

// GetFutureTasks is the periodic admission pass: computes every source's natural Snapshot/Verify due time
// and every connected repo's natural Maintenance due time, classifies each, and Admits them all in one
// batch. Safe to call on a fixed period with no knowledge of any active retry -- Admit's sooner-wins merge
// means a natural recomputation here can never override a pending backoff; it just loses that merge for
// the affected key and nothing changes. A source skipped here entirely (paused, or an in-progress flag
// set) builds no Task at all, matching the old sourceManager's own early returns.
//
// Uses only the cheap, uncached deferralReason to push an already-due admission out (deferIfDue) --
// deliberately NOT the real 30-second stableDeferralReason double-check, which belongs in Execute instead
// (see Execute's own doc comment): this pass runs on its own period, independent of when a task's timer
// actually fires, so a deferral decided here could go stale by the time the task is actually popped.
func (s *taskScheduler) GetFutureTasks(ctx context.Context, now time.Time, rt retryTierSettings, sources []futureSourceInput, maints []futureMaintenanceInput) {
	var tasks []Task

	for _, src := range sources {
		if task, ok := s.naturalSnapshotTask(now, rt, src); ok {
			tasks = append(tasks, task)
		}

		if task, ok := s.naturalVerifyTask(now, rt, src); ok {
			tasks = append(tasks, task)
		}
	}

	for _, m := range maints {
		if task, ok := s.naturalMaintenanceTask(ctx, now, rt, m); ok {
			tasks = append(tasks, task)
		}
	}

	s.Admit(tasks)
}

// RequestManualOutcome is what RequestManual decided, so an API handler can show the right popup.
type RequestManualOutcome int

const (
	ManualAdmitted RequestManualOutcome = iota
	ManualPaused
	ManualConflict
)

// manualConflictToleranceMinutes is the window RequestManual's Conflict pre-check uses.
const manualConflictToleranceMinutes = 15

// RequestManual is the UI-triggered manual "Snapshot now"/"Verify now" path. Rejects a paused source
// first -- checked BEFORE Conflict, a distinct outcome/message -- then pre-checks Conflict within a
// 15-minute window; on neither rejection, builds a Task (Origin: OriginManual, due now) and admits it
// through the exact same classify+Admit gatekeeper every other origin uses.
//
// For TaskVerify, sets Param["snapshotID"] from the source's current last-complete snapshot (taskScheduler's
// own lastComplete map) -- every Verify admission needs this to key correctly (see Task.key()'s doc
// comment), not just the natural/follow-up ones GetFutureTasks/Execute build. Any snapshotID already in
// param is overridden; param may be nil.
func (s *taskScheduler) RequestManual(repo, source string, taskType TaskType, param map[string]string, paused bool, rt retryTierSettings) RequestManualOutcome {
	if paused {
		return ManualPaused
	}

	if s.Conflict(repo, source, taskType, manualConflictToleranceMinutes) {
		return ManualConflict
	}

	if param == nil {
		param = map[string]string{}
	}

	if taskType == TaskVerify {
		s.mu.Lock()
		complete := s.lastComplete[cadenceKey{repo: repo, source: source, typ: TaskSnapshot}]
		s.mu.Unlock()

		if complete.manifest != nil {
			param["snapshotID"] = string(complete.manifest.ID)
		}
	}

	task := Task{Repo: repo, Source: source, Type: taskType, Origin: OriginManual, NextExecutionTime: clock.Now(), Param: param}
	classify(&task, rt, func() (time.Duration, bool) { return 0, false }) // manual: classify zeroes budgets regardless; estimate is never consulted

	s.Admit([]Task{task})

	return ManualAdmitted
}

// EarliestQueueTime returns the earliest NextExecutionTime across queue, for the one scheduler.Item this
// taskScheduler registers with internal/scheduler (see Server.getSchedulerItems).
func (s *taskScheduler) EarliestQueueTime() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		earliest time.Time
		found    bool
	)

	for _, t := range s.queue {
		if !found || t.NextExecutionTime.Before(earliest) {
			earliest, found = t.NextExecutionTime, true
		}
	}

	return earliest, found
}

// NextTaskTime returns repo+source+typ's next-execution time, for sourceManager.Status() to surface --
// a passive read of the one real queue, never a second computation of its own. A task already ready or
// running reports "now" (it's as due as it can possibly be). For TaskVerify, matches regardless of
// target, reporting whichever is soonest if more than one is queued.
func (s *taskScheduler) NextTaskTime(repo, source string, typ TaskType) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, t := range s.runningTasks {
		if t.Repo == repo && t.Source == source && t.Type == typ {
			return clock.Now(), true
		}
	}

	for _, t := range s.readyTasks {
		if t.Repo == repo && t.Source == source && t.Type == typ {
			return clock.Now(), true
		}
	}

	var (
		earliest time.Time
		found    bool
	)

	for _, t := range s.queue {
		if t.Repo == repo && t.Source == source && t.Type == typ {
			if !found || t.NextExecutionTime.Before(earliest) {
				earliest, found = t.NextExecutionTime, true
			}
		}
	}

	return earliest, found
}

// DropRepo removes every queue/readyTasks entry for repo, and every lastAttempted/lastComplete entry
// keyed to it -- a disconnected repo's tasks must not linger waiting to run against a connectedRepo
// that's about to be torn down (mirrors stopAllSourceManagersLocked's own "stop everything for this repo"
// teardown). Entries already in runningTasks are left alone: they finish or fail on their own (run's own
// repo lookup fails first for anything that tries), and any retry they attempt to re-admit afterward
// simply never resolves this repo id again.
func (s *taskScheduler) DropRepo(repo string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for k := range s.queue {
		if k.repo == repo {
			delete(s.queue, k)
		}
	}

	kept := s.readyTasks[:0]

	for _, t := range s.readyTasks {
		if t.Repo != repo {
			kept = append(kept, t)
		}
	}

	s.readyTasks = kept

	for k := range s.lastAttempted {
		if k.repo == repo {
			delete(s.lastAttempted, k)
		}
	}

	for k := range s.lastComplete {
		if k.repo == repo {
			delete(s.lastComplete, k)
		}
	}
}
