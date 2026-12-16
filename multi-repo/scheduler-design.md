# Centralized Task Scheduler — Design Doc

Implements the model agreed in `psuedo.txt`. Confirms scope, maps pseudocode onto
real Go types/files, and lists the decisions needed before any code is written.

**Status (updated 2026-11-12):** the `taskScheduler` port described here is
**not implemented yet**. Multi-repo Stage 1 shipped first, on the pre-port
code (per-source `scheduler.Item`s, `srvMaintenance` moved into
`connectedRepo`). This port lands later and deletes `srvMaintenance`/`maint`
as described in §1 and §10.

## 1. Scope — what actually gets rewritten

Yes, this replaces `source_manager.go`'s scheduling internals wholesale. It does
**not** touch:

| Stays as-is | Why |
|---|---|
| `internal/scheduler/` (single timer/wait primitive) | Already correct, already has its own test suite; we only feed it a different "time to top of queue" computation. |
| `internal/sleepable/` | Real-delta-time wait, degenerates to near-instant when overdue. Nothing to change. |
| `retry_tier.go`'s math (`schedulePeriodEstimate`, `isOften`, `floor`, `retryDelays`) | The often/occasional classification formula is unchanged; only *where* the result is stored changes (per-task fields instead of a per-source cached flag). |
| `verifier.go` wake-gap detection | Still UI-staleness-only, per the earlier consolidation. |
| `snapshot_verify*.go` (`checkPack` live-recheck, `runSnapshotVerify`, etc.) | The actual snapshot/verify work. The new model only changes *what decides to call these and when they retry*. |
| `snapshotmaintenance.Run`/`maintenance.RunExclusive` (the actual maintenance work) | Unchanged — only what decides to call it and when it retries changes, same as Snap/Verify. |

**Maintenance is folded in, not kept separate.** Earlier in this session,
"Maintenance stays separate" meant *parallelism*: kopia's GC safety-window
design requires Maintenance to be able to run concurrently with Snapshot and
Verify, which it still can — `Admit`'s uniqueness is keyed by Repo+Source+Type (updated 2026-11-12), and
Maintenance gets `TaskType: TaskMaintenance` with `Source` set to the repo
itself, a key that never collides with any source's SNAP/VERIFY key. The
worker pool already runs different-key tasks concurrently today (that's how
a source's own Snapshot and Verify already run side by side). So Maintenance
participating fully in the generic `Task`/`Admit`/`classify`/`TakeRetry`
model doesn't threaten that parallelism — it was never in tension with it.
What *does* change: Maintenance currently runs its own dedicated goroutine
and trigger channel (`srvMaintenance`, server_maintenance.go), with its own
cached `cachedNextMaintenanceTime` refreshed on events — the exact stale-
cache pattern this session already eliminated for Snapshot/Verify. All of
`srvMaintenance`'s goroutine/channel/cache gets deleted; `GetFutureTasks`
reads `maintenance.TimeToAttemptNextMaintenance` fresh each period instead,
same as it reads each source's schedule.
Maintenance's retry also gets fully unified: no bespoke retry logic. It uses
the exact same `classify`/`TakeRetry`, the exact same often/occasional
preferences (`retryTierThresholdHours`, `oftenRetry*`, `occasionalRetry*`) as
Snap/Verify — a failure is a failure, regardless of task type. `classify`'s
period-estimate input (today, per-source schedule spacing) generalizes to
"this task's own regular-run spacing," which for Maintenance is its full/quick
cycle period from `maintenance.GetSchedule`. `minMaintenanceInterval` survives
only as a floor on `GetFutureTasks`' due-time computation (maintenance can't
be attempted sooner than this, failure or not) — it has no role in retry
timing anymore, since retry now goes through the same tiers as everything
else.

What's deleted/replaced in `source_manager.go`: the `requests` channel, `retryState`,
`schedule()`/`runAttempt()`/`runScheduled*` wrappers, `findClosestNextSnapshotTimeReadLocked`/
`...VerifyTimeReadLocked`, `getNextSnapshotTime`/`getNextVerifyTime`. All of that
logic's job — "decide when this source's next task is due, hold it, fire it,
retry it" — moves into one new centralized type.

`retry_tier.go`'s `retryState`/`advanceRetryState`/`retryDueTime` (the
per-source cached-state version) are also deleted — due-ness becomes queue
membership, not a recomputed/cached flag, so there's nothing left for that type
to cache.

## 2. Data model

```go
type TaskType int
const (
    TaskSnapshot TaskType = iota
    TaskVerify
    TaskMaintenance
)

type TaskOrigin int
const (
    OriginScheduled TaskOrigin = iota
    OriginManual
    OriginFollowup
)

type Task struct {
    Repo               string
    Source             string          // matches whatever key source_manager uses today (SourceInfo string form)
    Type               TaskType
    Origin             TaskOrigin      // display-only; no behavior branches on it
    QuickRetries       RetryBudget     // {remaining int, intervalMinutes int}
    OccasionalRetries  RetryBudget
    NextExecutionTime  time.Time
    Param              map[string]string // Verify mode/percent are NOT carried here (§5): they're
                                          // source policy, re-read fresh at execution time, so a
                                          // mid-flight preference change can't be contradicted by a
                                          // follow-up VERIFY built from stale Param. What Param DOES
                                          // carry: every TaskVerify sets Param["snapshotID"] to the
                                          // manifest ID it targets — and that value is part of this
                                          // task's identity key (key(), below), not just a comparison
                                          // signal checked ad hoc at admission time.
}

type RetryBudget struct {
    Remaining        int
    IntervalMinutes  int
}

// key identifies "the same task" everywhere — queue/readyTasks/runningTasks lookups, admitLocked, and
// Execute's own delete. Repo+Source+Type for TaskSnapshot/TaskMaintenance, additionally distinguished by
// target snapshot for TaskVerify. Two Verifies for different snapshots simply have different keys: no
// explicit comparison logic is needed anywhere to tell them apart, the map lookup itself does it. This
// replaces an earlier, more complicated draft — per-field Param comparisons scattered through
// admitLocked, plus a Task.ID-guarded delete in Execute to stop two different-target Verifies colliding
// in runningTasks — seen in retrospect as solving the same problem with more moving parts than the
// problem needed. With different targets at different keys, there is no collision to guard against in
// the first place.
// Repo is part of the key (§10) for the same reason: once one process can hold several connected
// repositories, a source name is only unique WITHIN a repo, not guaranteed unique across all of them —
// folding Repo in removes that assumption instead of relying on it.
func (t Task) key() taskKey {
    target := ""
    if t.Type == TaskVerify {
        target = t.Param["snapshotID"]
    }
    return taskKey{repo: t.Repo, source: t.Source, typ: t.Type, target: target}
}
type taskKey struct { repo string; source string; typ TaskType; target string }
```

`classify(task)` sets `QuickRetries`/`OccasionalRetries` once, at build time,
from the existing often/occasional settings — same formula as today's
`isOften`, just written into the task instead of recomputed from a cached
`retryState` on every failure. Identical for all three `TaskType`s: for
`TaskMaintenance`, the period-estimate input is the full/quick cycle spacing
from `maintenance.GetSchedule` rather than a source's own schedule, but it
feeds the same threshold math and the same preferences — no
Maintenance-specific retry settings.

`getRetries` becomes an explicit method so the exhaustion check has no
implicit decrement-order dependence:

```go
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
```

`ok == false` means exhausted.

## 3. Global state and concurrency

One new type owns everything:

```go
type taskScheduler struct {
    mu            sync.Mutex
    queue         map[taskKey]Task   // keyed by Task.key() (§2) — upsert is O(1)
    readyTasks    []Task
    runningTasks  map[taskKey]Task
    lastAttempted map[cadenceKey]time.Time
    lastComplete  map[cadenceKey]completionInfo   // {at time.Time; manifest *snapshot.Manifest (SNAP only)}
    connected     map[string]bool                 // repo IDs currently connected; see §10 (updated 2026-11-12)
}
// cadenceKey is deliberately narrower than taskKey — Repo+Source+Type only, never target. lastAttempted/
// lastComplete represent this source's general attempt/completion cadence for natural-schedule purposes
// (§4's "next natural time from last success or last attempt"), not any one task's specific target — a
// periodic Verify's due-time computation shouldn't care which exact snapshot the last Verify happened to
// check, only when it last ran. Repo is included for the same reason it's in taskKey (§10): source names
// are only unique within a repo, not across every repo one process might have connected.
type cadenceKey struct { repo string; source string; typ TaskType }
```

`lastAttempted`/`lastComplete` are `Execute`'s own record of what it just did, written under the
same lock acquisition as the corresponding `runningTasks` update — not read from disk each period.
This matters: the currently-deployed code already does this correctly (`lastAttemptedSnapshotTime`/
`lastCompleteSnapshot` are in-memory fields on `sourceManager`, written synchronously at the moment of
attempt/completion, read under the same lock the due-time computation uses — no staleness window). An
earlier draft of this doc (§6/decision 3) said `GetFutureTasks` reads these "fresh from disk," which
would have been a regression: it would create exactly the gap where `taskScheduler` already knows a
task is running or just finished, but `GetFutureTasks`'s due-time computation doesn't yet, because it's
reading a separate, possibly-lagging source for the same fact. Putting both maps directly on
`taskScheduler`, written at the same instant as `runningTasks`, closes that gap structurally: there is
only one place this fact lives, so nothing can read a stale copy of it. `lastAttempted` feeds
`retryDueTime`-equivalent math (anchors the backoff delay); `lastComplete` feeds the natural-schedule
math (`pol.NextSnapshotTime`'s `previousSnapshotTime` input) and, for `TaskSnapshot`, carries the
manifest itself — `TaskVerify`'s own execution needs `m := lastCompleteSnapshot` to know what to
verify, same as today, not just a timestamp.

- One mutex. Psuedo's "reserve/release" comments map directly onto
  `mu.Lock()/Unlock()`.
- **Exactly one timer in the entire scheduler — no exceptions.** Both bugs
  fixed earlier this session were timing races born from state that should
  have been checked/updated atomically in one place but wasn't. The surest
  way not to repeat that class of bug is structural: there is exactly one
  timer in the whole process driving task execution, full stop.
  `internal/scheduler` already owns it (one goroutine, multiplexing a set of
  `scheduler.Item`s, each with its own next-run callback, always waking for
  the soonest one — this machinery is unchanged, per §1). `taskScheduler`
  does not start a timer of its own, anywhere, for anything — not for retry
  delays, not for manual tasks, not per worker. It registers exactly **one**
  `scheduler.Item`:
  - next-time callback: earliest `NextExecutionTime` across `queue` (a scan
    over the map's values — fine at this scale, no min-heap needed)
  - fire callback: `ExecuteTask`
  Every reason a task might need re-checking sooner — a retry delay
  elapsing, a manual request landing, a follow-up verify being admitted —
  goes through `Admit` writing into `queue`, which is the one piece of state
  this single item's next-time callback already watches. After `ExecuteTask`
  drains due entries into `readyTasks`, `internal/scheduler` re-asks the
  callback for the new earliest time and re-arms itself — ordinary recurring-
  item behavior, not a new mechanism. If any future change finds itself
  wanting a second timer, `Timer.rearm` call, or `time.After` anywhere in
  this code, that is the bug, by construction.
- Adding anything to `queue` with an earlier due time than the timer is
  currently waiting for must poke the timer to re-evaluate (same requirement
  `Timer.rearm` already has for retry delays). This belongs inside
  `admitLocked` itself (§5), not in `Admit`'s outer wrapper — `Execute`'s
  same-key retry path calls `admitLocked` directly, bypassing `Admit`
  specifically to avoid re-locking (§5), so a poke placed only in `Admit`
  would silently never fire for a retry, the one case where firing promptly
  matters most. One primitive, one place to get right, reached two ways.
  **The poke itself must be a non-blocking signal (a buffered channel of size
  1, select/default on send), never a direct synchronous call into
  `internal/scheduler`'s rearm API, and it is sent while `admitLocked` still
  holds `mu`.** `admitLocked` always runs under `mu`; if `internal/scheduler`'s
  rearm path were to synchronously invoke its own next-time callback (which
  reads `queue` under the same `mu`) on the poking goroutine, that would
  self-deadlock — the same goroutine trying to re-acquire a lock it's already
  holding. A non-blocking channel send sidesteps the question entirely: the
  actual re-evaluation happens on `internal/scheduler`'s own goroutine,
  whenever it next reads the channel, never synchronously on the caller's. A
  manual task due "now" relies on the same mechanism: it lands in `queue` via
  `Admit` → `admitLocked` like everything else, and the near-instant-when-
  overdue behavior of the timer promotes it to `readyTasks` within
  microseconds, same as a retried task would be.

## 4. Admission paths

| Caller | Writes to | Mechanism |
|---|---|---|
| `GetFutureTasks` (periodic) | `queue`, via `Admit` | `classify` each, then `Admit(tasks)` — bulk upsert by `key()`. (updated 2026-11-12) Loops over every connected repo, then that repo's own sources, so a path assigned to N repos yields N independent tasks. Schedule config comes from disk: one resolved policy per (repo, source), see §10 cadence layers; `lastAttempted`/`lastComplete` inputs come from `taskScheduler`'s own maps (§3), not disk. Skips paused sources entirely — no Task built at all, same as today's `if s.paused { return nil }` early-return. Any `TaskVerify` built here sets `Param["snapshotID"]` from the source's current `lastComplete` (every Verify admission needs this to key correctly, not just follow-ups). Includes one `TaskMaintenance` task per connected repo (Source = the repo) (updated 2026-11-12), due time from `maintenance.TimeToAttemptNextMaintenance`, floored by `minMaintenanceInterval` |
| `OnSuccess` follow-up verify | `queue`, via `Admit` | `classify`, then `Admit([verifyTask])` — same upsert, no bespoke path |
| `RequestManual` (UI-triggered) | `queue`, via `Admit` | Rejects+popups on a **paused** source first ("paused," not "conflict" — different message, checked before `Conflict`), then `Conflict(repo, source, type, 15min)` pre-check; reject+popup on conflict, else `classify` + `Admit([task])` — same gatekeeper as every other origin. For `TaskVerify`, `buildTask` also sets `Param["snapshotID"]` from current `lastComplete`, same as the other two callers — without it a manual Verify would key with an empty target and dedup incorrectly. (updated 2026-11-12) Signature is `RequestManual(repo, source, type, param)`; paused is checked on that repo's `sourceManager`. `RequestManualAll(source, type)` (the UI's "Snapshot now" main button) calls `RequestManual` once per connected repo the source is assigned to and returns per-repo results (admitted / conflict / paused) instead of N popups |

**Natural due-time anchor (carried forward unchanged, not reinvented):** a
source's natural due time is computed from whichever of `lastAttempted`/
`lastComplete` is *later* — a failed attempt still counts, so the natural
schedule doesn't immediately re-propose right after a failure — with an
additional floor at `lastComplete + threshold` for occasional-class sources
specifically (an often-class source's retry burst is short enough relative to
its own schedule that no floor is needed). This is exactly today's
`findClosestNextSnapshotTimeReadLocked` behavior (the
`lastAttemptedSnapshotTime`-vs-`lastCompleteSnapshot` comparison plus
`floor()`) — it answers "next natural time from last success or last
attempt?" and must be preserved in the port, not re-decided.

`Admit` is the one rule for every task, every origin, full stop: at most one
Task per `key()` (§2) — exactly Repo+Source+Type for `TaskSnapshot`/
`TaskMaintenance` (updated 2026-11-12), additionally distinguished by target snapshot
for `TaskVerify` — across `queue`/`readyTasks`/`runningTasks`, ever. It checks
all three, not just `queue` (an earlier draft's upsert only scanned `queue`,
which is exactly the gap that would let a retry's re-admission add a second
entry alongside one already sitting in `readyTasks`). The per-task rule
itself (`admitLocked`, §5) is shared between `Admit` and `Execute`'s own
same-key retry path — one implementation, not two. Because the identity check
is folded into the key itself, the rule is uniform for every `TaskType`, no
branching needed:
- a match already **running** → drop the new one; the next natural run
  covers it. For Verify this can only mean a genuine duplicate of the exact
  snapshot already running — a different target is simply a different key,
  so it was never going to match here in the first place.
- a match already in **readyTasks** → drop the new one; nothing can be
  sooner than "already waiting for a worker," so there's no time to compare
- a match already in **queue** → keep whichever `NextExecutionTime` is
  **sooner**, not whichever was computed most recently. This is the piece
  that makes `GetFutureTasks` safe to leave naive: it recomputes every
  source's natural schedule time every period, including sources that
  already have a retry pending sooner in `queue` — "sooner wins" means that
  routine recompute can never clobber a pending retry with a much later
  natural time, without `GetFutureTasks` needing to know a retry is active.
  It still gives the right answer for `OnSuccess`'s follow-up verify, always
  built with `NextExecutionTime: now` — the soonest anything still in
  `queue` can legitimately be, since `queue` only ever holds not-yet-due
  entries — so no special case is needed for that path either.
- no match anywhere → add to `queue`

An earlier draft reached this same "don't lose a Verify for different data
that's already running/ready/queued" goal with explicit `Param["snapshotID"]`
comparisons bolted onto each of these three checks individually, plus a
`Task.ID`-guarded delete in `Execute` to stop two different-target Verifies
from colliding in `runningTasks`. Both are gone — see §2's `key()` for why
folding the target into the key itself makes the whole problem disappear
rather than needing to be handled at each checkpoint.

`RequestManual` is not a separate insertion path — it's `Admit` plus one
extra gate in front of it (`Conflict`'s 15-minute window), which exists only
to decide whether to surface a popup instead of silently merging. There is no
longer a direct-to-`readyTasks` special case.

(updated 2026-11-12) `Conflict` matches on Repo+Source+Type, not Source+Type: a
running Snapshot of a path in one repo must not block a manual Snapshot of
the same path in another repo (the `Source` string, `user@host:/path`, is
identical in both).

## 5. Execution path

**No fixed worker pool.** An earlier draft sized a bounded pool at
`maxParallelSnapshots + 1`, intending the pool as "just large enough to never
be the bottleneck." That was wrong: a pool is a second concurrency limiter on
top of the real per-type gates (`beginUpload`/`maxParallelSnapshots` for
Snapshot, `snapVerifs.turn()`'s one-at-a-time serialization for Verify), and
a worker *blocked waiting its turn inside a gate* still occupies a pool slot.
Concretely: pool of 2, three sources with Verify ready — both workers pop a
Verify task and call `run`; one actually executes, the other blocks inside
`snapVerifs.turn()` waiting its turn. Both pool slots are now consumed by
Verify, so a due Snapshot with a free upload slot has no worker left to run
it, even though nothing actually prevents it from running right now.
Maintenance needing its own slot makes this worse, not better.

Fix: spawn one goroutine per task as `ExecuteTask` drains it from `queue`
into `readyTasks`, rather than maintaining a persistent pool of N workers
looping `Execute`. The real concurrency limits are already the per-type gates
inside `run(task)` — a goroutine spawned for a Verify task that has to wait
its turn simply blocks on its own, without occupying a slot anything else
needed. This also answers the separate "what does an idle worker do when
`readyTasks` is empty" question — there is no such worker: nothing is
spawned until there's an actual task to run, so there's no idle-wait,
busy-spin, or second wait-primitive to invent (which `internal/scheduler`'s
own sleepable timer already owns — see below).

```
ExecuteTask (timer-fired):
    mu.Lock()
    due := every queue entry whose NextExecutionTime <= now, moved into readyTasks
    mu.Unlock()
    for range due {
        go Execute()   // one goroutine per task. Execute pops its own entry from readyTasks
                        // under its own lock, so spawning more goroutines than there are
                        // entries (a race between two ExecuteTask drains, say) is harmless —
                        // an extra goroutine just finds nothing to pop and returns.
    }

Execute (one spawned goroutine's full body — not a persistent loop):
    mu.Lock()
    task := pop readyTasks front
    if task == nil { mu.Unlock(); return }   // lost the race to another spawn; nothing to do
    key := task.key()                        // Repo+Source+Type(+Target for Verify) — see §2
    cKey := cadenceKey{task.Repo, task.Source, task.Type}  // Repo+Source+Type, never Target — see §3
                                                            // (updated 2026-11-12) Repo was missing here
    runningTasks[key] = task
    lastAttempted[cKey] = now   // same lock acquisition as runningTasks — no window between them
    mu.Unlock()

    err := run(task)

    // The removal from runningTasks and any same-key retry re-insertion happen under ONE lock
    // acquisition, not two. A failure-to-Admit race is real otherwise: unlock after the removal, then
    // re-lock later for a separate Admit([task]) call, and there's a window where this task is in none
    // of queue/readyTasks/runningTasks — long enough for GetFutureTasks to race in, admit a natural-
    // schedule time into the now-empty slot, and have that natural time win on sooner-wins when the
    // retry's own Admit call finally lands, silently erasing the backoff delay. Closing the gap to zero,
    // not narrowing it, is what actually fixes it — same lesson as the schedule() double-trigger race
    // fixed earlier this session.
    var completedManifestID string
    mu.Lock()
    delete(runningTasks, key)   // keyed by task.key() — removes only this task's own entry; nothing
                                 // else can share this exact key (§2), so no guard is needed
    if err == nil {
        completedManifestID = <this run's manifest ID>   // captured now, under the lock, not re-read
                                                           // later unlocked (see the follow-up build below)
        lastComplete[cKey] = completionInfo{at: now, manifest: ...}   // same lock as the delete above
    } else if budget, ok := task.TakeRetry(); ok {
        task.NextExecutionTime = now.Add(time.Duration(budget.IntervalMinutes) * time.Minute)
        admitLocked(task)   // NOT Admit(task) — Admit takes its own lock, which would reopen exactly
                             // the gap this is closing. admitLocked assumes the lock already held here;
                             // same merge rule as Admit, factored out so there's one implementation, not two.
    }
    mu.Unlock()

    // The follow-up verify is a DIFFERENT key (same Repo+Source, Type Verify) than the one just removed above, so it never
    // shares a slot with it — the ordinary Admit() path (its own lock) is fine here, no race.
    if err == nil && task.Type == TaskSnapshot && resolvedPolicy(task.Repo, task.Source).VerifyNewData {
        // (updated 2026-11-12) was preferences.VerifyNewData; now per (repo, source) policy, §10
        verifyTask := buildFollowupVerify(task, completedManifestID)   // sets Param["snapshotID"] from the
                                       // value captured under the lock above — NOT a fresh, unlocked
                                       // read of lastComplete[...], which would race against any other
                                       // goroutine's concurrent write to a different key in the same map
                                       // (an unsynchronized map access is a data race in Go regardless of
                                       // whether the keys involved actually collide)
        // (updated 2026-11-12) buildFollowupVerify copies task.Repo: snapshot IDs are per repo
        classify(verifyTask)
        Admit([verifyTask])
    }
```

`admitLocked` is `Admit`'s per-task merge rule, factored out so both `Admit` (which takes the lock
itself, once, then calls `admitLocked` per task) and this same-key retry path (already holding the lock)
share one implementation:

```go
func (s *taskScheduler) admitLocked(t Task) {   // caller must already hold s.mu
    key := t.key()   // Repo+Source+Type(+Target for Verify) — see §2. The identity check is the lookup
                      // itself: a different Verify target is simply a different key, so no per-field
                      // comparison is needed here at all.
    if !s.connected[t.Repo] {
        return // (updated 2026-11-12) repo disconnected since this task was built — see §10
    }
    if _, ok := s.runningTasks[key]; ok {
        return // covered by the next natural run
    }
    if s.readyTasksHas(key) {
        return // nothing can be sooner than "already waiting for a worker"
    }
    if e, ok := s.queue[key]; ok {
        if t.NextExecutionTime.Before(e.NextExecutionTime) {
            e.NextExecutionTime = t.NextExecutionTime
            s.queue[key] = e
            s.pokeTimerIfEarlier(t.NextExecutionTime)   // belongs here, not in Admit — see §3
        }
        return
    }
    s.queue[key] = t
    s.pokeTimerIfEarlier(t.NextExecutionTime)
}

func (s *taskScheduler) Admit(tasks []Task) {
    s.mu.Lock()
    defer s.mu.Unlock()
    for _, t := range tasks {
        s.admitLocked(t)
    }
}
```

**Carries over, don't drop on port:** `uitask.Manager.completeTask` now turns
a `CancelReason`-tagged cancellation (`CancelTaskWithReason`, e.g. the stall
watchdog) into a real failure even when the task function itself returned
`nil` — fixed directly in `uitask_manager.go`, independent of this rewrite,
because kopia's real cancel path (`ctrl.OnCancel(uploader.Cancel)`) winds
down gracefully and reports no error of its own, same as a deliberate user
Stop; only `CancelReason` tells them apart. This fix lives below `run(task)`,
not in it, so the port doesn't need to touch it — it just needs to not break
it: whatever `run(task)` calls for each `TaskType` must still route through
`taskmgr.Run` (or an equivalent that applies this same fix), or a stall-abort
silently stops retrying again.

`run(task)` dispatches on `task.Type` directly to the real attempt logic —
`runScheduledSnapshot`/`runScheduledVerify` are deleted (per §1), not called.
Their bodies move into `run`, minus the bookkeeping `taskScheduler` already
owns (`defer set*InProgress(false)`, `runAttempt`'s `retryState` advance,
`refreshScheduler` — all superseded by `runningTasks` + `Admit`).
(updated 2026-11-12) `run` first resolves `cr := s.repos[task.Repo]` under
`serverMutex.RLock()` and releases it before any gate; a repo that is gone is
an ordinary failure. Every `rep` below is `cr.rep`:
- `TaskSnapshot` → `server.runSnapshotTask(ctx, task-equivalent of s.src, s.snapshotInternal)`
  — internally still gated by `beginUpload`/`endUpload` against
  `maxParallelSnapshots`. (updated 2026-11-12) Plus a per-repo upload gate
  (default 1) taken first, inside the global cap — see §10.
- `TaskVerify` → re-reads the source's current `lastCompleteSnapshot`/verify
  mode/percent (same as today — these are source *policy*, not task-specific,
  so they stay read fresh from source state rather than carried in
  `Task.Param`), calls `markVerifyAttempted()`, then
  `server.runQueuedVerifyOnce(ctx, rep, m, mode, percent)` — internally still
  serialized to one-at-a-time **per repo** via `cr.snapVerifs.turn()` (updated 2026-11-12), §10.
- `TaskMaintenance` → `server.runMaintenanceTask(ctx, dr)`, unchanged. No new
  gate: nothing else ever shares its Repo+Source+Type key (updated 2026-11-12), so `Admit` alone keeps
  it to one pending/running instance. Graceful shutdown needs the same
  cancellation `srvMaintenance.stop()` gave it (`cancelCtx` on a running
  maintenance when the server stops) — `taskScheduler`'s shutdown path must
  cancel the ctx passed into every in-flight `Execute` goroutine, same as it
  would for any other running task (there's no fixed pool to shut down, per
  §5/§6 — just whatever goroutines are currently executing).
`refreshStatus` still needs to run after each attempt (UI-visible last-run
info) — called directly from `Execute`, not from a deleted `runAttempt`.

## 6. Decisions (confirmed)

1. **Worker concurrency: one goroutine per task, no fixed pool.** Revised —
   an earlier draft sized a bounded pool at `maxParallelSnapshots + 1`,
   reasoning that the pool's size was "a non-decision" since the real gates
   live inside `run(task)`. That reasoning had a hole: a worker *blocked
   inside a gate* still occupies a pool slot, so a small fixed pool can starve
   unrelated due work (§5's worked example — two Verify tasks exhaust a
   pool of 2 inside `snapVerifs.turn()`, leaving a due Snapshot with no
   worker despite a free upload slot). Snapshot and Verify's existing,
   independent concurrency gates — `beginUpload`/`endUpload` (server.go)
   bounding Snapshot by `maxParallelSnapshots`; `runQueuedVerifyOnce` →
   `runQueuedVerify` (snapshot_verify_run.go) hard-serializing Verify to
   one-at-a-time via `s.snapVerifs.turn()` — stay exactly as they are,
   unchanged, called from inside `run(task)` per `task.Type`. But instead of
   a fixed pool sized to guess at how many might be waiting inside those
   gates at once, `ExecuteTask` spawns one goroutine per task as it drains
   `queue` into `readyTasks` (§5). The gates are the only real concurrency
   limiter; nothing artificially caps how many goroutines can be *waiting*
   on them. (updated 2026-11-12) With several repos, Snapshot is gated by a
   per-repo upload gate (default 1) inside the global `maxParallelSnapshots`
   cap, and Verify by `snapVerifs` per repo (§10).
2. **`sourceManager` stays, thinner.** Scheduling logic (channel, retryState,
   schedule/runAttempt/runScheduled*, findClosestNext*Time) moves out
   entirely into `taskScheduler`. Non-scheduling responsibilities (pause
   state, status reporting) stay on `sourceManager`, now reading from /
   calling into `taskScheduler` instead of owning scheduling state itself —
   including `lastAttempted`/`lastComplete` (§3): `sourceManager` reads these
   from `taskScheduler` for status display rather than keeping its own copy,
   same reasoning as #4 below for `runningTasks`. One authoritative place per
   fact, not two structs that could drift.
3. **`GetFutureTasks` spans both memory and disk, correctly this time.**
   Source schedule config and task-history.db are genuinely disk-backed and
   read fresh each period (updated 2026-11-12): schedule config is one resolved
   policy per (repo, source), §10 cadence layers. `lastAttempted`/`lastComplete` are not — they live
   on `taskScheduler` (§3), written synchronously by `Execute` at the same
   instant `runningTasks` changes, so there is no window where `taskScheduler`
   knows a task ran but `GetFutureTasks`'s due-time computation doesn't.
   `GetFutureTasks` can still stay naive about retries — it never needs to
   check whether a source already has one pending — because `Admit`'s
   sooner-wins merge (§4) protects any pending sooner retry from being
   clobbered by a later natural-schedule time computed in the same pass.
4. **Tasks/History UI reads both.** `task-history.db` remains the record of
   completed attempts (written post-hoc, unchanged). But today's live
   "in progress" indicator comes from in-memory flags
   (`snapshotInProgress`/`verifyInProgress` on `sourceManager`), not from the
   DB — so the UI's status call must also read `runningTasks` (via
   `sourceManager`/`taskScheduler`) for current execution state, or live
   "running" status disappears until a task finishes and gets written to the
   DB. `task-history.db` → history; `runningTasks` → live status.
   (updated 2026-11-12) With several repos, `task-history.db` rows need a repo id
   (the Tasks page Target column and per-repo health read it) — a
   prerequisite before a second repo, §10.
   Minimum addition: once `TakeRetry` returns `ok=false` after a failure (no
   more budget, no active cycle), the status call should surface that plainly
   — e.g. "retries exhausted; next scheduled <natural time>" — rather than
   silent wait. This needs no new state: `queue`'s entry for that key already
   carries the natural-schedule `NextExecutionTime` `GetFutureTasks` computed,
   and "last attempt failed" is already known from `lastComplete`/the last
   `task-history.db` row. Surfacing it is a status-rendering detail, not a
   scheduling one.
   **The "Future" tab is a passive view over `queue ∪ readyTasks`, live —
   not a separate computation.** If the UI backend had its own "what's
   coming up" logic, independently re-deriving candidates from policy and
   schedule, it could disagree with what the scheduler actually has
   admitted and deduped — showing a task `Admit` would have merged away, or
   missing one correctly waiting in `queue`. Reading `taskScheduler`'s own
   live state directly means there is exactly one "what's coming up"
   computation in the system (`GetFutureTasks` → `Admit` → `queue`/
   `readyTasks`), and the tab can never drift from what will actually
   happen, because it isn't a second guess — it's the same data.
5. **Process restart: `queue`/`readyTasks`/`runningTasks`/retry budgets are
   memory-only, and that's intentional** (confirmed earlier this session — no
   new persisted scheduling table). What's *not* lost on restart:
   `lastComplete` is rehydrated from real on-disk manifests on startup/refresh
   (updated 2026-11-12: per repo, from that repo's own manifests, on `ConnectRepo`)
   — today's code already does this (`s.lastCompleteSnapshot = sn`, read from
   actual snapshot manifests, not a cache of a cache) — so a restart does not
   cause a duplicate/extra snapshot: `GetFutureTasks`'s natural-schedule
   computation is anchored on real data either way. What *is* lost is only the
   in-flight retry cycle itself (attempts-used count) — a source mid-retry at
   restart simply starts a fresh cycle via `classify` next time it fails,
   rather than continuing the old one. That's a deliberate, accepted
   consequence of staying in-memory-only, not a correctness bug — stated
   explicitly here since it was discussed but never written down.

## 7. File-level impact

- `internal/server/source_manager.go` — scheduling logic removed; replaced by
  calls into the new `taskScheduler`. Non-scheduling responsibilities (if any
  survive #2 above) stay.
- `internal/server/retry_tier.go` — classification math reused by `classify`;
  `retryState`/`advanceRetryState`/`retryDueTime` deleted.
- `internal/server/server.go` — wiring updated to start `taskScheduler`
  instead of per-source goroutines. `beginUpload`/`endUpload`/
  `maxParallelSnapshots` untouched (updated 2026-11-12): plus the per-repo upload
  gate on `connectedRepo`, §10.
- `internal/scheduler/`, `internal/sleepable/` — untouched.
- `internal/server/verifier.go`, `snapshot_verify*.go` — untouched, including
  `snapVerifs`'s one-at-a-time gate.
- `internal/server/server_maintenance.go` — `srvMaintenance`'s goroutine,
  `triggerChan`, `closed`, `cachedNextMaintenanceTime`/`refresh`/
  `refreshLocked`/`nextMaintenanceTime`, `beforeRun`/`afterFailedRun` all
  deleted. `maybeStartMaintenanceManager` either goes away entirely or
  shrinks to whatever one-time setup `runMaintenanceTask` itself still needs
  (the read-only/non-direct-repo eligibility check). The `"maintenance"`
  `scheduler.Item` registration in `getSchedulerItems` (server.go:1345-1351)
  is removed — Maintenance's due time now flows through `GetFutureTasks`
  like everything else, under the one `taskScheduler` item.
- New file: `internal/server/task_scheduler.go` (Task, `key()`, taskScheduler,
  Admit, admitLocked, Conflict, classify, getRetries, ExecuteTask, Execute,
  RequestManual).
- (updated 2026-11-12) Multi-repo deltas (§10): `taskScheduler.connected`, repo in
  `Conflict`/`RequestManual`, new `RequestManualAll`, `cadenceKey` fix,
  `ConnectRepo`/`DisconnectRepo` hooks, per-repo `snapVerifs`, verifier poller
  loop, `taskstore` repo column, `resolvedPolicy(repo, source)`.

## 8. Tests needing a rewrite

`source_manager_retry_test.go`, `source_manager_scheduling_test.go`,
`scheduler_simulation_test.go` — all rewritten against `taskScheduler`.
`retry_tier_test.go`'s classification-math subtests survive; its
due-time/cache subtests don't (nothing left to cache).

## 9. Evaluated and discarded

A later reviewer without this session's context flagged several of these
independently — recorded here so they don't get re-litigated from scratch
each time, and so the actual reasoning (not just the verdict) travels with
the doc.

**Pre-flight connectivity/stability gates — the biggest recurring one.**
Proposed twice, independently, in two forms: (1) a background checker that
pings the repo/storage on an interval and holds off running tasks while
"unstable"; (2) gating task admission on OS sleep/wake events instead (so a
task doesn't fire into a machine that just woke and hasn't reconnected yet).
Both rejected, for compounding reasons:
- **Resource cost.** A ping against cloud storage (S3/B2/GCS) is a billed API
  call, recurring forever, whether or not anything's ever wrong. On battery,
  any recurring wakeup works directly against the sleep/power-saving this
  server already manages carefully (`wakeGraceMinutes`, `keepAwake`).
- **Accuracy.** A reachability check answers "can I reach it," not "will a
  real read/write succeed" — auth token expiry mid-session, rate limiting
  that only appears under real load, a slow specific object, DNS flapping
  between the check and the real attempt. The stall watchdog (already fixed
  this session — see the `CancelReason` note above) is strictly better: it
  measures actual operation progress during a real attempt, not a proxy for
  it, and it already correctly triggers the retry tiers.
- **Structural.** Any such gate is a second, independently-maintained signal
  that admission has to consult, parallel to — and able to drift out of sync
  with — the actual attempt. That's exactly the shape of
  `systemRecentlyUnstable`/`cancelBackgroundTasksForInstability`, deleted
  earlier this session specifically because it caused real, confirmed bugs
  (a stale cached placeholder; tasks silently skipped for reasons divorced
  from whether they'd actually have failed). Swapping the detection
  mechanism (ping vs. a real OS sleep/wake event) doesn't change this —
  *gating admission* on a separate signal is the problem, not the signal's
  reliability. A real OS sleep/wake event was also considered on its own
  technical merits: macOS only exposes it via IOKit, meaning CGo bridging —
  a bigger lift than anything else in this server's power-management code,
  which deliberately shells out to `caffeinate` today specifically to avoid
  CGo's cross-compilation and codesigning complications.
  Verdict: a failure is a failure, handled uniformly by the existing
  often/occasional retry tiers, regardless of cause (network down, storage
  error, or anything else) — no special-casing by cause, consistent with
  every other retry-handling decision in this doc. If a real-world retry
  budget turns out too short for how long a laptop is realistically offline,
  that's a tuning question for the existing `oftenRetryIntervalMinutes`/
  `occasionalRetry*` preferences, not a case for a new subsystem.
  **Accepted consequence:** a laptop that wakes with several sources overdue
  at once fires every one of them, and each burns through its quick-retry
  budget in parallel if the network isn't back yet — observed live this
  session (four consecutive incomplete attempts in roughly an hour). This is
  the direct, known cost of the verdict above, not an oversight.

**A small, bounded "wake grace" delay instead of a full gate.** A lighter
middle ground was also considered: on a detected wake, nudge the very next
due time by a small fixed delay (10-15s, enough for Wi-Fi/VPN to
reconnect) rather than gating admission outright. Shelved, not because it's
wrong, but because it's unnecessary complexity on top of what the retry tiers
already do — `oftenRetryIntervalMinutes` already provides a short backoff
before the first retry, which already absorbs exactly this case. Revisit only
if real-world data shows the first post-wake attempt failing often enough to
matter.

**`lastSuccessfulRun` as a separate cached field with a tolerance window.**
An early phrasing of the `lastAttempted`/`lastComplete` fix (§3) proposed a
dedicated "last successful run" timestamp, checked with a tolerance band
before admitting a task. Reworked into what's in §3 instead: `lastAttempted`/
`lastComplete` live directly on `taskScheduler`, written synchronously by
`Execute` at the same lock acquisition as `runningTasks` — a single
authoritative value with no tolerance window, rather than a second cache that
could itself drift from the thing it's approximating. Same reasoning as the
stability-gate rejection above: prefer closing a gap structurally over
papering over it with a band of "probably fine."

**"No bespoke dedup, no snapshot-identity tracking" for the follow-up
verify — partially walked back.** Much earlier in this session, `OnSuccess`'s
follow-up verify was deliberately simplified to go through plain `Admit`
with no identity tracking at all, specifically to avoid reasoning about
"same snapshot vs. different snapshot." That held for the **queued/ready**
case — sooner-wins and fresh-re-read-at-execution-time make identity
irrelevant there. It broke down for the **running** case: a Verify already
in flight captured `lastComplete` once, at start, and won't notice a newer
snapshot completing mid-run, so dropping a follow-up for that newer snapshot
could mean it never gets verified promptly. The fix (§4/§5) is narrower than
undoing the original simplification — `Param["snapshotID"]` exists solely to
let `admitLocked` tell "redundant with what's running" apart from "targets
different data," only for the one case (`running`, `TaskVerify`) where that
distinction is load-bearing. Queued/ready Verify admission still needs no
identity check at all.

**Gating promotion on `runningTasks` occupancy, as the fix for the same-key
`runningTasks` overwrite.** The `snapshotID` fix surfaced a follow-on bug:
`runningTasks` is one slot per key, so a second same-key Verify (B) reaching
`Execute` overwrites the first's (A's) entry there, and A's completion then
deletes B's entry instead of its own — which, traced all the way through
(see the corrected `runningTasks` note in §4), is a real duplicate-work bug:
`runningTasks` can go empty while B is still genuinely running (possibly for
hours), during which `Admit`'s running-check finds no match and lets a fully
redundant Verify for the same snapshot through, with real cost against
cloud storage. An earlier pass at this doc first called the overwrite
harmless and only then, under further review, found the duplicate-admission
path — worth recording precisely *because* the quicker read was wrong, and
reviewing it a second time is what caught it.
Two fixes were weighed: (1) have `ExecuteTask`'s drain step and the timer's
own next-time computation skip a `queue` entry whose key is already occupied
in `runningTasks`, with the occupying task's completion explicitly waking
anything left waiting; (2) give every `Task` a unique `ID` and guard
`Execute`'s delete so it only removes a `runningTasks` entry that's still
its own (`r.ID == task.ID`). (2) shipped briefly, as a one-line guard at the
single point where the bug originated (the delete, not the write) — see the
next entry for why it didn't stay.

**`Task.ID`-guarded delete, superseded by folding the target into the key
itself.** (2) above worked, but it was solving "two different-target
Verifies collide in `runningTasks`" by detecting and tolerating the
collision after the fact, one checkpoint at a time — the guard in `Execute`,
plus (from the `snapshotID` fix before it) explicit `Param["snapshotID"]`
comparisons bolted onto `admitLocked`'s `running` check, with an `else if`
bug along the way from trying to extend the same comparison to `readyTasks`
too. Three patches, each correct in isolation, accumulating around one root
cause: `taskKey` only ever encoded Source+Type, so two legitimately
different pieces of work could be forced to share one map slot in the first
place. Widening `key()` (§2) to include the target snapshot for `TaskVerify`
removes the root cause instead of patching around it: different targets are
different keys, so there's no collision to guard against, detect, or compare
away, at any of the three checkpoints, ever. `Task.ID` is gone entirely —
nothing needs it once nothing can collide. `admitLocked` (§4/§5) is back to
its original three-bullet form, uniform across every `TaskType`, no
branching. This was flagged as "widening the key... was considered and
rejected" in an earlier pass of this doc, rejected at the time specifically
for `runningTasks` concurrency tracking (fiction at the execution level,
since `snapVerifs` still serializes) — rejecting *that* was correct; it just
turned out to be the wrong question. The key was never about tracking
concurrency. It's about not conflating two different pieces of work that
happen to share a source and a type.

**Making `GetFutureTasks` retry-aware.** Considered as a fix for "a routine
recompute could clobber a pending retry with a later natural-schedule time"
— have `GetFutureTasks` check each source's active retry state before
proposing a natural due time, so it never offers a competing time. Rejected
in favor of `Admit`'s sooner-wins merge rule (§4), which protects any
pending sooner retry automatically, for any caller, without `GetFutureTasks`
needing to know retries exist at all. Keeps `GetFutureTasks` simple and
keeps the uniqueness/precedence logic in exactly one place (`admitLocked`).

**Battery level / AC-vs-battery-aware scheduling, and startup staggering on a
wake with many overdue sources.** Both are real, legitimate product ideas
(don't fire a snapshot into a draining battery; don't spin up disk/fans for
every overdue source simultaneously on wake) — but both are pre-existing
gaps in the *current*, already-shipped scheduler too, not something this
redesign introduces or is positioned to fix. Out of scope here; worth their
own design discussion if wanted, separate from this consolidation.

**Full centralized-queue rewrite proposed mid-session, then withdrawn.**
Not a scheduling-semantics question, but worth a note for anyone reading the
session history: a prior iteration of this conversation briefly proposed a
much larger rewrite in response to architecture frustration, was rejected,
and the conversation reverted to the smaller, targeted fix that was already
correctly identified. The `Task`/`Admit`/`taskScheduler` model in this doc is
a separate, later, deliberately-scoped design exercise — not that rewrite.

**One kopia-server process per repository, instead of one process managing
several.** Considered when repository management (add/edit/delete a managed
repo, §10) came up: sidestep nearly all of §10's scope by running a separate
server process per connected repository, with a thin layer in front managing
the processes. Rejected in favor of one process holding several repositories
in memory. Reasoning, not just the verdict:
- The repository-management screen (mocked up before this section was
  written) is one list, in one admin UI, with one login. Multiple processes
  would need either a reverse-proxy/aggregator in front of them or N separate
  logins, undoing that UI rather than supporting it.
- Scale was not the deciding factor either way — a process handles a handful
  of repositories, not hundreds, so neither approach is scale-constrained.
  The real trade is operational simplicity (one process, one port, one
  deploy) against process-level isolation (next bullet).
- **What's given up, explicitly, not by accident:** process-level isolation
  between repositories. Every connected repository's master/derived
  encryption key lives in the same process's memory simultaneously; a bug or
  crash touching one repo's code path isn't structurally prevented from
  touching another's state the way separate OS processes would guarantee.
  Accepted as a reasonable trade for a handful of repositories, not dismissed
  as a non-issue.
- The one invariant this doc treats as non-negotiable — exactly one timer
  driving task execution (§3) — survives the choice either way in principle
  (each process would have its own single timer under the per-process
  option), but staying in one process means it stays *literally* one timer,
  process-wide, full stop, rather than "one timer, N times" spread across
  processes. §10 confirms this holds for the in-process design actually
  chosen: repo count does not multiply the task-execution timer.

**`kopia repository sync-to` for an offsite copy** (updated 2026-11-12). One upload
and an exact mirror, but it copies a damaged or ransomware-encrypted NAS repo
offsite, and the copy cannot keep its own retention. Rejected: each repo a
source is assigned to runs its own, independent snapshots (§10).

**One repo per source (1:1)** — superseded (updated 2026-11-12). The original
repository-management model assigned each source to exactly one repo. A
source can now be assigned to many repos (e.g. the NAS plus a cloud bucket).
Nothing in the scheduler model changes for this: `Repo` is already in
`taskKey`/`cadenceKey`, so N repos for one path are simply N keys.

## 10. Multi-repository architecture

Repository management (add/edit/delete a managed repository; each source
can be assigned to many repos — updated 2026-11-12, was 1:1) was mocked up as a UI first. This section is the
backing architecture: **one process, holding several connected repositories
in memory**, not one process per repository (§9 records why the alternative
was rejected). Grounded in the real code, not assumption — `grep`'d before
writing this:

**Today, for real:** `Server.rep` is a single `repo.Repository` field
(`server.go:100`), read directly at **118 call sites across 22 files**.
`SetRepository` (`server.go:660`) is teardown-then-rebuild, not add: it stops
every source manager, unmounts everything, closes the old repo, nils
`maint`/`verify`, then rebuilds all of that fresh against the one new `rep`.
"Connecting to a new repo" today *is* disconnecting the old one. The REST API
matches — `/api/v1/repo/{connect,create,disconnect,status}`, no repo-ID
concept anywhere (`api_repo.go`). The GUI (`SetupRepository.jsx`) mirrors it:
one connect flow, no list.

**What changes, and what doesn't:**

- **`taskScheduler` stays exactly one instance, process-wide.** This is the
  load-bearing decision: multi-repo is *not* "one `taskScheduler` per repo."
  One mutex, one `queue`/`readyTasks`/`runningTasks` map, one registered
  `scheduler.Item` — identical to §3, unchanged by repo count. `Repo` is
  folded into `taskKey` and `cadenceKey` (§2/§3) so the one shared map can
  hold tasks from every connected repo without collision, instead of
  relying on source names being unique across repos (they're only
  guaranteed unique within one). `GetFutureTasks` gains a loop over
  connected repos for `TaskMaintenance` (one task per connected repo,
  same shape as today's single Maintenance task), on top of its existing
  loop over sources for Snapshot/Verify (updated 2026-11-12): that loop runs per
  repo over the repo's own `sourceManagers`, so a path assigned to two repos
  yields two independent Snapshot tasks with their own cadence and retries. **Net new timers from this: zero.**
- **`Server.rep` (singular) → `repos map[string]*connectedRepo`**, keyed by
  a repo ID (updated 2026-11-12) to match shipped Stage 1. Each `connectedRepo`
  holds its own `sourceManagers`, so a path assigned to N repos has N
  `sourceManager`s, each with its own pause state and status.
- **`snapVerifs` becomes per-repo** (a `connectedRepo` field; updated 2026-11-12:
  not yet moved in Stage 1, a prerequisite before a second repo), and
  this one's grounded in the code's own reasoning, not inferred: `// they run
  one at a time: they all read from the same storage, and two at once would
  only slow each other down` (`snapshot_verify_run.go:48`). That's a
  per-repo-storage constraint — two *different* repos' verifies don't
  compete for the same storage and have no reason to serialize against each
  other. Still just a semaphore channel (`chan struct{}`) per repo, not a
  goroutine or scheduler — no new timer, just N independent gates instead
  of one.
- **`maint` (`*srvMaintenance`) needs no per-repo replacement at all.** §1
  already deletes its dedicated goroutine/channel/cache entirely, folding
  Maintenance into "just another Task" admitted through the shared
  `taskScheduler`. Multi-repo just means one more Maintenance task per
  connected repo flowing through that same single path — covered by the
  `GetFutureTasks` loop above, not a new mechanism. (updated 2026-11-12) Order is
  decided: Stage 1 already moved `maint` into `connectedRepo` (shipped, on the
  pre-port code); this port, not yet implemented, comes later and deletes
  `srvMaintenance`/`maint` as described here.
- **`verifier.go`'s UI-staleness poller is the one real exception, and it
  needs a deliberate fix, not a naive port.** `startVerifier` runs its own
  goroutine with a genuine `time.NewTimer(30s)` (`verifier.go:575,621`) —
  already one process-wide instance today, and already called out in §1 as
  distinct from the task-execution scheduler ("still UI-staleness-only").
  Naively made per-repo (one `startVerifier` call per connected repo) this
  *would* become N real tickers — the one way this design could have quietly
  grown multiple timers. Fix: keep it as **one** process-wide goroutine/
  ticker that loops over every connected repo each 30-second tick, instead
  of spinning one per repo — same "one driver, loop over N things" shape as
  `GetFutureTasks` and everything else in this doc. Written down here
  specifically so it doesn't regress later. (updated 2026-11-12) Also a
  prerequisite before a second repo: the `verify` `atomic.Pointer`
  synchronization fix recorded in the multi-repo plan's Stage 1 notes.
- **`maxParallelSnapshots` stays global, not per-repo.** It bounds local
  disk/CPU read I/O — a genuinely shared machine resource regardless of
  which repo the data is headed to — not remote storage throughput, so
  there's no per-repo reason to split it. Explicit decision, not an
  oversight. **Decided (updated 2026-11-12):** each repo also gets its own
  upload gate (default 1) on `connectedRepo`, taken first, inside the global
  cap, so a multi-hour S3 upload holds only S3's slot plus one global slot and
  cannot starve the NAS repo when the global cap is 2 or more. Order is always
  repo gate, then global, released in reverse. Still open: where the global
  value comes from (the plan's `TODO(stage-2)`).
- **Cadence in three layers, override semantics** (updated 2026-11-12). App
  default (preferences) → repo global policy (seeded from the app default
  when the repo is added) → per-path policy in that repo. Most specific wins;
  no ceilings (a path may run more or less often than its repo's default).
  Applies to the snapshot schedule and to verify cadence/mode, including
  `VerifyNewData`, which moves from a global preference into policy. Uses
  Kopia's native policy inheritance; the scheduler reads one resolved policy
  per (repo, source), `resolvedPolicy(repo, source)`, with any field still
  unset falling back to the app default. (updated 2026-11-12) The app default is
  the editable Preferences > Backup defaults section (schedule, retention,
  verify mode/cadence). Every repo's global policy is seeded from it on add
  (Fulcrum at migration). Changing a default asks "Apply to all repos?": yes
  updates each repo's global policy only for fields still seeded (not set by
  the user at repo level); no affects only future repos.
- **`taskScheduler.connected` and lock order** (updated 2026-11-12).
  `ConnectRepo` rehydrates that repo's `lastComplete` and then sets
  `connected[id]` under `mu`; `DisconnectRepo` clears it and drops that
  repo's `queue`/`readyTasks` and cadence entries (running tasks see ctx
  cancel). `admitLocked` checks `connected` so a late retry for a
  disconnected repo is dropped. `serverMutex` may be held when taking `mu`,
  never the reverse — hence the mirrored map instead of reading `s.repos`
  under `mu`.
- **Exclusions stay per path, shared across repos** (updated 2026-11-12) —
  the Stage 3 `exclusion.Store`, written into every repo the source is
  assigned to. Details: `multi-target-design.md`.
- **Cloud repos are hot storage** (updated 2026-11-12) (S3 Standard/IA, B2,
  Wasabi). No Glacier/Deep Archive classes, so Maintenance and Verify run
  normally with no special casing.
- **Prerequisites before a second repo is connected** (updated 2026-11-12):
  the `verify` synchronization fix, `snapVerifs` per repo, and
  `taskstore`/`TaskHistory` repo tagging.

**Accepted trade, stated plainly:** every connected repo's master/derived
encryption key now lives in the same process's memory at once, instead of
one process holding exactly one. §9's "one process per repo" entry records
why this was accepted — operational simplicity (one deploy, one port, one
admin UI matching the repository-management screen) for a handful of repos,
not hundreds.

**Deferred — real, but separate design passes, not elaborated here:**
- REST API becoming repo-scoped (`/api/v1/repos/{id}/connect` etc.) instead
  of the current singular `/api/v1/repo/*`. (updated 2026-11-12) Done in Stage 2
  as additive `/api/v1/repos/{repoID}/...` aliases.
- Persisted per-repo connection config (storage + credentials + derived
  key) — today there is exactly one such config on disk; N repos need N,
  encrypted at rest the same way. (updated 2026-11-12) Stage 4.
- "Permanently delete this repository's data" (updated 2026-11-12): UX decided —
  disconnect never touches data; delete is a separate explicit action that
  requires typing the repo name, and with Object Lock the dialog says deletion
  is blocked until the lock expires. The implementation is still deferred:
  the gated option in the
  repository-management mockup has no backing implementation anywhere in
  the codebase today — it would mean enumerating and deleting every blob
  under that storage prefix, which is both slow and risky enough to want
  its own design pass rather than inheriting one from this section.
- GUI beyond the repository-management screen itself — snapshot browsing,
  policies, restore — is implicitly "the connected repo" throughout
  `AppContext`/React state today. Multi-repo threads a repo selector through
  those screens too, not just the new management one. (updated 2026-11-12)
  Stage 5 of the multi-repo plan lists the agreed GUI decisions. Code says
  repo/`repoID`; "Target" is only the UI label (it already means the Verify
  target snapshot in `key()`).
