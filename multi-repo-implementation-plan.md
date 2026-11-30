# Multi-repo support, Stage 1: `Server` holds N connected repos internally

**Status: Stage 1 complete and committed (6 incremental steps, each its own
build+test+commit — see `scheduler-design.md` §10 and the `server` submodule
history). `go build`/`go vet`/`go test -race` all green across
`internal/server`, `internal/servertesting`, and `cli`. Stages 2, 3, 3b and
3c (below) are all complete, including Stage 3b's own precondition for 3c
(the `verifier`-singleton fix). This is a staged plan; Stages 1-3c are the
only parts designed in detail. Later stages (Stage 4 onward) are listed for
context only and not started.**

## Stage 2: thread a repo ID through HTTP requests — complete

Full design, deviations, and deferred items are in the Stage 2 plan
(`/Users/markmalamut/.claude/plans/reactive-painting-moon.md` at the time it
was written; summarized here since that file isn't part of this repo).

**What shipped:** `requestContext.repoID` + `captureRequestContext` resolve
`mux.Vars(r)["repoID"]`, falling back to `LegacyRepoID` when absent. A new
`registerAPI` helper registers every route in `SetupHTMLUIAPIHandlers`/
`SetupControlAPIHandlers` twice: once at its existing path (unchanged
behavior) and once nested under `/api/v1/repos/{repoID}/...` (new). The six
source/mount accessor methods, `InitRepositoryAsync`, and `disconnect` all
take an explicit `id string` now instead of resolving `LegacyRepoID`
internally. New capstone test (`multi_repo_routing_test.go`) proves this
through real HTTP requests against the real `mux.Router`, not just internal
struct pokes.

**Deviations/corrections found during implementation** (beyond the
additive-aliasing decision made before starting, which held as planned):
- The `id` threading went one layer deeper than the six accessor methods
  alone: `exclusions.go`'s `exclusionSources`/`ensureExclusionsImported`/
  `exclusionDriftReport`/`exclusionCheck` and `api_exclusions.go`'s
  `sourcesAffectedBy` all transitively call `snapshotAllSourceManagers`, so
  each needed the same `id string` parameter threaded through. Caught by the
  compiler (`go vet`), not missed silently.
- `verifier.go`'s two call sites of now-id-taking methods
  (`snapshotAllSourceManagers`, `exclusionCheck`) pass `LegacyRepoID`
  explicitly — correct and unchanged behavior, since `verify` stays
  Server-scoped/single-repo per Stage 1's own documented limitation.
- One test file did need an edit after all (the plan's "no existing tests
  need editing" claim was accurate for the six accessor methods and
  `InitRepositoryAsync`/`disconnect`, but not for this exclusions chain
  found during implementation): `exclusions_check_test.go`'s direct calls to
  `exclusionCheck`/`ensureExclusionsImported` needed `LegacyRepoID` added.
- `disconnect(ctx, id)` turned out to have exactly one caller
  (`handleRepoDisconnect`), not two as planned — `requestShutdown` (the
  server's full-process shutdown path) is a separate, unrelated mechanism
  that never called `disconnect` at all.

## Stage 3: fix collision-prone repo-keyed globals — complete (contained subset)

The roadmap's "TaskHistory/notification/exclusions repo-tagging" bullet
turned out to bundle work of very different sizes once investigated (three
parallel Explore passes). Scoped down, with the user's explicit sign-off,
to a contained subset: the two genuinely small, mechanical bugs.

**What shipped:**
- Storage-usage's five package-level globals (`api_repo.go`) became one
  `map[string]*storageUsageState`, keyed by repo id. Fixed a real bug:
  before this, repo A starting a `?refresh=true` calculation made repo B's
  own refresh request silently skip and read back A's in-flight/cached
  data, mislabeled as B's.
- `Server.initRepositoryTaskID` became `map[string]string`. Fixed a real
  race: two concurrent `InitRepositoryAsync` calls for two different ids
  last-writer-wins into a single field, and whichever finished first
  cleared it out from under the other's still-running connect.
- Two new unit tests (`TestStorageUsageStateIsPerRepo`,
  `TestInitRepositoryTaskIDIsPerRepo`) prove each fix directly.

**Correction made during scoping, before any code was written:**
`exclusion.Store`/`ignoreerr.Store` were initially flagged as a third
collision risk (single, server-wide instance, keyed only by a bare
`Source` path string). **The user corrected this**: exclusion/ignore rules
are a policy about *what to back up from a source*, not *which repo that
source's data lands in* — staying keyed by source (not repo) is the
correct model, especially given Stage 6's end state of 1:1 source↔repo
assignment (a rule should follow its source if reassigned). Splitting
these stores per repo id, as originally sketched, would have been wrong.
**Dropped from scope entirely, not merely deferred** — there is nothing to
fix here.

**Deferred to a later, separately-scoped stage** (not done now, size/risk
reasons recorded in full in the Stage 3 plan that produced this work):
- `TaskHistory`/`taskstore.Store`'s full repo-tagging — one shared SQLite
  database, ~10 tables, none with a repo-id column; `uitask.Manager` is
  similarly one Server-wide task registry with no repo concept. A schema
  migration plus rewriting most of `taskstore`'s API and every caller —
  bigger than Stages 1+2 combined.
- `notifyHub` (macOS Notification/iMessage/Mail) repo-tagging — same shape
  as TaskHistory, lower priority since the user's actual notification path
  (`notifyprofile`: email/pushover/webhook) is already repo-safe (profiles
  are stored as manifests inside each repo).
- `serverMutex` contention (already noted as deferred after Stage 2) —
  unchanged, still performance-only, nothing yet drives real concurrent
  cross-repo traffic.
- ID-derived filenames (now also used by storage-usage's per-repo
  `storage-usage.json`, pre-existing) still aren't validated/sanitized —
  Stage 4's persisted registry is the natural place for that.

## Stage 3b: repo-tag `TaskHistory` and `uitask.Manager` — complete

The one piece of Stage 3's "TaskHistory/notification/exclusions repo-tagging"
bullet that was deferred as too large to do alongside the small, contained
fixes: `taskstore.Store` (the SQLite database behind `TaskHistory`) had zero
repo-id column, and `uitask.Manager` had no repo concept in its own API.
Full design in `/Users/markmalamut/.claude/plans/reactive-painting-moon.md`
(a plan-mode file, not part of this repo).

**Done and committed** (`server` repo, `custom` branch):
1. `schemaV10` — `repo_id` column on `tasks`, `snapshot_verifications`,
   `storage_usage` (the three tables with no other way to tell which
   connected repo a row belongs to); existing rows backfill to `"default"`
   (`LegacyRepoID`'s literal value). `storage_usage`'s primary key changes
   from `computed_at` alone to `(repo_id, computed_at)`.
2. `uitask.Info.RepoID` / `uitask.TaskQuery.RepoID`.
3. `id` threaded into `sourceManager`, `runSnapshotTask`,
   `srvMaintenance`/`runMaintenanceTask`, and the verifier's existing
   `LegacyRepoID` call sites.
4. `taskstore.Store`'s methods pick up `repo_id`: `Verification`/
   `StorageUsage` carry a `RepoID`; `TaskStarted`/`TaskFinished` record it;
   `FailingVerifications`, `NewDataVerificationCounts`,
   `FailingNewDataVerifications`, `LastVerificationOfSource`,
   `StorageUsageHistory`, `LatestSnapshotErrors`, and `ListTasks`'s
   `TaskQuery.RepoID` filter all scope by it now. One new isolation test per
   changed query (two repo ids, a colliding source string, asserting no
   cross-repo leak) — `LatestSnapshotErrors` and the `ListTasks` repo filter
   had no test coverage at all before this. Every real call site threads a
   real id where step 3 already put one in scope; the still-singleton
   verifier and the HTTP-handler layer (step 5's job) pass `LegacyRepoID`
   explicitly, unchanged behavior.
5. HTTP handlers wired: `handleTaskList` (`api_tasks.go`) sets
   `TaskQuery.RepoID = rc.repoID`; `handleStorageUsageHistory`
   (`api_tasks.go`) and `handleVerifyStatus`'s `failingSnapshots`
   (`api_verify.go`) pass `rc.repoID` through instead of `LegacyRepoID`.
   `api_snapshot_verify.go` needed no change — it already used `rc.repoID`
   from Stage 2. Found and fixed a real gap this surfaced:
   `uitask.TaskQuery.matches` (the in-memory "currently running" path,
   checked before the DB is ever consulted) never read `RepoID` even though
   the field has existed since step 2, so a running task from a different
   repo could still leak into a repo-scoped list; fixed with a new isolation
   test (`TestRunningTaskIsPerRepo`), spot-verified by reverting the fix and
   watching it fail. Also fixed two test-harness gaps (`rcFor` and two
   inline `requestContext{}` builders in `task_history_test.go`) that left
   `repoID` at its zero value instead of resolving it the way
   `captureRequestContext` does for every real request.
6. Capstone test `TestRepoScopedTaskHistoryEndToEnd`
   (`multi_repo_task_history_test.go`) proves this end-to-end through the
   real, exported handler functions — two repo ids sharing the identical
   source string, run through `handleTaskList`, `handleStorageUsageHistory`
   and `handleVerifyStatus` — not just the taskstore layer's own unit tests.
   Spot-verified against a reverted `handleTaskList` to confirm it's a real
   check.

`go build`/`go vet -tags testing`/`go test -tags testing` all green across
`internal/server`, `internal/taskstore`, `internal/uitask`,
`internal/servertesting`, `cli`.

Originally deferred to a later, separately-scoped Stage 3c, same reasoning
as Stage 3's own deferral: `notifyHub` (macOS Notification/iMessage/Mail)
repo-tagging. It needed the `verifier`-singleton precondition fixed first
(see the Stage 1 completion notes below) — **that precondition is fixed**
(`server` commit `5c4ef677`): `Server.verify` was one shared
`atomic.Pointer[verifier]`, so connecting a second repo id silently
clobbered the first repo's verifier (leaked goroutine, disconnects
misattributed to whichever verifier was in the slot). Replaced with
`verifierRegistry`, a small id-keyed map with its own dedicated mutex
(never `serverMutex`, preserving the lock-free-relative-to-serverMutex
property `currentVerifier()` needed). `verifier` also gained its own `id`
field, replacing 7 `LegacyRepoID` hardcodes inside `verifier.go` that would
otherwise have one repo's verifier silently read/write another repo's
scheduling policy and verification data. Proven with a new capstone test,
`TestConnectRepoKeepsTwoVerifiersSeparate` (`verifier_multi_repo_test.go`),
spot-verified by reverting the registry to a single shared slot and
watching it fail.

## Stage 3c: tag notifyHub's audit log with repo id — complete

**The key design question, put to the user and decided (2026-11-19)**:
notifyHub's destinations config (`notification-destinations.json`) stays
one server-wide file regardless — same as exclusion/ignore rules in Stage
3, not a per-repo concern. The real choice was whether the *digest and
repeat-suppression* should become per-repo once a second repo connects.
**The user chose to keep these combined**: one shared daily/weekly digest
and one shared repeat-suppression window across every connected repo,
exactly like today. Only the per-event audit log gains a repo id, purely
informational (so the History page can show which repo an event came
from) — **this is a deliberate decision, not an oversight**: don't "finish"
this later by splitting the digest/repeat state per repo without asking
again first.

**What shipped** (`server` commit `7113665f`):
- `notification_log` gains a `repo_id` column (`schemaV11`); `notification_state`/
  `notification_repeat` are untouched.
- `notifyhub.Event`/`Entry` and `taskstore.NotificationEntry` carry
  `RepoID`, threaded from the 4 emission call sites
  (`emitSnapshotOutcome`, `watchRepositoryOpen`, `runMaintenanceTask`,
  `verifier.finish` — the latter two needed zero signature change, thanks
  to the verifier fix already giving them a real id in scope) through
  `Hub.dispatch`/`deliver` to the stored row. It never reaches a rendered
  message's title or body.
- New capstone test, `TestFailuresFromDifferentReposShareTheRepeatSuppressionWindow`
  (`internal/notifyhub/notifyhub_test.go`), proves both halves of the
  decision in one test: two repos' entries carry their own distinct repo
  ids, while an identical failure from a second repo is still suppressed by
  the first repo's still-open repeat window. Spot-verified by reverting the
  `RepoID` threading and watching the id assertion fail.
- Corrected two assumptions the original plan doc carried, found during
  investigation: `buildSummary`'s trailing `_ string` param is `freq` (from
  `Hub.Digest`'s own signature), not a reserved repo-id slot — it stays
  unparameterized by repo id, consistent with the digest staying combined.
  And pushover/webhook are a wholly separate, already-repo-safe system
  (`notifyprofile`, stored as repo manifests) — not part of `notifyhub` at
  all, which only covers mac/imessage/email via AppleScript.

`go build`/`go vet -tags testing`/`go test -tags testing` all green across
`internal/server`, `internal/taskstore`, `internal/notifyhub`,
`internal/uitask`, `cli`.

### Stage 1 completion notes (deviations from the original sketch, and why)

- **`maint` moved into `connectedRepo`, as originally sketched.** Every
  access already goes through `serverMutex` (checked directly: `Lock` in
  `refreshLocked`/`setRepositoryLocked`, `RLock` in `getSchedulerItems`), so
  there was no reason to keep it singular. Confirmed necessary, not just
  tidy: the step 6 capstone test (connecting two repos under two different
  ids) caught a real bug where a singular `s.maint` was silently overwritten
  on the second connect, leaking the first repo's maintenance manager and
  misattributing its stop to the wrong repo's disconnect.
- **`verify` did NOT move into `connectedRepo`, even once fixed.** It hit
  the same leak/misattribution bug `maint` had (confirmed, not just
  theorized), but `connectedRepo`/`s.repos` is a plain map needing
  `serverMutex` to read, while `currentVerifier()` is called from deep
  inside code that already holds `serverMutex` as a writer (so an `RLock`
  there would deadlock). Fixed instead with `verifierRegistry`, a small
  id-keyed map with its own dedicated mutex — same lock-free-from-serverMutex
  property, correctly scoped per id. See the Stage 3b section above for the
  fix itself and its commit.
- **`snapVerifs` moved into `connectedRepo` (2026-11-30).** Unlike `verify`,
  nothing that calls into `snapVerifs` already holds `serverMutex` as a
  writer, so there was no deadlock risk to work around -- it's a plain field
  on `connectedRepo`, resolved per call via a new `Server.snapVerifsFor(id)`
  helper (server.go), the same shape `currentVerifier` uses for `verify`. It
  never had a connect/disconnect lifecycle of its own to corrupt the way
  `maint`/`verify` did; the fix is purely the per-repo scoping its own "one
  at a time, same storage" reasoning always called for (two different repos'
  verifies don't compete for the same storage and have no reason to
  serialize against each other). Covered by its own capstone test,
  `TestConnectRepoKeepsTwoSnapVerifsSeparate`
  (snapverify_multi_repo_test.go), mirroring the `maint`/`verify` ones. This
  was the last of the two Stage 4 prerequisites scheduler-design.md §10
  lists alongside the verifier fix above -- both are now done.

## Context

The backup server currently targets exactly one source-of-everything repository.
We're building toward a repository-management feature (add/edit/delete several
named repos, each source eventually 1:1 targeted to one — already mocked up in
the GUI) backed by a single server process holding several connected
repositories at once, rather than one process per repository (decided: keeps
one deploy/one admin UI; the isolation cost is accepted deliberately).

This is a large change (confirmed via codebase investigation: `Server.rep` and
its co-located singular state are read at 118+ call sites across 22 files,
with the HTTP routing layer alone accounting for 95 of them). It is being
staged rather than done in one pass. **This plan is Stage 1 only**: make
`Server` able to correctly hold, schedule, and execute tasks for several
connected repositories in memory, with collision-safe keys — pure internal
plumbing, fully unit-testable, with **no user-facing change yet**. The
existing single-repo REST API, CLI, and GUI keep working exactly as today,
now routed internally through one well-known repo ID. Later stages (HTTP
routing/repo-ID-in-request-path, REST API reshape to `/api/v1/repos/{id}/*`,
persisted repo registry + per-repo config files, CLI startup loop, GUI
rewiring, a known storage-usage caching bug at `api_repo.go:416-421`,
TaskHistory/notification/exclusions repo-tagging, and source↔repo 1:1
assignment) are explicitly out of scope here and not designed in this plan.

Grounded in three rounds of codebase investigation plus a Plan-agent
validation pass against the actual files — not assumption.

## Full staged roadmap (context only — only Stage 1 is designed here)

1. **Stage 1 (this plan)** — `Server` holds N repos internally, collision-safe
   keys, one shared scheduler. No user-facing change.
2. **Stage 2** — HTTP routing: thread a repo ID through requests
   (`requestContext`, mux/route changes), reshape REST API to
   `/api/v1/repos/{id}/*`.
3. **Stage 3** — Fix collision-prone shared state once it's actually
   reachable from more than one repo: the `api_repo.go:416-421` package-level
   storage-usage globals, `TaskHistory`/notification/exclusions repo-tagging.
4. **Stage 4** — Persisted repo registry (JSON, next to the existing
   `task-history.db` — same "local, server-side, non-repo-resident" pattern
   already used there) + per-repo `repository.config` file paths + CLI
   startup loop connecting each registered repo independently (using the
   already-existing `RetryInitRepository` helper for partial-failure
   tolerance — no new retry mechanism needed).
5. **Stage 5** — GUI: wire the already-built repository-management mockup to
   real endpoints; generalize `NextApp.jsx`'s single `{connected, description}`
   state to a list.
6. **Stage 6 (separate, later topic)** — source↔repo 1:1 assignment UI/backend.

## Stage 1 approach

### New types (`server.go`)

```go
type connectedRepo struct {
    id         string
    rep        repo.Repository
    maint      *srvMaintenance
    verify     atomic.Pointer[verifier]   // stays atomic — load-bearing lock-free read, see server.go:104-107
    snapVerifs snapVerifyRegistry
    configFile string

    sourceManagers map[snapshot.SourceInfo]*sourceManager   // scoped to THIS repo — no composite key needed
    mounts         map[object.ID]mount.Controller            // scoped to THIS repo — same reasoning
}
```

Nesting `sourceManagers`/`mounts` *inside* `connectedRepo` (rather than a
server-wide map keyed by a new composite `{repo, SourceInfo}`/`{repo, object.ID}`
type) is simpler, avoids inventing a new key type, and makes per-repo teardown
trivial (drop the whole bucket). This is what fixes the real collision risk
found during investigation: today `Server.sourceManagers map[SourceInfo]...`
and `Server.mounts map[object.ID]...` have no repo discriminator at all, so
two different repos producing the same `SourceInfo` or `object.ID` would
silently conflate state.

`connectErr`/an in-flight-connect task ID are deliberately **not** added to
`connectedRepo` in Stage 1 — `initRepositoryTaskID` stays exactly as it is
today (a single `Server`-level field). Per-repo async-connect tracking is a
later-stage concern once something actually drives concurrent connects; adding
it now would be speculative design with no caller to exercise it.

`Server.repos map[string]*connectedRepo` replaces the `rep`/`maint`/`verify`/
`snapVerifs`/`sourceManagers`/`mounts` fields. Guarded by the existing
`serverMutex` — adequate for Stage 1 (nothing here adds concurrent cross-repo
HTTP traffic yet; per-repo locking is premature until the HTTP layer actually
threads repo IDs through requests in Stage 2).

Add `const legacyRepoID = "default"` and a `s.legacyRepo() *connectedRepo`
helper. Every call site that is **not** being touched in Stage 1 (the entire
HTTP/gRPC routing layer, `isLocal`) resolves through this one well-known ID
internally — this is what lets the existing single-repo API/CLI/GUI keep
working unchanged while the internals become multi-repo-capable. This is a
documented, deliberate invariant for Stage 1 (at most one repo is ever
actually connected through the legacy path), not a permanent design — a
`// TODO(stage-2)` comment should mark it for removal once the HTTP layer
gains real repo routing.

### Scheduler lifecycle moves to `Server`, not per-repo

Today the scheduler is created/destroyed *inside* `SetRepository`
(`server.go:672-674` stop, `717-721` start), 1:1 with the one repo's
lifetime — including an async `go s.sched.Stop()` specifically to dodge a
self-deadlock (`getSchedulerItems` needs the same lock `SetRepository` holds).
Since multiple repos must share **one** scheduler (no new timers — already
decided elsewhere in this project), the scheduler now starts once in `New()`
and stops only on process shutdown via a new `Server.Close(ctx)` — never on
a single repo's disconnect. This also deletes the async-stop deadlock-dodge
entirely, since the scheduler no longer stops/restarts on every connect.

`getSchedulerItems` (`server.go:1328-1371`) is restructured to loop over
`s.repos`, flattening every connected repo's maintenance item plus every
connected repo's sources' items into one combined list for the one
`scheduler.Scheduler`. `scheduler.Item{Description, NextTime, Trigger}` has
no repo concept and needs no changes — confirmed via direct read of
`scheduler/scheduler.go`.

### Replace `SetRepository` with `ConnectRepo`/`DisconnectRepo`

```go
func (s *Server) ConnectRepo(ctx context.Context, id string, rep repo.Repository) error
func (s *Server) DisconnectRepo(ctx context.Context, id string) error
func (s *Server) Close(ctx context.Context) error   // new: stops the scheduler, tears down every repos entry
```

Each operates on exactly `s.repos[id]`, tearing down only that entry's prior
state on replace — not a global swap. No backward-compat shim is kept for
`SetRepository`; its small number of real callers are updated directly:

- `api_repo.go` — `handleRepoCreate` (line 131) and `disconnect()` (line 380)
  call `ConnectRepo(ctx, legacyRepoID, ...)` / `DisconnectRepo(ctx, legacyRepoID)`.
- `cli/command_server_start.go:262` — `defer srv.SetRepository(ctx, nil)`
  becomes `defer srv.DisconnectRepo(ctx, legacyRepoID)` **plus** a new
  `defer srv.Close(ctx)` for scheduler shutdown (previously an implicit side
  effect of the old teardown branch — now has to be explicit since
  `DisconnectRepo` deliberately does not stop the shared scheduler).
- `internal/servertesting/servertesting.go:61,64` — the single choke point
  used by nearly every external `server_test`-package test; same rename, plus
  `t.Cleanup` must also call `Close`.

### Fix a real bug while in here, not after

`Server.runSnapshotTask` (`server.go:1093-1139`, called from `sourceManager`
as `s.server.runSnapshotTask(ctx, s.src, s.snapshotInternal)`) takes **no
`rep` parameter**, even though `sourceManager` already holds its own correct
`rep` field. It calls `verifyNewData` (`snapshot_verify_run.go:309-343`),
which independently re-reads `s.rep` under `serverMutex.RLock()` instead of
using the source manager's own repo. Harmless today (only one repo exists);
once `Server.rep` is gone, this has nothing correct to fall back to. Fix:
thread `rep` explicitly through `sourceManagerServerInterface.runSnapshotTask`
→ `Server.runSnapshotTask` → `verifyNewData`, mirroring how
`runQueuedVerifyOnce` already does it correctly.

### Restructure the per-repo procedures (the actual bulk of this diff)

`refreshLocked` (502-537), `syncSourcesLocked` (740-807),
`stopAllSourceManagersLocked` (726-737), and `isLocal` (1286-1288) are
currently written as single-repo, top-to-bottom procedures against
`s.rep`/`s.sourceManagers`. These become per-`connectedRepo` operations,
called from an outer loop over `s.repos` that lives in `Refresh()`/
`refreshLocked` and in `ConnectRepo`. This is the real bulk of the Stage 1
change — bigger than the struct/field renames themselves.

`grpc_session.go:88`'s direct `s.rep.(repo.DirectRepository)` read becomes
`s.legacyRepo().rep.(repo.DirectRepository)`.

`serverInterface` method signatures used by HTTP handlers
(`getOrCreateSourceManager`, `deleteSourceManager`, `snapshotAllSourceManagers`,
`getMountController`, `listMounts`, `deleteMount` — `request_context.go:19-40`,
called from ~15 sites across `api_sources.go`/`api_snapshots.go`/
`api_tasks_upcoming.go`/`api_mount.go`) **do not change** — they resolve
`legacyRepoID` internally. This is what keeps the entire existing HTTP API
compiling and working unchanged in Stage 1.

### `maxParallelSnapshots` — keep deriving from the (single, legacy) repo's policy for now

Already decided elsewhere: stays one global value, not per-repo. It's
currently set in `syncSourcesLocked` from the connected repo's own policy
(`userhostPol.UploadPolicy.MaxParallelSnapshots`). Since Stage 1 only ever
has one repo live through the API anyway, deriving it from `legacyRepoID`'s
policy (today's exact behavior, just scoped to one bucket) costs nothing now
and avoids inventing a new server-config knob for a value nobody can
correctly set per-N-repos yet. Leave a `// TODO(stage-2)`: once the admin UI
can connect a real second repo, this needs a real decision (explicit
server-level config vs. min/max across repos) — don't decide it here.

## Critical files

- `server/internal/server/server.go` — `connectedRepo`, `Server.repos`,
  `legacyRepoID`/`legacyRepo()`, `ConnectRepo`/`DisconnectRepo`/`Close`,
  restructured `refreshLocked`/`syncSourcesLocked`/`stopAllSourceManagersLocked`/
  `isLocal`/`getSchedulerItems`/`getOrCreateSourceManager`/`deleteSourceManager`/
  `snapshotAllSourceManagers`. Scheduler start moves into `New()`.
- `server/internal/server/snapshot_verify_run.go` — `verifyNewData` takes
  `rep` as a parameter instead of reading `s.rep`.
- `server/internal/server/source_manager.go` — pass the source manager's own
  `rep` through `runSnapshotTask`.
- `server/internal/server/request_context.go` — no signature changes;
  `captureRequestContext` resolves `legacyRepoID` internally.
- `server/internal/server/grpc_session.go` — `s.rep` → `s.legacyRepo().rep`.
- `server/internal/server/api_repo.go` — update the 2 `SetRepository`/
  `disconnect` call sites.
- `server/cli/command_server_start.go` — rename + add `Close`.
- `server/internal/servertesting/servertesting.go` — rename + `Close` in
  `t.Cleanup`.
- Tests touching fields directly, to fix: `snapshot_pipeline_test.go:36,123`
  (`s.rep = env.Repository`), `snapshot_verify_test.go:223,257-259,261,276,279`
  (`s.snapVerifs.*`, `s.rep = env.Repository`) — these need to install a
  `connectedRepo{rep: env.Repository}` into `s.repos[legacyRepoID]` instead.
  `task_history_test.go:33` is unaffected (never touches `rep`).

## Verification

1. `go build ./...` (or at least `./server/...`) compiles clean.
2. `go test ./server/internal/server/...` — the full existing package test
   suite must keep passing after the field/test updates above.
3. `go test ./server/internal/servertesting/...` if it has its own tests.
4. **New test**: connect two repos under two different IDs via `ConnectRepo`
   with deliberately colliding `snapshot.SourceInfo` values (and separately,
   colliding `object.ID` mount requests) across them; assert no
   cross-contamination between the two repos' `sourceManagers`/`mounts`
   buckets. This is the actual point of Stage 1 and isn't exercised by any
   existing test today.
5. Manual smoke check: `kopia server start` against a real single repo
   (today's exact workflow) still connects, lists sources, and runs a
   snapshot/verify/maintenance cycle identically — since Stage 1 adds no new
   user-facing surface, this is a regression check, not new functionality to
   demo.
6. Grep `server/internal/server/*_test.go` for any other direct `.rep =`/
   `.sourceManagers`/`.mounts`/`.maint`/`.verify`/`.snapVerifs` field pokes
   beyond the two files already identified, in case something was missed.

## Scope summary (why this is a staged plan, not a quick feature)

Even Stage 1 alone touches 8+ files and is, by a fair margin, the biggest
single-file diff (`server.go`) of anything done in this project so far — and
it deliberately defers the two largest remaining pieces (HTTP routing/API
reshape, and a persisted repo registry + CLI startup loop) to later stages
specifically to keep this slice reviewable. The full roadmap above is six
stages; Stage 1 is scoped to be safely abandonable or paused after landing,
since it changes no user-facing behavior and is fully covered by the existing
+ one new test.
