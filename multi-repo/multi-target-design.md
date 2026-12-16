# Multi-Target Backups (one source -> N repos) - Design Doc

Status: Draft r4 for review - 12 Nov 2026 (aligned with the 2026-11-12 versions of the three docs below;
see "Changes from r3" at the end)
Owner: Mark Malamut

Builds on, does not replace:
- `multi-repo-implementation-plan.md` (Nov 9, aligned 2026-11-12) - Stages 1-3 complete: `Server.repos map[string]*connectedRepo`,
  `ConnectRepo`/`DisconnectRepo`/`Close`, `LegacyRepoID`, `/api/v1/repos/{repoID}/...` aliases, per-repo
  storage-usage and `initRepositoryTaskID`. Stages 4-6 planned; Stage 5 holds the agreed GUI decisions.
- `scheduler-design.md` (Nov 8, aligned 2026-11-12) - `taskScheduler`, `Task`, `key()`/`taskKey`, `cadenceKey`, `Admit`/
  `admitLocked`, `Conflict`, `RequestManual`, `ExecuteTask`/`Execute`, `classify`/`TakeRetry`, one timer.
  Its S10 already folds `Repo` into `taskKey`/`cadenceKey`.
- `psuedo.txt` (Nov 8, aligned 2026-11-12) - same model in pseudocode.
- "Kopia UI: Multi-Target and UX Decisions" (12 Nov 2026) - locked decisions.

All four docs were aligned on 2026-11-12; edits in Mark's three docs are marked "(updated 2026-11-12)".

Section numbers below mirror `scheduler-design.md` (S1-S10). S11 is open questions.

**Naming.** In `psuedo.txt`/`scheduler-design.md`, "Target" already means the Verify target snapshot
(`taskKey.target` = `Param["snapshotID"]`). To avoid a collision, code and this doc say **repo** /
`repoID` for a backup destination. "Target" is used only as the **UI label** ("Targets" page, target
switcher), per the UI decisions.

## 1. Scope - what this adds on top of the multi-repo plan

The multi-repo plan makes one `Server` hold N connected repos. Its Stage 6 and `scheduler-design.md` S10
originally said each source targets exactly one repo (1:1). **Locked 2026-11-12: a source can be assigned
to many repos (1:N)**, each pair running independent snapshots; both docs now say so. Everything else in the
plan stands.

What this doc adds:
1. 1:N source<->repo assignment (Stage 6, revised from 1:1).
2. Shared per-path exclusions written into every assigned repo, with drift reporting per repo.
3. Per-(repo, source) schedule, retention, verify and health; worst-state rollups; Next column.
4. The exact `taskScheduler` deltas for 1:N (S2-S5), against the real names.
5. Three-layer cadence with override semantics and editable Backup defaults (S6.4); upload gates (S6.9);
   removal semantics (S6.11).
6. Stage 4 registry contents and migration; the first cloud repo; API needs for Stage 5 (the GUI decisions
   themselves live in the plan's Stage 5).

| Stays as-is | Why |
|---|---|
| One process, N repos in memory (`scheduler-design.md` S9/S10) | Decided; per-process-per-repo rejected. |
| One `taskScheduler`, one `mu`, one registered `scheduler.Item`, non-blocking poke | S3 invariant. 1:N adds zero timers. |
| `taskKey{repo, source, typ, target}`, `cadenceKey{repo, source, typ}` | Already include `repo` (S2/S3, S10). 1:N needs no key change. |
| `Admit`/`admitLocked` sooner-wins, three-bullet rule | Uniform per key; repo is already in the key. |
| `classify`/`TakeRetry`, often/occasional preferences | Unchanged formula. Input is this task's own schedule spacing, which is now per repo, so tiers are per (repo, source) automatically. |
| No connectivity/sleep-wake gates (S9) | Still rejected. An unreachable repo is a failure handled by the retry tiers. |
| `connectedRepo` with per-repo `sourceManagers`/`mounts`/`maint` | Stage 1 (shipped, pre-port). A (repo, source) pair is simply a `sourceManager` in that repo's bucket. The later `taskScheduler` port deletes `maint` (S6.10). |
| `exclusion.Store`/`ignoreerr.Store` keyed by source, not repo | Stage 3 correction. Exactly what "shared per-path exclusions" needs. |
| `maxParallelSnapshots` global, not per repo (S10) | Bounds local disk/CPU. Kept as the global cap; a per-repo upload gate sits inside it (S6.9). |
| `snapVerifs` per repo (S10) | Verify serialization is per storage. Kept; still to implement (S6). |
| `ConnectRepo` + `RetryInitRepository` startup loop (Stage 4) | Partial-failure tolerance per repo, no new retry mechanism. |

## 2. Data model

No new persisted "Plan" entity. A plan is derived: **(repoID, SourceInfo) such that
`s.repos[repoID].sourceManagers[src]` exists**. Its snapshot schedule, verify cadence/mode (including
`VerifyNewData`) and retention come from one resolved policy per (repo, source), built from three layers
(S6.4). Kopia stores policy per repo, so they differ per repo for free. Pause is that
`sourceManager`'s existing pause state, so pause is per (repo, source).

```go
// Stage 4 registry entry (persisted, JSON next to task-history.db).
type repoRegistryEntry struct {
    ID          string // stable, never reused; "default" for the migrated repo (LegacyRepoID)
    DisplayName string // UI label: "Fulcrum", "S3"
    ConfigFile  string // per-repo repository.config path (Stage 4)
    StorageKind string // "sftp", "s3", ... display only; real storage config lives in ConfigFile
    AutoConnect bool   // included in the CLI startup loop

    // Repo-global policy fields still holding a seeded Backup default, with the value written.
    // A field counts as seeded only while the repo's global policy still equals this value, so an
    // edit through the app or the CLI makes it user-set automatically. Used by "Apply to all repos?".
    SeededGlobal map[string]json.RawMessage // e.g. "scheduling.intervalSeconds" -> 3600

    // Sources unassigned from this repo with snapshots kept: no new tasks, but their per-path
    // retention policy stays and this repo's maintenance task expires them (S6.11).
    RetiredSources []string // SourceInfo string form
}

// Derived, never persisted. Built for status/UI from s.repos under serverMutex.RLock.
type planRef struct {
    repoID string
    src    snapshot.SourceInfo
}

type healthState int
const ( // ordered; rollup = max
    healthUnassigned healthState = iota // grey: no sourceManager for src in this repo
    healthPaused                         // grey: sourceManager paused
    healthOK                             // green
    healthUnknown                        // grey: repo registered but not connected yet
    healthWarning                        // amber
    healthError                          // red
)

type planHealth struct {
    RepoID       string
    State        healthState
    Reason       string    // "overdue 2 h", "last snapshot failed: ...", "not connected since 08:10"
    LastSnapshot time.Time // from cadenceKey{repoID, src, TaskSnapshot} in lastComplete
    LastVerify   string    // existing verify result text
    Schedule     string    // human text from THIS repo's policy: "every 4 h"
    NextRun      time.Time // see S4 "Next column"
}
```

`Task`, `RetryBudget`, `key()`, `taskKey`, `cadenceKey`, `completionInfo`: **unchanged**. `Task.Repo` is
the registry `ID`. `Task.Source` stays the `SourceInfo` string form, which is identical across repos
(`user@host:/path`); `Repo` is what tells them apart, exactly as S2 intends.

Multi-machine (parked): each machine is its own `Server` with its own `user@host`; nothing above assumes
one host. Kopia Repository Server mode would only change how a registry entry connects.

## 3. Global state and concurrency

`taskScheduler` gains one field; everything else in S3 is unchanged:

```go
type taskScheduler struct {
    mu            sync.Mutex
    queue         map[taskKey]Task
    readyTasks    []Task
    runningTasks  map[taskKey]Task
    lastAttempted map[cadenceKey]time.Time
    lastComplete  map[cadenceKey]completionInfo
    connected     map[string]bool   // NEW: repo IDs currently connected, mirrored from s.repos by
                                     // ConnectRepo/DisconnectRepo under mu. admitLocked reads it so a
                                     // late retry for a just-disconnected repo is dropped, without
                                     // taking serverMutex under mu (see lock order below).
}
```

**Lock order (new rule, written down because 1:N makes both locks hot):** `serverMutex` may be held when
taking `taskScheduler.mu` (`GetFutureTasks` reads `s.repos` then calls `Admit`); **never the reverse**.
Nothing that holds `mu` (`admitLocked`, the next-time callback, `Execute`'s bookkeeping) may touch
`s.repos` or `serverMutex`. That is why `connected` is mirrored instead of read from `s.repos`.

Gates (per `scheduler-design.md` S10):
- Snapshot: a **per-repo upload gate** on `connectedRepo` (default 1), taken first, then `beginUpload`/
  `endUpload` against the one global `maxParallelSnapshots`; released in reverse (decided 2026-11-12,
  S6.9). Two repos snapshotting the same path at the same time count as two uploads (they read the disk
  twice). The UI review's "small global cap per agent" **is** the global value.
- Verify: `connectedRepo.snapVerifs.turn()`, one at a time **per repo**. Fulcrum and S3 verifies run
  concurrently.
- Maintenance: no gate; one per repo by key.

## 4. Admission paths

| Caller | Change for 1:N |
|---|---|
| `GetFutureTasks` | Outer loop over `s.repos` (connected only), inner loop over **that repo's** `sourceManagers`. Builds `TaskSnapshot`/`TaskVerify` with `Repo: id`, schedule and verify cadence from `resolvedPolicy(id, src)` (S6.4), anchors from `lastAttempted`/`lastComplete[cadenceKey{id, src, typ}]`. One `TaskMaintenance` per connected repo (already in S10). Paused `sourceManager` -> no task, as today. Registered-but-unconnected repos produce nothing. |
| `OnSuccess` follow-up verify | Condition is `resolvedPolicy(task.Repo, task.Source).VerifyNewData` (was the global `preferences.VerifyNewData`). `buildFollowupVerify` copies `task.Repo`. Snapshot IDs are per repo, so the follow-up must target the same repo. |
| `RequestManual` | Signature gains repo: `RequestManual(repo, source, taskType, param)`. Pause check reads `s.repos[repo].sourceManagers[src]`. `Conflict` gains repo (below). New thin wrapper `RequestManualAll(source, taskType)` fans out over every connected repo whose `sourceManagers` has `src`, calling `RequestManual` per repo, and returns a per-repo result instead of one popup per repo. |
| `Conflict` | `Conflict(repo, source, taskType, withinMinutes)`, matching `t.Repo == repo && t.Source == source && t.Type == taskType`. Without the repo term, a running Fulcrum snapshot would reject a manual S3 snapshot of the same path (the original `psuedo.txt` compared Source+TaskType only; fixed in the aligned version). |

`admitLocked` gains exactly one line at the top: `if !s.connected[t.Repo] { return }`. Rest of the
three-bullet rule is unchanged.

**Next column ("S3 in 28 min").** Read from the scheduler's own state, per decision S6.4 of the scheduler
doc ("Future" tab is a passive view over `queue` u `readyTasks`): for a source, take the soonest
`TaskSnapshot` entry across all repos. Label `"<DisplayName> in x"`; drop the name when the UI is scoped
to one repo or the source has one plan; `"All in x"` when the two soonest are within 60 s. Gap: `queue`
only holds what `GetFutureTasks` admitted for its current period, so a daily S3 run may not be in `queue`
yet. Fallback for display only: that repo's policy natural time from the same anchor math. See S11 Q3.

## 5. Execution path

`ExecuteTask` and `Execute` keep their exact shape. Deltas:

```
Execute:
    mu.Lock()
    task := pop readyTasks front
    if task == nil { mu.Unlock(); return }
    key := task.key()                                      // Repo+Source+Type(+snapshot target for Verify)
    cKey := cadenceKey{task.Repo, task.Source, task.Type}  // Repo was missing; fixed in scheduler-design.md S5
    runningTasks[key] = task
    lastAttempted[cKey] = now
    mu.Unlock()

    err := run(task)     // run resolves the repo itself, see below
    ... unchanged: delete/TakeRetry/admitLocked under one lock, follow-up Admit outside it ...
```

`run(task)`:
- Resolves `cr := s.repos[task.Repo]` under `serverMutex.RLock()`, **before** any gate, and releases the
  lock before doing work. Missing (disconnected since admission) -> return an error; normal retry path;
  `admitLocked` then drops it via `connected`.
- `TaskSnapshot` -> repo upload gate, global `beginUpload`, then `s.runSnapshotTask(ctx, cr.rep, src, ...)`
  (Stage 1 already threads `rep`), then
  `verifyNewData` with the same `rep`.
- `TaskVerify` -> `s.runQueuedVerifyOnce(ctx, cr.rep, m, mode, percent)` gated by `cr.snapVerifs.turn()`.
  `mode`/`percent` re-read from `resolvedPolicy(task.Repo, src)` (so S3 can sample 5% while Fulcrum
  verifies added data).
- `TaskMaintenance` -> `s.runMaintenanceTask(ctx, cr.rep.(repo.DirectRepository))`. Kopia's own maintenance
  owner check still applies per repo. It also applies retention expiry to this repo's `RetiredSources`
  (S6.11), since no new snapshot will trigger it.
- Before `TaskSnapshot` runs, `exclusionCheck(task.Repo)` for this source (see S6.3). Drift -> push from
  `exclusion.Store`, record a warning, then snapshot. Push failure -> task fails -> retry tiers.

`ConnectRepo(ctx, id, rep)` additions (Stage 4 startup loop and UI connect both land here):
1. Rehydrate `lastComplete[cadenceKey{id, src, TaskSnapshot}]` from **that repo's** manifests for each of its
   sources (scheduler S6.5 rehydration, now per repo instead of once at startup).
2. Push shared exclusions for every source assigned to this repo (S6.3).
3. Under `mu`: `connected[id] = true`; poke the timer.

`DisconnectRepo(ctx, id)` additions: under `mu`, `connected[id] = false`; delete every `queue`/`readyTasks`
entry with `Repo == id`; leave `runningTasks` entries (their goroutines see ctx cancel and finish through
the normal delete); delete `lastAttempted`/`lastComplete` entries for `id` (they rehydrate on reconnect).
Repo data is never touched.

## 6. Decisions (confirmed)

1. **1:N source<->repo (locked 2026-11-12).** Supersedes the original 1:1 in roadmap Stage 6 and
   `scheduler-design.md` S10; both are updated.
2. **Independent snapshots per repo; no `kopia repository sync-to` (locked 2026-11-12).** A damaged or encrypted NAS
   repo must not propagate offsite, and S3 keeps its own retention.
3. **Backup Rules: Global -> Source -> Target, each level overridable (reversed 2026-11-12 lock on
   2026-12-15).** Originally locked as "exclusions are per path, shared across every repo" -- superseded.
   The real need surfaced building the Backup Rules page: a per-target override (e.g. excluding large media
   from a paid cloud target while keeping it on local/NAS). `internal/rules.Store` (server-wide) now holds
   three ordered, typed (Exclude/Include/Ignore-errors) tiers per source: Global, Source, and an optional
   Target override keyed by `(source, repoID)`. Each tier has its own "respect upstream" flag (default
   true): `respectUpstream ? own+upstream : own`, resolved recursively target -> source -> global by
   `resolveEffectiveRules`, with the upstream tier's rows evaluated first and this tier's own rows last --
   gitignore's sequential, last-match-wins semantics, so a more specific tier's Include genuinely overrides
   a broader tier's Exclude. `pushRulesToAssignedRepos` writes one source's resolved rules into every repo
   it is assigned to (skipping a repo that's registered but not connected), called on rule
   add/edit/remove/move/restore and from `ConnectRepo`. **The tradeoff knowingly given up**: "same files
   from any repo" no longer holds unconditionally -- only when every level's "respect upstream" stays on,
   which is the default, so an unmodified deployment is unaffected. `exclusionDriftReport(id)`/
   `exclusionCheck(id)` still run per repo; drift on one repo is a warning on that (repo, source) only.
   `ensureExclusionsImported` still only imports once, from whichever repo is first connected after the
   one-shot migration to `internal/rules`' unified `rules.json` (see that package's migration code -- the
   two predecessor files, `exclusion-rules.json` and `ignored-errors.json`, are deleted once migrated).
4. **Cadence in three layers, override semantics (locked 2026-11-12).** Most specific wins; no ceilings
   (a path may run more or less often than its repo's default).

   | Layer | Where it lives | Set when |
   |---|---|---|
   | App default | Preferences > Backup defaults (editable) | always; fallback for any field still unset |
   | Repo global | that repo's Kopia global policy | seeded from Backup defaults when the repo is added |
   | Per path | that repo's policy for `user@host:path` | user edits a source in that repo |

   Applies to the snapshot schedule and verify cadence/mode. `VerifyNewData` moves from a global preference
   into this policy, so it resolves per (repo, source). Resolution uses Kopia's native inheritance
   (global -> host -> user@host -> path, e.g. `policy.GetEffectivePolicy(ctx, cr.rep, src)`); any field
   still unset falls back to the app default. The scheduler reads exactly one resolved policy per
   (repo, source):

   ```go
   func (s *Server) resolvedPolicy(repoID string, src snapshot.SourceInfo) (*policy.Policy, error)
   ```

   Verify fields are the fork's own policy fields; `VerifyNewData` must be added as an optional
   (inheritable) field so an unset path inherits instead of reading "false". Retention follows the same
   Kopia inheritance (repo global -> path).

   **Backup defaults (decided 2026-11-12).** A new Preferences section holds the app defaults: snapshot
   schedule, retention, verify mode/cadence (including `VerifyNewData`). Rules:
   - Adding a repo seeds its global policy from Backup defaults and records each written field in
     `SeededGlobal`.
   - Migration seeds Fulcrum too. To avoid changing Fulcrum's behavior, the Backup defaults are first
     initialized from Fulcrum's current global policy (Kopia built-ins where unset); Fulcrum's fields are
     then recorded as seeded.
   - Changing a default prompts "Apply to all repos?". **Yes:** for each repo, update the repo-global field
     only if it is still seeded (its value equals `SeededGlobal[field]`), then record the new value. A field
     the user set at repo level (through the app or the CLI) is left alone. **No:** only repos added later
     get the new value.
   - Because every repo's global policy is seeded, Kopia's built-in defaults never silently stand in for an
     app default on native fields; the runtime fallback in `resolvedPolicy` only matters for the fork's
     verify fields.
5. **Health per (repo, source)**, computed on read from `sourceManager` status + `lastComplete`/
   `lastAttempted` + connection state:
   - Error: overdue (now > due + grace), last snapshot failed with `TakeRetry` exhausted, last verify failed,
     repo not connected for longer than one schedule interval.
   - Warning: retries in progress, partial/skipped verify, file errors, exclusion drift re-applied, repo not
     connected (shorter), Kopia maintenance owner is another `user@host`.
   - Unknown: registered, not yet connected since start. Paused / Unassigned: grey.
   Rollups = max: per source over repos; per repo over its sources plus repo-level items; global over repos.
6. **Unreachable repo = failure, not a gate.** Not connected -> not in `s.repos` -> no tasks; Stage 4's
   `RetryInitRepository` keeps trying. Drops while connected -> tasks fail -> retry tiers, per S9. No new
   error class, no special-casing by cause.
7. **Migrated repo keeps `ID = LegacyRepoID` ("default")**, DisplayName "Fulcrum", so the un-nested legacy
   routes keep resolving to it. No data move.
8. **Repo removal never deletes data by accident** (see S6.11).
9. **Upload gates (decided 2026-11-12).** Per-repo upload gate (default 1) on `connectedRepo`, inside the
   global `maxParallelSnapshots` cap; acquire repo gate, then global; release in reverse. A multi-hour S3
   upload then holds only S3's slot and one global slot. Where the global value comes from (the plan's
   `TODO(stage-2)`) is still open (S11 Q1).
10. **Port ordering (decided 2026-11-12).** The `taskScheduler` port is not implemented yet. Stage 1's move
    of `maint` into `connectedRepo` shipped first on the pre-port code; the port lands later and deletes
    `srvMaintenance`/`maint`. The S2-S5 deltas in this doc apply to the port when it is written.
11. **Removal (decided 2026-11-12; UI in the plan's Stage 5).**
    - Unassigning a source from a repo asks keep vs. delete its snapshots; **default keep**. Keep: the
      `sourceManager` is removed, the per-path policy (with retention) stays, the path is added to
      `RetiredSources`, and that repo's maintenance task expires the kept snapshots by retention. Delete:
      the source's snapshot manifests in that repo are deleted and space is reclaimed by GC (on an Object
      Lock repo, physically after the locks expire).
    - Disconnecting a repo never touches data (`DisconnectRepo`, registry entry kept or removed).
    - Deleting a repo is a separate explicit action that requires typing the repo name. On an Object Lock
      repo the dialog states that deletion is blocked until the lock expires. The blob-deletion
      implementation itself still needs its own design pass (`scheduler-design.md` S10 deferred).

## 7. File-level impact

- `internal/server/task_scheduler.go` - `connected` map; `admitLocked` connected check; `Conflict`/
  `RequestManual` gain `repo`; new `RequestManualAll`; `GetFutureTasks` nested loop; `cadenceKey` fix in
  `Execute`; `buildFollowupVerify` copies `Repo`; `run` resolves `s.repos[task.Repo]`.
- `internal/server/server.go` - `ConnectRepo`/`DisconnectRepo` call into `taskScheduler` (rehydrate,
  `connected`, purge); Stage 4 registry load + startup loop.
- `internal/server/exclusions.go`, `api_exclusions.go` - push to all assigned repos; import-once rule;
  per-repo drift in `exclusionDriftReport`.
- `internal/server/snapshot_verify_run.go` - `snapVerifs` per `connectedRepo` (prerequisite, S10).
- `internal/server/verifier.go` - one process-wide poller looping repos (S10) **and** the
  `atomic.Pointer[verifier]` synchronization fix the plan says must land before a second repo enables the
  verifier.
- `taskstore`/`TaskHistory` - repo-id column (deferred in Stage 3; now required, see S10 phasing).
- `internal/server/api_*.go` - aggregate endpoints (S10).
- GUI - Stage 5 items (S10).

## 8. Tests needing a rewrite / new tests

- `scheduler_simulation_test.go`: two repos, same `SourceInfo`, different schedules; assert independent
  `lastComplete`, independent retry cycles, follow-up verify stays in its repo.
- `Conflict`: running Fulcrum snapshot does not block manual S3 snapshot of the same path.
- `DisconnectRepo` mid-retry: the retry re-admission is dropped; other repo's queue untouched.
- `ConnectRepo` late (repo unreachable at start): rehydration happens on connect; no duplicate snapshot.
- Exclusions: edit pushes to both repos; drift on one repo reported only for that repo; second-repo connect
  does not import into the store.
- Verify: Fulcrum and S3 verifies run concurrently; two S3 verifies serialize.
- Lock order: race-detector run with concurrent `GetFutureTasks`, `ConnectRepo`, `DisconnectRepo`.

## 9. Evaluated and discarded

- **`kopia repository sync-to` for the offsite copy.** One upload, exact mirror, but it copies NAS damage
  offsite and cannot keep different retention. Rejected 2026-11-12.
- **Per-repo exclusions.** Originally rejected here as breaking "same files from any repo." **Reversed
  2026-12-15** -- see decision 3 in S6: a real per-target need (e.g. a paid cloud target excluding large
  media while a local/NAS target keeps it) outweighed the invariant, which now holds by default (every
  level's "respect upstream" on) rather than unconditionally.
- **Applying exclusions in-process only (never writing them to repo policy).** Simpler, but the repo's
  policy would disagree with what was snapshotted (CLI, restore on another machine). Rejected.
- **A `Connect` TaskType and an `errTargetUnavailable` retry class (r1 of this doc).** Withdrawn: Stage 4
  already decided `RetryInitRepository` handles connect retries ("no new retry mechanism needed"), and S9
  rejects special-casing failures by cause.
- **Per-repo `maxParallelSnapshots` replacing the global cap (r1 of this doc).** Withdrawn in favour of S10's
  global value; the narrower per-repo upload gate inside it was decided instead (S6.9).
- **A persisted Plan list in an app config file (r1 of this doc).** Withdrawn: a plan is already "a
  `sourceManager` in that repo", and its settings already live in that repo's policy. A second copy would
  be a second source of truth to drift.

## 10. Multi-target architecture and phasing

Mapped onto the existing roadmap. Done: Stages 1-3.

**Stage 4 - registry + startup loop (as planned, plus):**
- Adding a repo seeds its global policy from Preferences > Backup defaults and records `SeededGlobal`;
  migration initializes Backup defaults from Fulcrum's global policy and seeds Fulcrum (S6.4).
- Registry file `repo-registry.json` next to `task-history.db` (name proposed). Sanitize/validate IDs here,
  since IDs derive filenames (`storage-usage.json` already does) - already flagged in Stage 3.
- Migration on first start with no registry: one entry `{ID: "default", DisplayName: "Fulcrum", ConfigFile:
  <current repository.config>}`. Existing sources stay as they are in that repo, which already makes each
  one a plan. `exclusion.Store` already holds the rules (`ensureExclusionsImported(LegacyRepoID)`). Nothing
  moves; deleting the registry falls back to today's single-repo behavior.

```json
{
  "version": 1,
  "repos": [
    { "id": "default", "displayName": "Fulcrum", "storageKind": "sftp", "autoConnect": true,
      "configFile": "~/Library/Application Support/kopia/repository.config",
      "seededGlobal": { "scheduling.intervalSeconds": 3600, "retention.keepDaily": 14 },
      "retiredSources": [] },
    { "id": "s3-offsite", "displayName": "S3", "storageKind": "s3", "autoConnect": true,
      "configFile": "~/Library/Application Support/kopia/repos/s3-offsite.config",
      "seededGlobal": { "retention.keepDaily": 14 },
      "retiredSources": [ "markmalamut@marks-laptop:/Users/markmalamut/Pictures/Photos Library.photoslibrary" ] }
  ]
}
```

Per-plan settings are not in this file. They are each repo's own policy for the source, e.g.:

```
default    markmalamut@marks-laptop:/Users/markmalamut  scheduling.intervalSeconds=3600
                                                        retention keepLatest=10 keepHourly=48 keepDaily=14 ...
s3-offsite markmalamut@marks-laptop:/Users/markmalamut  scheduling.timeOfDay=02:30
                                                        retention keepLatest=3 keepDaily=7 keepWeekly=4 keepMonthly=6
both       files.ignore = <written from exclusion.Store>
```

Credentials: repo password and storage keys stay where Kopia keeps them per config file (macOS keychain via
persisted credentials). S10's "encrypted at rest the same way" holds; see S11 Q2 for S3 keys.

**Prerequisites before a second repo is connected (also listed in the plan's Stage 4):**
1. `verify` synchronization fix (plan: "must solve before a second repo can safely enable the verifier").
2. `snapVerifs` per `connectedRepo`.
3. `TaskHistory`/`taskstore` repo-id column. Needed for: Tasks page Target column and filter, per-repo
   "last run failed" after a restart, health tooltips. This is the work Stage 3 deferred as "bigger than
   Stages 1+2 combined"; 1:N makes it required, not optional.
Not a blocker: `notifyHub` repo tagging (lower priority; `notifyprofile` already repo-safe).

**Stage 5 - GUI.** The agreed GUI decisions (target switcher, per-repo health dots, Last snapshot
"newest / oldest", Next column, split Snapshot now, Targets page renames, Tasks page Target column and
maintenance toggle, Preferences > Backup defaults with "Apply to all repos?", unassign keep/delete dialog,
Disconnect vs. typed-name Delete repo) are listed in the plan's Stage 5 and not repeated here. This doc supplies what they
need: `planHealth` (S2), health rules (S6.5), the Next column rule (S4), `RequestManualAll` (S4), and the
API below.

**API (Stage 2 nesting already gives per-repo variants of every existing route). New, cross-repo only:**

| Endpoint | Purpose |
|---|---|
| `GET /api/v1/repos` | Registry + per-repo connection state, connect error, rollup health, storage summary. |
| `POST /api/v1/repos`, `PUT/DELETE /api/v1/repos/{repoID}` | Register/connect, edit display name/autoConnect, unregister (= `DisconnectRepo`, no data deletion). |
| `POST /api/v1/repos/{repoID}/delete-data` | `{confirmName}` must equal the display name. Object Lock repo -> `409` with the lock expiry for the dialog. Implementation deferred (S6.11). |
| `GET/PUT /api/v1/preferences/backup-defaults` | Read/edit Backup defaults; `PUT` takes `applyToAllRepos`; response lists per-repo fields updated vs. skipped as user-set. |
| `GET /api/v1/sources-all` | One row per path: `plans[]` (`planHealth` per repo), rollup, `next {repoID, at, tie}`, `lastSnapshot {newest, oldest}`. |
| `PUT /api/v1/sources-all/assign` | `{path, repoIDs[], onUnassign: "keep"\|"delete"}` (default `keep`): create the source in newly assigned repos; for removed repos keep (retire, S6.11) or delete its snapshots. |
| `POST /api/v1/sources-all/snapshot` | `{path, repoID?}`: omitted -> `RequestManualAll`; response `results[] {repoID, admitted|conflict|paused|notConnected}`. |
| `GET /api/v1/tasks?repoID=&kind=&includeMaintenance=` | Adds `repoID`, `sourcePath` per row (needs prerequisite 3). |
| `GET /api/v1/health` | Global + per-repo rollup for the switcher dot. |
| Exclusions endpoints | Save -> store -> push to all assigned repos; response lists per-repo push result. |

Endpoint names for the cross-repo routes are proposals.

**Stage 6 - assignment (revised to 1:N) + S3:**
- Assign/unassign UI on New source / source edit: checkbox per repo, with that repo's schedule/retention
  (written to that repo's policy).
- First cloud repo is **hot storage**: S3 Standard / Standard-IA, Backblaze B2, or Wasabi. No Glacier /
  Deep Archive classes, so Maintenance and Verify run normally with no special casing. For S3: bucket
  with versioning + Object Lock, repo created with Kopia's retention mode/period, object locks extended
  during maintenance, lifecycle rule for noncurrent versions, dedicated IAM user scoped to the bucket.
  Cost levers are per-path or repo-global policy: shorter retention, less frequent schedule, sampled
  verify. First snapshot per path is a full upload.

**Failure modes**

| Failure | Behavior |
|---|---|
| S3 unreachable at start | Not connected; `RetryInitRepository` retries; S3 dots Unknown -> Warning -> Error; Fulcrum unaffected. |
| S3 drops mid-snapshot | Snapshot fails -> retry tiers for (s3, src). Other repos unaffected. Upload slot freed on failure. |
| Long S3 upload | Holds S3's repo gate and one global slot. Fulcrum uses its own repo gate; it waits only if the global cap is 1. |
| Default changed, "Apply to all" | Seeded fields updated per repo; user-set fields skipped and listed; an unreachable repo is updated on its next `ConnectRepo`. |
| Exclusion push fails on one repo | Store saved; that repo's snapshot fails until push succeeds; others proceed. |
| Policy edited via CLI in one repo | `exclusionCheck(id)` detects before the next snapshot; re-applied; warning. |
| Disconnect while retry pending | Purged; late re-admission dropped by `connected`. |
| Restart | Per S6.5: memory-only queue/retries; `lastComplete` rehydrated per repo on `ConnectRepo`. |
| Same path read twice | Each repo hashes independently (different keys); incremental runs skip unchanged files per repo's previous manifest. |

## 11. Open questions

Resolved 2026-11-12 and removed from this list: upload slots (S6.9), app-default changes and Kopia built-in
defaults (S6.4 Backup defaults), port timing (S6.10), unassigning a repo (S6.11).

1. **Global cap source.** Where `maxParallelSnapshots` itself comes from (the plan's `TODO(stage-2)`:
   server-level config vs. a repo policy), and its default (1 or 2).
2. **S3 keys.** Accept them in the per-repo Kopia config/keychain like the SFTP repo, or require the AWS
   credential chain?
3. **Next column beyond `queue`'s period.** OK to compute display-only natural times from policy for repos
   whose next task is not admitted yet, or widen `GetFutureTasks`' period?
4. **Exclusion drift direction.** Store always wins (current proposal), or show "changed outside the app:
   adopt / re-apply" for a repo?
5. **Object Lock mode/period** (GOVERNANCE vs COMPLIANCE, e.g. 30 d) given shorter S3 retention.
6. **Unreachable escalation**: Warning -> Error after one schedule interval, or a fixed time (24 h for S3)?

---

### Changes from r3

- Status r4.
- S3, S5, S6.9: per-repo upload gate (default 1) inside the global cap - decided.
- S2, S6.4, S10: Preferences > Backup defaults; seeding (Fulcrum at migration, defaults initialized from
  Fulcrum); `SeededGlobal` tracking; "Apply to all repos?" updates seeded fields only.
- S6.10: port ordering decided (Stage 1 maint move first, port later deletes it).
- S2, S5, S6.11, S10 API: removal - unassign keep (default) / delete, `RetiredSources` expired by maintenance;
  disconnect never touches data; typed-name delete-repo, blocked under Object Lock.
- S11: resolved questions removed; list renumbered (6 left).

### Changes from r2

- Status r3; references point to the 2026-11-12 aligned versions of Mark's three docs.
- S1/S6.1: 1:N is now stated in all docs (no longer a conflict with plan Stage 6 / scheduler S10).
- S2, S4, S5, S6.4: three-layer cadence with override semantics (app default -> repo global -> per path),
  `resolvedPolicy(repo, source)`, `VerifyNewData` moved from preferences into policy.
- S10 Stage 4: repo global policy seeded on add; prerequisites aligned with the plan (notifyHub not a blocker).
- S10 Stage 5: UI decision list moved to the plan's Stage 5; this doc references it.
- S10 Stage 6: cloud repo = hot storage (S3 Standard/IA, B2, Wasabi); no Glacier.
- S11: Q1 now carries the recommended answer (per-repo gate + global cap, open); old Q2 (VerifyNewData)
  resolved and replaced by the preference-propagation question.

### Changes from r1 (kept for history)

- Rebased on Mark's multi-repo plan and the real scheduler doc; section numbers now mirror
  `scheduler-design.md` S1-S10.
- Renamed Target -> repo/`repoID` in code (Target already means the Verify snapshot target); "Target"
  kept as UI label only.
- Dropped: `TaskKey{Target, Source, Type}` (key already has `repo`), `Task.ID`/guarded delete/
  do-not-promote language (superseded in the real doc by the widened key), Connect TaskType,
  `errTargetUnavailable`, `targetConns`, per-target `maxParallelSnapshots`, `agent.json` with
  Plans/Sources/keychain refs, `Agent` type.
- Added: `Conflict`/`RequestManual` repo parameter, `RequestManualAll`, `connected` map + lock order,
  `cadenceKey` fix, `ConnectRepo`/`DisconnectRepo` scheduler hooks, exclusion import-once rule,
  prerequisites (verify sync, per-repo `snapVerifs`, taskstore repo tagging), Stage 4 registry JSON.
