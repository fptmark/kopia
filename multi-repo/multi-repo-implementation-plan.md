# Multi-repo support, Stage 1: `Server` holds N connected repos internally

**Status: Stage 1 complete and committed (6 incremental steps, each its own
build+test+commit — see `scheduler-design.md` §10 and the `server` submodule
history). `go build`/`go vet`/`go test -race` all green across
`internal/server`, `internal/servertesting`, and `cli`. Stages 2 and 3
(below) are also complete. This is a staged plan; Stages 1-3 are the only
parts designed in detail. Later stages are listed for context only and not
started.**

**Roadmap update (updated 2026-11-12):** Stage 6 changes from one repo per
source to one source assigned to many repos, each pair running independent
snapshots. Stage 4 gains migration/registry details and a list of
prerequisites that must land before a second repo is connected. Stage 5 lists
the agreed GUI decisions. Design detail is in `multi-target-design.md`;
scheduler details in `scheduler-design.md` §10.

**Ordering (updated 2026-11-12):** the `taskScheduler` port in `scheduler-
design.md` is not implemented yet. Stage 1's move of `maint` into
`connectedRepo` came first (shipped); the port comes later and deletes
`srvMaintenance`/`maint`. This is the definitive order, not an interim guess.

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
correct model, especially given Stage 6's end state of one source assigned
to many repos (updated 2026-11-12, was 1:1): the same rules must apply in every
repo the source goes to, and follow the source if reassigned. Splitting
these stores per repo id, as originally sketched, would have been wrong.
**Dropped from scope entirely, not merely deferred** — there is nothing to
fix here.

**Deferred to a later, separately-scoped stage** (not done now, size/risk
reasons recorded in full in the Stage 3 plan that produced this work):
- `TaskHistory`/`taskstore.Store`'s full repo-tagging — one shared SQLite
  database, ~10 tables, none with a repo-id column; `uitask.Manager` is
  similarly one Server-wide task registry with no repo concept. A schema
  migration plus rewriting most of `taskstore`'s API and every caller —
  bigger than Stages 1+2 combined. **(updated 2026-11-12) No longer optional: a
  prerequisite before a second repo is connected — the Tasks page Target
  column and per-repo health after a restart both need it (see Stage 4
  prerequisites in the roadmap).**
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

### Stage 1 completion notes (deviations from the original sketch, and why)

- **`maint` moved into `connectedRepo`, as originally sketched.** Every
  access already goes through `serverMutex` (checked directly: `Lock` in
  `refreshLocked`/`setRepositoryLocked`, `RLock` in `getSchedulerItems`), so
  there was no reason to keep it singular. Confirmed necessary, not just
  tidy: the step 6 capstone test (connecting two repos under two different
  ids) caught a real bug where a singular `s.maint` was silently overwritten
  on the second connect, leaking the first repo's maintenance manager and
  misattributing its stop to the wrong repo's disconnect. (updated 2026-11-12)
  Definitive order: this move ships now on the pre-port code; the later
  `taskScheduler` port deletes `srvMaintenance`/`maint` entirely.
- **`verify` and `snapVerifs` deliberately did NOT move into `connectedRepo`**,
  unlike the original sketch. `verify` is read lock-free by design
  (`currentVerifier()` is called from deep inside code that already holds
  `serverMutex` as a writer, so an `RLock` there would deadlock) — moving it
  into a plain map read would trade that deadlock for a real data race
  against `ConnectRepo`/`DisconnectRepo`'s writes, not merely a style
  concern. This is a known, documented, currently-unreachable limitation:
  enabling the verifier and connecting a second id would hit the same
  leak/misattribution bug `maint` had, still unfixed for `verify`. Safe only
  because nothing real ever connects a second id in Stage 1-3. `snapVerifs`
  has no connect/disconnect lifecycle of its own (nothing reassigns it), so
  it isn't corrupted the way `maint` was — it just isn't scoped per-repo yet,
  which its own "same storage" reasoning eventually calls for.
- A later stage must solve `verify`'s synchronization properly before a
  second repo can safely enable the verifier. (updated 2026-11-12) Listed as a
  Stage 4 prerequisite, together with moving `snapVerifs` into
  `connectedRepo`.

## Context

The backup server currently targets exactly one source-of-everything repository.
We're building toward a repository-management feature (add/edit/delete several
named repos, each source eventually assignable to many of them (updated 2026-11-12,
was 1:1 targeted to one) — already mocked up in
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
TaskHistory/notification/exclusions repo-tagging, and source↔repo
assignment, 1:N as of 2026-11-12) are explicitly out of scope here and not designed in this plan.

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

   **(updated 2026-11-12) Also in Stage 4:** migration keeps the existing repo
   as `LegacyRepoID` ("default") with display name "Fulcrum" and moves no
   data; adding a repo seeds that repo's global policy from Preferences >
   Backup defaults (see Stage 6 cadence layers; at migration the defaults
   start from Fulcrum's current global policy, so Fulcrum is seeded without
   changing behavior); the registry records which repo-global fields are
   still seeded vs. user-set;
   `ensureExclusionsImported` imports only for the first repo, and later repos
   receive rules from the shared store; registry IDs are validated here (Stage
   3 deferred item).

   **Prerequisites before a second repo is connected (updated 2026-11-12):**
   - `verify` synchronization fix (Stage 1 completion notes).
   - `snapVerifs` moved into `connectedRepo` (one-at-a-time per repo,
     `scheduler-design.md` §10).
   - `TaskHistory`/`taskstore` repo tagging (Stage 3 deferred item) — needed
     by the Tasks page Target column and per-repo health.
5. **Stage 5** — GUI: wire the already-built repository-management mockup to
   real endpoints; generalize `NextApp.jsx`'s single `{connected, description}`
   state to a list.

   **Agreed GUI decisions (updated 2026-11-12)** ("Target" is the UI label
   only; code says repo/`repoID`):
   - Top bar: a target switcher (All / Fulcrum / S3) replaces the fixed repo
     label; its dot shows the worst state across repos. Single-repo pages
     (policies, restore, snapshot browsing) use the selected repo through the
     Stage 2 `/api/v1/repos/{repoID}/...` routes; "All" is disabled there.
   - Sources page: one row per path. Health column with one dot per repo
     (green ok, amber warning, red error, grey paused or not assigned),
     replacing the stacked failed/overdue/paused badges. Tooltip per repo:
     last run, verified state, that repo's schedule, next run, failure reason.
     Clicking a dot opens that repo's history for the path. A legend shows one
     dot per repo.
   - Last snapshot column: newest first, then the oldest repo after a slash
     ("32 min ago / 3 d ago").
   - Next column: "<target> in x" for the soonest repo; the name is dropped
     when one repo is selected or the path has one repo; "All in x" on a tie.
   - Snapshot now: split button. Main part runs on every assigned repo
     (`RequestManualAll`); the menu runs on one repo (`RequestManual(repo,
     ...)`).
   - Targets page (was Repository): one row per repo with health, last
     maintenance and space. Rename "Size on disk" to "Needed by snapshots";
     add "Total on disk" from storage-usage with when it was measured; Pending
     deletion tooltip; labeled Refresh / Copy CLI buttons; Disconnect demoted
     to a secondary button.
   - Tasks page: Target column, filterable (needs `taskstore` repo tagging);
     show the source path instead of the user name; "Show maintenance runs"
     toggle coordinated with the Kind filter.
   - Host picker stays hidden until a second machine exists.
   - Preferences > Backup defaults (new section, updated 2026-11-12):
     snapshot schedule, retention, verify mode/cadence. Changing a default
     asks "Apply to all repos?": Yes updates each repo's global policy for
     fields still seeded (not user-set at repo level); No applies only to
     repos added later.
   - Unassigning a source from a repo (updated 2026-11-12) asks Keep snapshots
     (default) / Delete snapshots. Kept snapshots still expire by that repo's
     retention.
   - Repo removal (updated 2026-11-12): Disconnect never touches data. Delete
     repo is a separate, explicit action that requires typing the repo name;
     for an Object Lock repo the dialog states that deletion is blocked until
     the lock expires.
6. **Stage 6 (separate, later topic)** — source↔repo assignment UI/backend.

   **(updated 2026-11-12) 1:N, was 1:1:** a source can be assigned to many
   repos. Each (source, repo) pair runs independent snapshots with its own
   schedule, retention, verify and health; no `repository sync-to`. Exclusions
   stay per path and shared across repos (Stage 3 store). Cadence in three
   layers with override semantics (most specific wins, no ceilings): app
   default (preferences) -> repo global policy (seeded when the repo is added)
   -> per-path policy in that repo, for snapshot schedule and verify
   cadence/mode; `VerifyNewData` moves from a global preference into that
   policy; the scheduler reads one resolved policy per (repo, source) via
   Kopia's native inheritance. Scheduler deltas: repo in
   `Conflict`/`RequestManual`, new `RequestManualAll`, the `cadenceKey` fix
   (if not already done in the port). First cloud repo is hot storage only (S3
   Standard/IA, B2, Wasabi; no Glacier), so maintenance and verify run
   normally. See `multi-target-design.md`.

   **(updated 2026-11-12) Removal semantics:** unassigning keeps the source's
   snapshots by default (Delete is opt-in); kept snapshots keep their per-path
   retention policy and are expired by that repo's maintenance task, since no
   new snapshot will trigger expiry. Disconnect never touches data; delete-
   repo is separate (Stage 5 dialog), and its blob-deletion implementation
   still needs its own design pass (`scheduler-design.md` §10 deferred).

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

**(updated 2026-11-12) Decided:** keep the one global cap and add a per-repo
upload gate (default 1) inside it, taken first (repo gate, then global), so a
multi-hour S3 upload cannot starve the NAS repo's snapshots. Where the global
value comes from (the `TODO(stage-2)` above) is still open.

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
