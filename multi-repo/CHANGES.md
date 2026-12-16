# Kopia docs alignment - 2026-11-12

Originals are untouched in `kopia-src/`. This folder holds the aligned copies. Every edit in Mark's three
docs is marked "(updated 2026-11-12)". "Target" is a UI label only; code says repo/`repoID`.

## scheduler-design.md

- S1 Scope: Admit uniqueness described as Repo+Source+Type (was Source+Type).
- S3 Global state: `connected map[string]bool` added to `taskScheduler`.
- S4 Admission table, GetFutureTasks: loops repos then each repo's sources; schedule = one resolved policy per (repo, source); one Maintenance task per connected repo.
- S4 Admission table, RequestManual: `Conflict(repo, source, type, 15min)`; signature `RequestManual(repo, source, type, param)`; new `RequestManualAll` fan-out.
- S4 Admit rule text: "exactly Repo+Source+Type" (was Source+Type).
- S4 after RequestManual paragraph: `Conflict` matches Repo+Source+Type, with the reason.
- S5 Execute snippet: `cadenceKey{task.Repo, task.Source, task.Type}` (bug fix: Repo was missing); key comment says Repo+Source+Type.
- S5 Execute snippet: follow-up verify gated by `resolvedPolicy(task.Repo, task.Source).VerifyNewData` (was `preferences.VerifyNewData`); `buildFollowupVerify` copies Repo; stale "DIFFERENT Source+Type key" comment fixed.
- S5 admitLocked: key comment fixed; drops tasks whose repo is not in `connected`.
- S5 run(task): resolves `s.repos[task.Repo]` first; Verify gate is `cr.snapVerifs.turn()` per repo; Maintenance key comment fixed.
- S6 decision 3: schedule config = resolved (repo, source) policy.
- S6 decision 4: task-history.db rows need a repo id (prerequisite).
- S6 decision 5: lastComplete rehydrated per repo on ConnectRepo.
- S7 File-level impact: new bullet listing the multi-repo deltas.
- S9: new entries "repository sync-to" (rejected) and "One repo per source (1:1)" (superseded).
- S10 intro: each source can be assigned to many repos (was 1:1).
- S10 GetFutureTasks bullet: per-repo source loop yields independent tasks per repo.
- S10 Server.rep bullet: `repos map[string]*connectedRepo` (matches shipped Stage 1); N sourceManagers per path.
- S10 snapVerifs bullet: a connectedRepo field; not yet moved; prerequisite.
- S10 maint bullet: Stage 1 interim (maint in connectedRepo) vs. port deleting it, reconciled.
- S10 verifier bullet: verify atomic.Pointer sync fix is a prerequisite.
- S10 maxParallelSnapshots bullet: kept global; OPEN question with recommended per-repo gate inside the global cap.
- S10 new bullets: three-layer cadence (override, no ceilings, VerifyNewData into policy, resolvedPolicy); `connected` + lock order; shared per-path exclusions; hot-storage cloud repos (no Glacier); prerequisites list.
- S10 Deferred: REST repo-scoping marked done (Stage 2); per-repo config -> Stage 4; GUI -> Stage 5 + naming note.

## psuedo.txt

- Globals: new `connectedRepos<Repo>` with lock-order note.
- ManualConflictToleranceMinutes comment: Repo+Source+TaskType.
- GetFutureTasks: loops repos then sources; three-layer resolved policy; one MAINT per connected repo.
- admitLocked: drops tasks whose Repo is not connected.
- Admit comment: Repo+Source+TaskType.
- Conflict: takes repo; matches `t.Repo == repo`; comment explains why.
- RequestManual: takes repo; pause checked per (repo, source); buildTask gets repo; returns outcome when called from RequestManualAll.
- New RequestManualAll: fans out per assigned connected repo, one combined message.
- Execute: follow-up comment fixed; follow-up gated by `resolvedPolicy(task.Repo, task.Source).verifyNewData` (was preferences.verify); "verify policy settings".
- classify: period input is the resolved (repo, source) policy's schedule.
- New ConnectRepo/DisconnectRepo scheduler hooks at the end (rehydrate, connectedRepos, purge).

## multi-repo-implementation-plan.md

- Header: roadmap update note (Stage 4/5/6 changes, pointer to multi-target-design.md).
- Stage 3 correction paragraph: Stage 6 end state is one source to many repos; rules apply in every repo.
- Stage 3 deferred, TaskHistory: no longer optional; prerequisite before a second repo.
- Stage 1 completion notes, verify: listed as a Stage 4 prerequisite with snapVerifs.
- Context: sources assignable to many repos; roadmap mention of assignment is 1:N.
- Roadmap Stage 4: migration (LegacyRepoID "default" / "Fulcrum"), repo global policy seeded from app default, import-once exclusions, ID validation; prerequisites list (verify sync, snapVerifs per repo, taskstore repo tagging).
- Roadmap Stage 5: agreed GUI decisions (target switcher, per-repo health dots + tooltip + legend, Last snapshot newest/oldest, Next "<target> in x"/"All in x", split Snapshot now, Targets page renames and buttons, Tasks Target column + maintenance toggle, host picker hidden).
- Roadmap Stage 6: 1:N assignment, independent snapshots, no sync-to, shared exclusions, three-layer cadence, VerifyNewData into policy, scheduler deltas, hot-storage cloud repo.
- maxParallelSnapshots section: still global; open question with recommended per-repo gate + global cap.

## multi-target-design.md (r2 -> r3)

- Header: Draft r3; references the aligned versions; edit-marker note.
- S1: 1:N now stated in all docs; scope list adds three-layer cadence; UI decisions live in plan Stage 5.
- S2: plan settings come from one resolved policy per (repo, source).
- S3: per-repo upload gate described as recommended, still open.
- S4: GetFutureTasks uses `resolvedPolicy`; follow-up verify gated by policy `VerifyNewData`; Conflict note updated.
- S5: cadenceKey comment points to the fixed scheduler doc; verify mode/percent from `resolvedPolicy`.
- S6.1-3: "locked 2026-11-12" wording.
- S6.4: replaced with the three-layer cadence decision (table, override semantics, resolvedPolicy signature, VerifyNewData as inheritable field).
- S9: sync-to rejection dated.
- S10 Stage 4: repo global policy seeded on add; prerequisites match the plan (notifyHub not a blocker).
- S10 Stage 5: UI list replaced by a reference to the plan's Stage 5.
- S10 Stage 6: cloud repo = hot storage (S3 Standard/IA, B2, Wasabi), no Glacier, maintenance/verify normal.
- S11: Q1 carries the recommended answer (open); Q2 replaced (VerifyNewData resolved) by preference-propagation question; new Q10 on Kopia's built-in defaults vs app-default fallback.
- Changes-from-r2 section added.

---

# Round 2 - 2026-11-12 (Mark's decisions: upload gates, port order, Backup defaults, removal)

## scheduler-design.md

- Header: status note - `taskScheduler` port not implemented yet; Stage 1 shipped first on pre-port code; port later deletes `srvMaintenance`/`maint`.
- S5 run(task), TaskSnapshot: per-repo upload gate (default 1) taken first, inside the global cap.
- S6 decision 1: notes the per-repo upload gate and per-repo `snapVerifs`.
- S7 server.go bullet: per-repo upload gate on `connectedRepo`.
- S10 maint bullet: ordering made definitive (Stage 1 move first, port deletes later).
- S10 maxParallelSnapshots bullet: per-repo gate inside the global cap DECIDED; only the global value's source stays open.
- S10 cadence bullet: Preferences > Backup defaults; seeding (incl. Fulcrum at migration); "Apply to all repos?" updates seeded fields only.
- S10 Deferred, "Permanently delete": UX decided (disconnect never touches data; typed-name delete; blocked under Object Lock); implementation still deferred.

## psuedo.txt

- ExecuteTask comment: upload slots = per-repo gate (default 1) inside the global cap; Verify gate per repo.
- GetFutureTasks comment: app default = Preferences > Backup defaults; unassigned-but-kept sources build no tasks and are expired by that repo's MAINT.

## multi-repo-implementation-plan.md

- Header: definitive ordering note (port not implemented; Stage 1 maint move first; port deletes later).
- Stage 1 completion notes, maint bullet: same ordering, definitive.
- Roadmap Stage 4: seeding from Backup defaults; migration initializes defaults from Fulcrum's global policy; registry tracks seeded vs user-set repo-global fields.
- Roadmap Stage 5: new UI items - Preferences > Backup defaults with "Apply to all repos?", unassign Keep (default) / Delete dialog, Disconnect vs typed-name Delete repo with Object Lock message.
- Roadmap Stage 6: removal semantics (keep default, kept snapshots expired by maintenance; delete-repo implementation still needs a design pass).
- maxParallelSnapshots section: per-repo gate inside the global cap DECIDED.

## multi-target-design.md (r3 -> r4)

- Header/S1: r4; scope lists Backup defaults, upload gates, removal.
- S1 table: maint row notes the port ordering; maxParallelSnapshots row points to S6.9.
- S2: `repoRegistryEntry` gains `SeededGlobal` (seeded vs user-set tracking) and `RetiredSources`.
- S3 / S5: per-repo upload gate then global `beginUpload`; maintenance expires `RetiredSources` by retention.
- S6.4: Backup defaults section, seeding rules (Fulcrum at migration), "Apply to all repos?" semantics; old Kopia-built-in-defaults question resolved.
- S6.8-S6.11: new decisions - upload gates, port ordering, removal (unassign keep/delete, disconnect, typed-name delete, Object Lock).
- S9: per-repo maxParallelSnapshots entry reworded (gate inside the cap decided).
- S10: Stage 4 seeding line; registry JSON shows `seededGlobal`/`retiredSources`; Stage 5 reference list extended; API adds delete-data, backup-defaults, assign `onUnassign`; failure modes updated.
- S11: resolved questions removed; 6 remain (renumbered).
- Changes-from-r3 section added.
