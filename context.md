# Context for a fresh session

Read this first (also reachable as `~/Projects/kopia/context.md`), then `backup.md` (full setup reference). The backlog is the **Open items** section below -- check there first; `docs/todo.md` is an older, mostly-superseded to-do list kept for history. Last updated 2026-11-18.

## What this is
Hourly Kopia backups of this Mac (`/Users/markmalamut` and `/Applications`) to a Synology NAS (`fulcrum`) over SFTP. This repo holds the documentation, deploy script, launchd template and helper tools. The Kopia server is a **custom build** with extra UI features; the source is elsewhere.

## Where things are
| What | Where |
|---|---|
| This repo (docs, `bin/deploy-server.sh`, `launchd/`, `tools/`) | `~/Projects/kopia/setup` (see Layout below) |
| Kopia server source (branch `custom`, based on v0.23.1) | `~/Projects/kopia/server` |
| Web UI source (branch `custom`) | `~/Projects/kopia/gui` |
| Installed server app | `~/Applications/KopiaServer.app`, run by LaunchAgent `com.markmalamut.kopia-server` |
| UI | http://127.0.0.1:51515 (user `kopia`, password in `~/.config/kopia-server/credentials`) |
| Repo config | `~/Library/Application Support/kopia/repository.config` |
| Task history DB (SQLite) | `~/Library/Application Support/kopia/task-history.db` (views `task_history`, `snapshot_error_history`) |
| Settings | `~/Library/Application Support/kopia/ui-preferences.json` |
| Logs | `~/Library/Logs/kopia/` (CLI, content logs), `~/Library/Logs/kopia-server.log` |
| Repo on the NAS | `backup@fulcrum.local:/Backups/kopia-repo` (SFTP, AES256-GCM, repo password in the password manager) |

Deploy a change: `~/Projects/kopia/setup/bin/deploy-server.sh [--test]`. Test commands are in `backup.md` → Operating it.

## Open items
The backlog. Folded in from `bugs.md` on 2026-11-18 (deleted) so there is one place to check, not several.

- [ ] Unify Exclusions and Ignored errors in the UI. Full design below, under "Exclusions vs
      Ignored errors" (2026-11-14): approved, nothing built. Backend stays two separate
      stores/mechanisms (Exclusion writes into Kopia's real policies; Ignored error is
      GUI-only, never touches policies) -- only the UI unifies: one table (every row "a rule
      about a path," a Kind badge Exclude/Ignore, shared Applies-to/Added/Expires columns),
      one add/edit form with a Kind toggle that swaps the rest of the fields, validated on
      save rather than gated upfront (e.g. a wildcard pattern like `*.tmp` fails inline on an
      Ignore-kind save, not hidden beforehand). Net rules for a source widens to show both
      kinds together. Replaces `pages/Exclusions.jsx`'s per-kind tabs and
      `preferences/Preferences.jsx`'s Ignored Errors tab with one new top-level page (name
      still open); `FailedFiles.jsx`'s Ignore/Exclude dialogs keep triggering the same
      underlying add calls.

- [ ] Repository page: Actions should be Refresh only. When clicking on the repo there should
      be a set of actions like 1) Connect or Disconnect; 2) Pack Blobs (which is quick
      maint); 3) Delete unused data (which is GC); 4) Statistics which shows extended repo
      info like blob size distribution and other relevant info. Update description and
      settings should still be shown. Use the preference page look (boxes around sections
      with section names indented and over part of the box).

- [ ] Snapshot delete gives no feedback while in progress. Root cause found:
      `ConfirmDialog`'s confirm button just goes `disabled` while `busy`, no spinner or
      label change (`gui/src/next/ui/ConfirmDialog.jsx`), so a slow delete (e.g. flaky SFTP)
      looks frozen. Fix: show a spinner + "Deleting…" while busy. Not yet implemented.

- [ ] Snapshot throughput is very slow -- e.g. ~58 files/sec at one point tonight, well
      below the historical range seen in task-history (2,551-22,541 files/sec across past
      runs). Partly explained by this run doing real first-time work in previously
      FDA/dataless-blocked directories (iCloud, Library/Accounts, etc. -- real disk+network
      I/O instead of instant permission-denied skips), but not fully investigated or ruled
      out as also involving something else. Still needs real profiling to settle, not more
      guessing. Researched (not guessed) what progress signals actually exist per workflow,
      with file:line citations, to inform any stall-detection/feedback redesign:
      - **Snapshot upload**: already had its own fine-grained progress before tonight --
        `upload.Progress` (`snapshot/upload/upload_progress.go`) fires `HashedBytes()`
        every 64KB chunk while hashing (`upload.go:411`) and `UploadedBytes()` per
        pack-blob flush. Both existed pre-tonight, aggregate continuously via atomics,
        and reach the UI throttled to 1/sec (`source_manager.go:592-600`, pre-existing).
        Tonight's only addition here is `taskprogress.Tick()` in the shared retry layer
        (`internal/retry.internalRetry`) -- coarser and less frequent than the pre-existing
        `HashedBytes` calls, so an unlikely cause of a multi-minute slowdown, though not
        ruled out without profiling.
      - **Verify has a real gap**: `checkFile` (`internal/server/snapshot_verify.go:218-260`)
        does `io.Copy(io.Discard, r)` over a whole file and only calls `v.report()` via
        `defer` -- *after* the whole file is read. No per-chunk signal exists inside a
        single file's verify-read. A very large file being verified shows zero counter
        movement until it finishes. (The underlying object reads likely still go through
        retry-wrapped `GetBlob` calls across pack blobs, so the generic `Tick()` probably
        still fires during this, but the UI-visible counters do not.)
      - **Maintenance has no progress wiring at all**: `server.go:1141` passes the
        `uitask.Controller` as `_` -- explicitly discarded. No `ReportCounters` or
        `ReportProgressInfo` anywhere in `repo/maintenance/*.go`. Only task start/end are
        visible to the UI.
      - Conclusion: the retry-layer `Tick()` sits at the one layer all three workflows
        already share (`repo/blob.Storage`), so it's a reasonable generic stall-detection
        signal without per-workflow special-casing. The real gaps found are *feedback*
        gaps, not performance causes: Maintenance shows nothing at all, Verify shows
        nothing mid-file. Neither explains a performance regression by itself.

### Open items: done
- [x] Media Library and Desktop Folder TCC popups ("KopiaServer.app would like to access...")
      have stopped appearing — user confirmed as of 2026-11-03. Root cause was never
      independently confirmed for these two specifically (unlike the Full Disk Access case,
      where the stale-code-requirement / ad-hoc-signing-churn fix was proven with
      numFailed=0 before and after). Most likely the same stable code-signing cert fix
      resolved them too, since ad-hoc re-signing on every rebuild would churn every TCC
      category's grant identity, not just FDA's — but that's a plausible explanation, not a
      verified one. Reopen if they come back.
- [x] Scoped how much of the codebase is macOS-specific, ahead of a possible per-OS driver
      architecture. Diffed `custom` against real upstream `kopia/master` and audited the
      deploy layer. Findings:
      - **Go backend is already abstracted** -- every OS-specific behavior (keep-awake via
        `caffeinate`, iCloud/cloud-placeholder detection via `SF_DATALESS`, AppleScript/
        iMessage/Mail notifications, plus upstream's own password-prompt/mount/path/
        tempfile handling) already follows Go's native build-tag driver pattern: a shared
        interface file + `*_darwin.go` + `*_other.go`/`*_windows.go`/`*_linux.go`. ~23
        files total. No new framework needed here -- a hand-rolled interface/registry
        would just reinvent what `//go:build` already gives for free.
      - **The install/service layer is the one unabstracted, 100%-macOS-only part**: the
        root `Makefile` (codesign with the stable local cert, `launchctl bootout`/
        `bootstrap` against `setup/launchd/*.plist`) and TCC/Full Disk Access itself, which
        has no Linux/Windows equivalent to abstract *to*. ~80 lines, no plans to touch
        unless/until a second OS target is real -- then it's a second install script
        (systemd unit on Linux, Windows Service on Windows) picked by `uname`, not a
        redesign.
      - **One real driver gap, not a framework gap**: `local_fs_dataless_other.go` (used
        for Linux and Windows alike) is a no-op stub, correct for Linux (no OS concept to
        detect) but a genuine blind spot on Windows -- OneDrive/cloud-sync placeholders
        are real and detectable there via `FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS`/
        `RECALL_ON_OPEN`, just through a completely different mechanism than macOS's
        `st_flags` bit. Would need its own `local_fs_dataless_windows.go` if ever needed;
        not written, no current Windows target.
- [x] The "Future" tab's first entry per source now comes from the source manager's own
      live `getNextSnapshotTime()`/`getNextVerifyTime()` (which already reflects actual
      last completion, sleep/wake deferral, and the too-soon suppression) instead of a
      blind `SchedulingPolicy.NextSnapshotTime(now, now)` recompute that had no idea an
      earlier slot was still overdue-and-pending. Verified live: with the real pending
      target at 09:00 for one source and 12:00 for another (/api/v1/sources'
      nextSnapshotTime), the Future tab's first entries now match exactly. Only the first
      entry per source/kind can be made honest this way -- the source manager tracks just
      the one next target, not a run of future ones -- so entries after it still project
      the policy forward, same as before.
- [x] Persistent local code-signing certificate ("Kopia Local Signing", self-signed,
      Code Signing EKU, trusted for codeSign in the login keychain) now used instead of
      ad-hoc signing (`--sign -`). Verified: CDHash is identical across repeated
      `make install-server` runs now, where it previously changed on every single rebuild.
      This is the actual, researched root cause fix for the repeated Full Disk Access
      revocations tonight -- not a guess, confirmed via multiple independent reports of the
      same issue in other projects.
      Fully confirmed working, including the case that was unverified when first deployed:
      after one remove-and-re-add of the FDA grant (a stale stored code-requirement needed
      that, not just a toggle) and a relaunch, the 138/139 "operation not permitted"
      errors (AddressBook, CallHistoryDB, CloudDocs, FaceTime, Calendars, com.apple.TCC,
      etc.) are gone -- confirmed numFailed=0 on a snapshot that ran after a real
      code-change rebuild (the wake-grace-preference change), not just a no-op rebuild.
      That was the actual open question; it's answered. Grants now survive real rebuilds.

## Layout (since 2026-10-24)
One top-level folder per project. Work from `~/Projects/kopia`.

```
~/Projects/kopia/
  context.md   link to setup/context.md
  setup/       our own git repo (main): docs, bin/deploy-server.sh, launchd/, tools/
  server/      Kopia Go source, upstream clone, branch custom (v0.23.1)
  gui/         web UI source, upstream clone, branch custom
  gui-build/   compiled UI embedded by the Go build; deploy fills it; not committed
  build/       kopia-custom, the compiled server; not committed
  local.work   Go workspace: use ./server, replace htmluibuild => ./gui-build (copy in setup/tools/)
```

Old name -> new name: `~/Projects/kopia-src/kopia` -> `server`, `kopia-src/htmlui` -> `gui`, `kopia-src/htmluibuild` -> `gui-build`, `kopia-src/kopia-custom` -> `build/kopia-custom`, `~/Projects/backup-setup` -> `kopia/setup`. `~/backup.md` links to `setup/backup.md`. Nothing outside these folders refers to the old paths (the LaunchAgent runs the installed app in `~/Applications`).

- `deploy-server.sh` takes `KOPIA_HOME` (default `~/Projects/kopia`; it was `KOPIA_SRC`). It no longer calls `gui/push_local.sh`, which hardcodes `../htmluibuild`: it copies `gui/build` into `gui-build/build` itself. The fork is not edited for this.
- Claude Code keeps memory and history per working directory, so a session started in `~/Projects/kopia/setup` (or `~/Projects/kopia`) does not see the old ones. This file is the handover.
- Go module paths (`github.com/kopia/kopia`) and the git remotes (upstream) did not change; only directories moved.

### Move log (2026-10-24)
Plan: create `kopia/`, move the five items, rewrite `local.work`, `deploy-server.sh`, `create-signing-cert.sh`, `context.md`, `backup.md`, repoint `~/backup.md`, run tests, dry-run the deploy. Done in that order. Results:
- UI tests: 82 files, 886 tests pass. Go: `internal/server`, `exclusion`, `notifyhub`, `taskstore`, `ignoreerr` pass. Two intermittent test flakes seen, not caused by the move (source unchanged, `server` and `gui` clean in git): `notifyhub` `TestRecoveryGoesOnlyWhereFailuresGo` failed once when run in parallel with other packages and passed 30 of 30 alone; vitest reported 2 unhandled errors from `IgnoredErrors.jsx` in 2 of 4 full runs (all tests still pass).
- Build check from the new paths: `npm run build` into `gui-build/build`, `go build` to `build/kopia-custom` (same size as before, 78,240,082 bytes). `deploy-server.sh --test --dry-run` prints the right paths.
- A real deploy from the new paths ran fine later the same day (UI bundle served again).
- **Verification built and deployed 2026-10-24** (server `custom`: engine `internal/server/snapshot_verify.go`, runner `snapshot_verify_run.go`, API `api_snapshot_verify.go`, store `internal/taskstore/verifications.go`; UI `ui/Verification.jsx`, `verification.js`, History page, Backup health tab). History page: **Verified** column and **Verify** button (added data / sample / every file); the daily sample check no longer stops at 5 errors and lists every failing path (first 200 on the check, all via "Show all"); setting **Read back the data each snapshot adds** (off by default, enable it in Preferences → Backup health) plus health check "Data added by recent snapshots reads back". Details in `backup.md` → Reading snapshots back. **Open question:** the 5 errors from the 02:34 daily check (pack length mismatches in `/Applications` and `~/.npm`, right after SFTP reconnects) are unexplained; run a full check and look. The NAS connection freezes for 16-66 min at times (see that log). Not yet tried live by the user.
- **Built and deployed 2026-10-24:** the failed-files dialog disables Ignore and Exclude for paths the rules already exclude and shows "Excluded by <pattern>" (on the group when every file in it is covered). It asks `POST /api/v1/exclusions/covered` ({source, paths}) which uses the net rules (global plus source) and the same matcher as the snapshot, checking each folder level down the path. A failed lookup leaves the buttons active. Not yet looked at by the user. Server commit 7072449, UI commit d09b38f (both on `custom`, local).

## Health check vs. snapshots page (2026-10-25)
Trigger: repeated "Backup health check (problem found)" tasks saying "verification failed: encountered 5 errors", with no way to dig in.
- **Cause:** one full health check on Oct 24 5:10 AM (older build, kept no file names) failed its "Sample of stored data verifies" step. A full check's result stays in force until the next full check, so every 10-minute quick check re-reported it as a new task and notification. Times on those tasks are the quick run, not the original check. Real cause of the 5 errors unknown (NAS damage, transient SFTP error, or old-build bug); the next full check or a manual Verify will tell.
- **verifier.go:** a re-reported failure now logs when its result is from, the verification ID, the failing files, or a pointer to the full-check task.
- **verifier.go:** the health check's sample now reads each source's newest snapshot separately (`sampleVerifyEach`) and records one verification per snapshot, pass or fail, same as a manual Verify. Before, it recorded nothing on a pass and an unlinked "all sources" record on a failure, so the Verified column never showed it. It samples 1%; only the newest snapshot per source gets a badge. With several failing sources, the check's link goes to the last one's file list.
- **gui SnapshotHistory.jsx:** new **Result** column: green OK, or the clickable "N failed" badge (moved out of the size cell). The Verified column "—" means never verified.
- Not yet seen running: the new log lines and the health-check badges (they appear after the next full check, about daily in the early morning).

## State as of 2026-10-23
- Repo is fresh (created 2026-10-20/21 after Time Machine over SMB failed on a NAS user quota). Snapshots run hourly and succeed; home snapshots have 0 failed items except one macOS-protected file.
- Stored size about 148 GB for 214 GB of content. Compression is already zstd; more aggressive settings judged not worthwhile (see `docs/todo.md` §3).
- Full Disk Access is granted and the app is signed with the self-signed `Kopia Local Signing` certificate (login keychain), so the grant survives rebuilds. Local Network still blips once after each deploy and self-heals in 30 s.
- Custom build features (all documented in `backup.md`): failed-file dialog with Ignore and Exclude actions, 1000 failed files kept per snapshot, repo storage size job, keep-awake, permanent task history with filters, backup health verifier, notifications (destinations grid: This Mac, iMessage, Email via Mail; per-destination failure types, success summaries, repeat period), ignored errors (rules in `ignored-errors.json`, Preferences → Ignored errors), Files tab (List/Restore and Excluded), snapshot frequency on the Snapshots tab, segmented duration and date-picker style inputs.
- Tabs: Snapshots, Files, Policies, Tasks, Repository, Preferences (Appearance, Scheduling, Backup health, Notifications, Ignored errors), About.
- The top tabs are disabled until the repository reports connected; the page now rechecks every 5 s (fixed 2026-10-23: they used to stay disabled until a reload if the page opened while the repo was reconnecting).
- **Built 2026-10-23, deployed, all committed:** snapshot history page shows Logical size, a **New data** column (`GET /api/v1/snapshots/storage-stats`, loaded after the list), a size-jump warning, a summary line and K/M/B counts; Delete Selected is always shown (muted when nothing is ticked); **Compare** two ticked snapshots opens `/snapshots/diff?from=&to=` (`GET /api/v1/snapshots/diff`, `internal/server/api_snapshot_diff.go`) with change checkboxes, path filter, header checkbox selection and **Exclude from backup** (by exact path or by folder name, one policy save via `excludePatternsFromBackup`). Not yet viewed by the user after the last deploy.
- **Home snapshots currently include about 25 GB that the global rules should exclude** (and the Docker image is excluded by a home rule). Cause: the home policy has its own ignore list, which switches off the global list (Kopia does not merge them). Deliberately not repaired by hand; the rules layer will fix it (see `docs/rules-and-ui-rewrite.md`). The three 1.3 TB snapshots were deleted; the newest home snapshot is about 230 GB.
- **Cutover done 2026-10-24: the rebuilt UI is the only UI, at `http://127.0.0.1:51515/`** (no `/next`; old `/next/...` addresses redirect with a 301). The old UI is deleted: `src/App.jsx`, `src/pages`, the old components, forms, CSS and 37 old test files (UI tests are now 46 files, 400 tests). Kept from the old tree because the new UI still uses them: `components/DurationInput`, `SegmentedField`, `WhenField`, `SnapshotFrequency`, `FailureActions`, the `SetupRepository*` wizard, a few `forms/`, `utils/` and `contexts/`. The source folder is still called `htmlui/src/next/`. `index.jsx` imports `NextApp` directly; `isKnownUIRoute` lists `/exclusions` and `/spec`. Still open from the old cutover list: the setup wizard and the shared controls still look old (not restyled), theme list is light and dark only, and nothing has been checked by a person page by page. Pages (as built before the cutover): All pages exist (Snapshots, History, Compare, Browse, Restore, New snapshot, Files, Exclusions, Policies and policy editor, Tasks, Task, Repository, Preferences with five tabs, About). Code: `htmlui/src/next/` (components in `ui/`, pages in `pages/`, rules API in `exclusions.js`), tests in `htmlui/tests/next/`. Server: `kopia/internal/exclusion`, `internal/server/exclusions.go` and `api_exclusions.go` (rules store, compile into policies, drift report, preview). **Next: the user goes through every page, then the remaining items in `docs/rules-and-ui-rewrite.md` (Before cutover, items 1, 2, 4, 5).** The watchdog below stays on hold.
- **Watchdog build** (approved, not started, on hold). Plan: `kopia watchdog` plus LaunchAgent `com.markmalamut.kopia-watchdog` every 30 min; checks the server is alive and the last full check is under 26 h old; skips 90 min after boot or wake; sends through `osascript` to destinations with the `watchdog` failure type, under the same repeat rule and `notification_repeat` table; state in `watchdog-state.json`; then show the type in the Failures dropdown. Details in `docs/notifications-spec.md` (build step 4) and `docs/todo.md`.
- Not done: Pushover/webhook (only if wanted), a real test of Email and iMessage by the user (Messages and Mail permission prompts), "matches" preview for Excluded patterns, quota-vs-repo check, maintenance-overdue check, Verify task log cap, off-site copy, APFS quiesce prototype, compression view on the Repository page (size labels and per-snapshot New data are done, built 2026-10-23, uncommitted).

## NAS connection stalls: cause found 2026-10-24 (was an open issue)
**Cause: the Mac was sleeping, not the NAS or Wi-Fi.** `pmset -g log` shows 15-minute Maintenance Sleep cycles with DarkWakes overnight; the "connection lost" lines in the 02:34 check match the DarkWake times (e.g. 04:30:08). The NAS was idle (Resource Monitor: CPU 0%, about 3 KB/s), Wi-Fi was -46 dBm with 0% ping loss. The keep-awake preference was `never`, and it only wrapped snapshots. **Fixed and deployed 2026-10-24:** snapshots, Verify tasks and the daily deep check all hold `caffeinate -i`; the setting only adds `-s` on AC. Lid closed on battery still sleeps (macOS). The 5 pack-length errors are probably reads that straddled a reconnect; a clean full or sample verify now would confirm. The SSH keepalive below is still worth building. Verified column now shows "Listing stored data · m:ss", a bar and "Verifying N%", and a no-progress hint (see `backup.md`). Compare page has a Size change column.

### Earlier notes on the stall (kept for the keepalive work)
**Symptom.** Reads and writes to the NAS freeze for about 16 minutes at a time, then carry on after "connection lost, will retry" and a reconnect. Seen twice:
- The daily health check at 02:34 took 2 h 36 min instead of about 5 min. Its task log (task `cd`, `task_logs` table) shows the blob listing hung for 66 min, then four more hangs of 958-1460 s, and ended "encountered 5 errors": pack reads that failed right after reconnects ("invalid length X, expected Y") in `/Applications` and `~/.npm`. The count 5 was the old error cap, so there may have been more. Whether any data is actually damaged is **not settled**.
- A 10% verify of the 13:08 home snapshot (started 15:33) stopped advancing for at least 10 min at 1,327,598 files walked, with 19.5 GB read in full and 0 errors. The one SFTP connection showed `ESTABLISHED` with 240 bytes sent and never acknowledged; two minutes later it showed 0 and the task was still running.

**What is known.**
- The NAS (`192.168.0.214`) answers ping (0% loss, about 6 ms) and accepts new SSH connections while the old connection is stalled.
- The Mac reaches it over **Wi-Fi** (`route get` gives `en0`, the Wi-Fi port). Packet loss on Wi-Fi makes TCP back off with longer and longer waits, which fits the roughly 16-minute gaps. A NAS-side session drop (limit, Auto Block, firewall) fits too and has **not** been ruled out. The cause is not proven.
- Kopia's SFTP storage (`repo/blob/sftp/sftp_storage.go`, `createSSHConfig`, `ssh.Dial`) sets no keepalive and no timeout, and the server uses one connection for everything, so hourly snapshots can stall too.
- The Verify counters mean: `files` is every file walked (all of them get the cheap index and pack-length check), `readBytes` is what was read in full (about the sample percent). A 10% sample therefore reaches 100% walked long before it is done reading.

**How to find the cause (not done).**
1. Put the Mac on Ethernet for a day and see whether the stalls stop.
2. Keep a timestamped ping to the NAS running, to compare a stall with packet loss.
3. Look at the DSM Log Center and Security, Auto Block for dropped or blocked SSH sessions around 02:34 and 15:30-16:00 on 2026-10-24.

**Planned fix (approved in principle, not built):**
1. SSH keepalive in our SFTP storage: send a request every 30 s and drop and reconnect the connection when there is no answer within about a minute, so a dead connection costs a minute, not 15. It limits the damage whatever the cause is.
2. A stall hint in the History Verified column: "no progress for N min, waiting on the NAS" when the counters have not moved for a minute.
3. Reword the Verify progress line to `40% walked · reading 10% of files` and add what has been read (`read 25,310 files (9.8 GB)`); the server already has those counters (`readFiles`, `readBytes`).
4. The option to set a verify after snapshot has been removed for some reason even though one source currently enforces 'verify new data'.  The other option was to verify randomly x% of files.  A radio button was used to select between these 2. 

**Built and committed but NOT deployed** (deploying restarts the server and kills a running verify): the progress bar in the Verified column (files walked out of the snapshot's file count; server commit `fb40b6e` adds `total` to the running verification, UI commit `76cdf62`) and polling every 2 s while the History page is open. Deploy with `setup/bin/deploy-server.sh` once no Verify is running (check Tasks).

**Looking at a running verify without a browser** (no password in the output): fetch `/` with `-u` and a cookie jar to get the CSRF token from the `kopia-csrf-token` meta tag, then `POST /api/v1/snapshots/verifications` with `{"snapshotIds":[]}`, the cookie and the `X-Kopia-Csrf-Token` header; the `running` entries have `total`, `files`, `readBytes`, `errors`. Print only the fields. **Never use `curl -w %{redirect_url}` or print any URL after `-u`**: curl puts the login in it. That is how the server password reached the session output on 2026-10-24 (second time; the first was 2026-10-23). It works only on localhost, but it should be changed (it is in `~/.config/kopia-server/credentials` and the LaunchAgent plist).

## Design in progress
`docs/rules-and-ui-rewrite.md` (2026-10-23): a two-set rules model (global and per-source) compiled into Kopia's policies, and a full rebuild of the UI beside the old one with a single cutover. Read it before touching rules or UI pages; open questions are listed at its end.

## Decisions made on 2026-10-23
- Rules: two sets (global, per source), compiled into Kopia's policies by our own layer; Kopia's code is not changed. Source roots only, any-depth patterns such as `node_modules/`.
- UI: rebuilt completely; cut over to `/` on 2026-10-24 and the old UI deleted.
- Deleting snapshots and policy edits are done only after the user says yes in that session.

## Decisions already made
- SFTP, not SMB (SMB stalled and produced pack-write errors).
- One scheduler only: Kopia's global policy interval (1 h). KopiaUI.app is uninstalled; do not reinstall it.
- Settings live in `ui-preferences.json`, history data lives in SQLite; kept separate on purpose.
- No re-init is needed to change compression; the policy applies to new data only.
- Nothing is pushed to any remote; all work is committed locally on the `custom` branches.

## Working rules
- The server uses session cookies plus a CSRF token, so `curl -u` against `/api` fails with 401; use the headless Chrome tool or the CLI. Do not guess credentials (each wrong try is a failed-login log line).
- Do not print or commit secrets (server password, repo password, NAS password). Never put the password in a URL or command that can echo it (the server password leaked into the session output once on 2026-10-23; it only works on localhost, but consider changing it).
- Restarting the server stops a running size calculation or search.
- Ask before changing the live repo (policy changes, maintenance, deleting snapshots). The Exclude action and the Excluded tab edit policies, but only when the user clicks them.

## Working notes (rebuilt UI)
- Look at a page: start headless Chrome (`--remote-debugging-port=9444 --user-data-dir=<temp>`) and use a script that reads the login from `~/.config/kopia-server/credentials` itself. **Never print a page URL or script `src` from that browser: Chrome resolves them with the login in them** (it leaked into the output once on 2026-10-23, so consider changing the server password).
- A new health check must never fail for a state the user chose to leave alone: on 2026-10-23 the first drift check failed and sent three "Backup problem" alerts, then three recovery notices.
- A new UI page needs its route prefix in `isKnownUIRoute` (`internal/server/server.go`) or a direct load gives 404. Never print `curl -w %{redirect_url}` or any URL when the request used `-u`: curl puts the login in it (the server password was printed this way on 2026-10-24; it works only on localhost, but change it).

## Working notes
- UI tests: `cd ~/Projects/kopia/gui && npx vitest run`; Go: `cd ~/Projects/kopia/server && GOWORK=$HOME/Projects/kopia/local.work go test ./internal/server ./internal/notifyhub ./internal/taskstore ./internal/ignoreerr`. Node is `~/.nvm/versions/node/v24.18.0/bin`.
- **Page layout comes from shared components and `next.css`, never from per-page classes** (enforced by `gui/tests/next/layout.test.js`: no Bootstrap spacing/flex utilities in `className`, no Row/Col/Table/Nav imports outside `ui/`, no inline margins). `<Page>` owns the vertical rhythm (one `gap` between everything, set on `.nx-page`). Rows of controls use `.nx-row`/`.nx-inline`, `.nx-end` pushes right. Wrappers inside a page use `.nx-stack`, two panels side by side use `.nx-columns`, a small line with a control uses `.nx-meta`. Tables inside a `flush` Panel share its border. Buttons and controls are normal size on a page and in a panel body, small inside `.nx-toolbar`, `.nx-table`, `.nx-table-foot`, `.nx-panel-head`, `.nx-notice`, `.nx-meta` and `.nx-small` (CSS decides; `size="sm"` does not). Sub-tabs use `TabNav` (same look as the top bar). Toolbar groups are boxed only when they have a label; button-only groups are plain. `DataTable` measures its column widths when data (re)loads and then holds them (no jumping while paging/sorting), and puts its pager at the end of the page's `Toolbar` (no line of its own; a bar above the grid only when the page has no toolbar). Dates in cells use `DateTimeText` (never `toLocaleDateString`). Check changes with `tools/screenshot-all.mjs` (headless Chrome, one batch of pages at a time; restart Chrome if it hangs).
- **Navigation is breadcrumbs, and a breadcrumb is the path taken.** Every page passes `trail` (its own default place; last item without `to` is the page itself) and, if its title is not a good crumb, `crumb` to `<Page>`. A link that goes deeper into a page with breadcrumbs must be a `FromLink` (`ui/FromLink`) (guarded by `routes.test.js` for tasks and policies; also used for Files results, Browse → Restore, and the task links in dialogs): the page it opens then shows the trail of the page it came from, then itself (e.g. Sources › /path › snapshot date › Details). No "Back" links. Pages inside a snapshot build the trail with `browseTrail` in `browse.js`. **No explanatory subtitles or help text** unless the title and label cannot say it (user, 2026-10-26: the UI was too verbose).
- **Buttons act, links navigate.** Anything that starts, changes or deletes something is a `Button`; anything that only goes to another page or address is a `Link`. Stated 2026-10-26 (health banner: "Check to clear" button runs the full check, "Details" link opens the Repository page). The rest of the UI has not been audited against this.
- The app CSS styles only solid button variants (`outline-*` and `btn-link` render blank): use `primary`, `secondary`, `danger`.
- Every new UI page needs its prefix in `isKnownUIRoute` (`internal/server/server.go`) or a direct load gives 404; `TestEveryUIPageIsAKnownRoute` checks the list.
- Check a UI change with headless Chrome: `tools/screenshot-page.mjs` (wait about 20 s after a deploy: the repo takes about 10 s to reconnect).
- Prettier on whole test directories reformats unrelated files; revert them with `git checkout`.
- **Ignore rules do not inherit.** Kopia uses the ignore list of the most specific policy that has one and ignores the parents' lists (`mergeStringList` in `snapshot/policy/policy_merge.go`). A source policy with even one rule (e.g. from the Exclude action) switches off every global rule for that source. Found 2026-10-23: the home source got its own list (`milo.db-wal`) between the 14:01 and 15:00 snapshots, so the 15 global rules (`node_modules/`, `Library/Caches/`, `.Trash/`, Docker ...) stopped applying and the snapshot grew by about 25 GB (plus Docker.raw). The Files → Excluded tab shows global rules as "Everything", which hides this. Fix not built yet: seed a new source list with the inherited rules, and show per-source effective rules.
- **Names (user, 2026-10-26):** the main page and its breadcrumb root are **Sources** (Kopia's term for a backed-up folder; the URL stays `/snapshots`); adding one is **New source**; History's breadcrumb is `Sources › <path>` (no "History" heading). Duplicate snapshots (same contents as the one before) are hidden by default; the **Show duplicate snapshots (N)** box appears only when N > 0.
- **Snapshots and tasks link both ways:** any way into a snapshot (History, a successful snapshot task in Tasks via `/snapshots/of-task/:tid`) lands on the snapshot browser; its facts row ends with **Details**, which opens the task that made it (`GET /api/v1/snapshots/task?snapshotId=`, from `tasks.snapshot_id`; snapshots saved before the ID fix have none). The task page links back with **View snapshot**.
- **One place per concept (audit 2026-10-26; guarded where a test can):** failed-minus-ignored is `ignoreerr.Store.Covered` (server; used by lists, task views, health check, reports, Browse); overdue is `freshnessLimit` + `sourceOverdue` (server sends `overdue`); `user@host:/path` is read with `snapshot.ParseSourceInfo` (server) and written by `ownerName`/`sourceString` (UI); task ids come from the server (`taskId`), never formatted in the UI; snapshot order is `newestFirst` and "open a snapshot by id" is `loadSnapshotBrowse`; counts and dates only via `format.js`; text filters `includesText`, clipboard `copyText`; task states `TaskStatus`; the failed-files dialog is only `next/ui/FailedFiles.jsx` (grouping in `next/failures.js`). The old UI's dead copies (`components/FailureActions`, the old dialog in `utils/uiutil`, `taskStatusSymbol`, unused `formatutils`/`ignoredErrors` helpers) were deleted: do not bring them back. `taskDescription` still parses the description text of old tasks (history before the `source` column) on purpose.


### New features
- [x] (built and deployed 2026-11-16) The Policy/Schedule/Snapshot tab was reorganized: "When" and the separate "Manual snapshots only" checkbox became one **Automatic** off/interval/time-of-day radio (closing the "why doesn't When have 3 options" question above), and a new **Auto-verify** row (off/new data/% of files) re-adds the "verify after each snapshot" auto-run option that had been removed -- now a real per-source `SchedulingPolicy.AfterSnapshotVerify`/`AfterSnapshotVerifyPercent` field (inherits down the policy tree like everything else on this page), not the old single server-wide `UIPreferences.VerifyNewData` switch, which is gone along with its Settings-page control. `verifyNewData` (`internal/server/snapshot_verify_run.go`) now reads each source's own effective policy. Order: Automatic, Run missed, Auto-verify, Cron expressions, Next snapshots. Server commit `e59f44fc`, UI commit `1d4bb5c8`.
- [x] (built and deployed 2026-11-15) The Sources main page has a **Verify** button (one per source, on demand) that lets you pick which type of verify to run: newly added data, or a random percentage of files. No new mechanism: it reuses the already-common code as-is -- `VerifyDialog`/`VerifyModePicker` (`gui/src/next/ui/Verification.jsx`) and `verifySnapshots(snapshotIds, mode, percent)` (`gui/src/next/verification.js`), the same pieces the History page's own Verify button already used, confirming the hunch that this plumbing still existed even though the Policy-page option (next bullet) was removed. Verifies the source's latest snapshot. UI commit `1522375`.

## Exclusions vs Ignored errors: design, not yet built (2026-11-14)
Trigger: why are they on different pages when FailedFiles.jsx already offers both, side by side, for the
same failed path (Ignore / Exclude buttons on every group and every file)? Evaluated whether to merge them
outright into one rule type: **no** -- they're genuinely different mechanisms, not two views of one thing.
Exclusion writes into Kopia's real policies (changes what gets backed up; gitignore-style patterns,
global/per-source, net-rules + preview + drift/reconcile against real policy state). Ignored error is
GUI-only (changes nothing about backup content, only whether an occurred failure counts/alerts; literal
path+scope(file/folder)+kind, with auto-expiry forever/30d/90d, never touches policies). A wildcard pattern
like `*.tmp` has no single file an ignore rule could target, so they're not a clean 1:1 swap in general --
only the common case (one concrete failed path) is. Forcing one generic CRUD table across both would either
lose Exclusions' policy/reconcile machinery or over-complicate Ignored Errors' simple model.

**Revised same day, user feedback: don't mind two mechanisms underneath, want one simple mental model on
top; validate invalid combinations at CRUD time instead of hiding them upfront (tab/button gating).** Backend
stays two stores/mechanisms (below), but the UI shows **one list, one rule concept, one add/edit form**:

- **One table**, not tabs-per-kind: every row is "a rule about a path," with a **Kind** column/badge
  (Exclude vs Ignore) alongside Pattern/Path, Applies to, Added, Expires (blank for Exclude rows). Rows from
  both stores merge client-side into one `loadAllRules()`-style list, sorted/filtered together. This also
  turns out to be natural, not forced: both stores already share the same "applies to: a source, or empty
  for everything" concept (`exclusion.Rule.Source`, `ignoreerr.Rule.Source` -- same meaning, same empty-string
  convention), so Global/Source-specific stays a real, shared split across both kinds, just not a tab anymore
  -- a filter/column instead.
- **One add/edit form** with a Kind toggle (Exclude / Ignore) at the top. Picking a kind swaps the rest of
  the fields (pattern text box for Exclude; path + scope + error kind + expiry for Ignore) -- same idea as
  any "type picker that changes the rest of the form" UI. Editing an existing rule and flipping its Kind is
  the same form, same flow: no separate "Switch" button/dialog pair to build or explain.
- **Validate on save, not on render.** No a priori hiding of options by pattern shape. Attempting to save an
  Ignore-kind rule with a wildcard pattern (`*.tmp`) fails inline right there ("needs one exact path, this
  pattern matches more than one") -- same place any other validation error would show on this form, not a
  disabled button elsewhere the user has to go find an explanation for. A kind flip that validates saves as
  remove-from-old-store + add-to-new-store under the hood (still two stores, one user-visible Save click;
  report the old-is-removed/new-wasn't-created half-failure the same way `applyError` is already reported
  elsewhere in Exclusions).
- **Net rules, widened**: the existing "what applies to source X" tab is Exclusions-only today (pattern
  rules only). Natural to widen it to show both kinds' net effect for a chosen source together, since that's
  the actual question a user has ("what's special about this source") -- not "what exclusion patterns does
  it have" specifically.
- Nav: still one top-level page replacing both Exclusions and Preferences -> Ignored errors; name still open
  ("Exceptions"? "Problem files"?).

Not changing: the two backend stores, schemas, JSON files, validation rules, policy semantics underneath.
Exclusion still reconciles into Kopia's real policies; Ignored error still never touches them. The user
never needs to know this; the unified list/form is the facade.

Rough scope: backend -- `Update` on both stores + PUT handlers (as before), **plus** validation lives in one
shared place the form calls before choosing which store to hit (e.g. a `canRepresent(kind, fields)` check
surfaced through the API error path, not duplicated client-side-only). Frontend -- replace
`pages/Exclusions.jsx`'s per-kind tabs with one merged list + one kind-toggle form (new, replaces `AddRule`/
`RulesTable` plus `IgnoreDialog`/`ExcludeDialog` from `ui/FailedFiles.jsx`, which still trigger the same
underlying add calls from the failed-files context), widen Net rules, trim
`preferences/Preferences.jsx`'s Ignored Errors tab, retarget `FailedFiles.jsx`'s "Manage ignored errors" link.
