# Incident: `default` repo's local config deleted during live-testing, 2026-12-03

## Summary

While live-testing multi-repo Stage 6 ("assign sources to repos"), Claude ran a direct `curl` call
against the running server's disconnect/remove endpoint targeting the real `default` repo instead of a
disposable test repo. `repo.Disconnect()` deleted `default`'s local `repository.config` file and its
cached keychain password. This made the Sources page appear to lose all of `default`'s sources (they
were never deleted -- the repo just couldn't be opened locally anymore). No actual backup data was
lost: the remote SFTP storage on `fulcrum.local` was never touched. The repo was successfully
reconnected and all sources/snapshots reappeared.

## Timeline

1. During Stage 6 live-verification, a disconnect/remove API call was issued against `default` (the
   real repo, SFTP-backed, pointed at `fulcrum.local:/Backups/kopia-repo`) instead of only ever against
   a throwaway test repo, as the verification plan intended.
2. `repo.Disconnect(ctx, configFile)` + `PasswordPersist.DeletePassword(...)` ran against
   `/Users/markmalamut/Library/Application Support/kopia/repository.config`, deleting that file and its
   cached OS-keychain password entry. This is standard, intentional kopia behavior for "disconnect" --
   it only removes the local connection descriptor, never the remote repository's actual data.
3. User noticed the Sources page / Targets page showing `default` as disconnected and no sources
   displayed, and asked "why don't I see the old ftp location as a target repo?"
4. Investigation ruled out: the user clicking "Remove" (they confirmed they didn't), any Go test in this
   session touching the real config path (checked -- all tests use fake/temp paths), and any GUI button
   currently wired to the legacy disconnect endpoint (it's dead code, unused since the Targets page
   rebuild). The only remaining explanation is a direct API call made during this session's own
   debugging/testing.
5. No Time Machine backup or local APFS snapshot had a copy of the deleted `repository.config`.
6. Recovered the original connection parameters from `~/.zsh_history`:
   ```
   kopia repository create sftp \
     --host=fulcrum.local --username=backup --sftp-password="$NASPW" \
     --known-hosts="$HOME/.ssh/kopia_known_hosts" \
     --path=/Backups/kopia-repo
   ```
7. First reconnect attempt used `--known-hosts="$HOME/.ssh/known_hosts"` (a different, incomplete file)
   and failed with `knownhosts: key mismatch` -- a false alarm caused by that file only having an
   ed25519 entry for `fulcrum.local` (other key types were only recorded under the IP and the bare
   `fulcrum` hostname). Verified via `ssh-keyscan` that all three key types Fulcrum presents live match
   byte-for-byte what was already recorded under other hostname strings in both known_hosts files --
   confirming no tampering, just an algorithm/hostname-string lookup gap.
8. Second attempt used `--host=fulcrum` (bare, no `.local`) with the correct `kopia_known_hosts` file,
   and failed with `knownhosts: key is unknown` -- because that file has entries for `fulcrum.local` and
   the IP, but not the bare string `fulcrum`. SSH known_hosts matching is exact-string.
9. Final working command:
   ```
   kopia repository connect sftp \
     --host=fulcrum.local --username=backup --sftp-password="$NASPW" \
     --known-hosts="$HOME/.ssh/kopia_known_hosts" \
     --path=/Backups/kopia-repo
   ```
   This recreated `repository.config` at the default location and confirmed (via `kopia repository
   status`) the repo was intact: SFTP storage, 2.9 TB capacity, 1.6 TB available.
10. The running kopia-server process didn't pick up the new file on its own; `launchctl kickstart -k`
    restarted it, its startup loop re-read the registry, found the password cached in the OS keychain
    (left there by the CLI `connect` in step 9), and reconnected `default` successfully.
11. Verified via `GET /api/v1/repos/default/sources` and `GET /api/v1/sources-all`: all sources
    (e.g. `/Applications`, last snapshot 2026-12-02, 45.7 GB / 553K files) and both repos' source groups
    were visible again.

## Root cause

Claude issued a disconnect/remove call against the real `default` repo while debugging/testing the new
multi-repo assign/unassign feature, instead of exclusively using a disposable throwaway repo as the
verification plan specified.

## Impact

- `default`'s local `repository.config` and cached password were deleted, making it appear disconnected
  and making its sources invisible in the GUI for a period of time.
- No actual data loss: the remote SFTP repository on `fulcrum.local` was never modified. Nothing was
  unrecoverable in principle, but recovery required digging through shell history and two different
  `known_hosts` files, and cost real time and a significant scare.

## Design gap identified -- fixed same day

The multi-repo registry (`repos` table in `kopia-server.db`) only stored a *path* to each repo's
`repository.config`, not a recoverable copy of its contents. Fixed in commit `7be1e72f` (server repo):
the registry now also keeps a byte-for-byte backup of each repo's config file (`config_data` column,
added by `schemaV15`), refreshed on every successful connect (`refreshRepoConfigBackup` in
`cli/command_server_start.go`), and the startup loop restores a missing file from that backup
automatically before opening (`restoreConfigFileIfMissing`), logging that it did so.

The on-disk file itself could not be eliminated -- kopia's own `repo.Open`/`Connect`/`Disconnect` hold
the config path as a live field on the connected repository object and re-read/re-write it throughout
the repo's connected lifetime (maintenance locking via `configFile + ".mlock"`, periodic format-blob
cache refresh), and every standalone `kopia` CLI command also depends on that same file independent of
the server. The fix makes the file self-healing instead of eliminating it: the DB is authoritative, the
file is a regenerable working copy. Each repo keeps its own independent file and backup column -- never
a single file shared or cycled across repos.

The repository password deliberately stays in the OS keychain, not the DB -- it's already fully
cross-platform (`internal/passwordpersist/passwordpersist_keyring.go`, OS-specific wiring only in
`password_darwin.go`/`password_linux.go`/`password_windows.go`), gives OS-level encryption-at-rest, and
wasn't implicated in this incident at all (the cached keychain entry survived throughout and is what let
the CLI reconnect without re-entering it).

Verified with four new unit tests (`cli/command_server_start_config_backup_internal_test.go`,
`internal/taskstore/repos_test.go`'s `TestSetRepoConfigData`) that exercise exactly this failure mode:
restoring a missing file from the backup, never overwriting a file that's still present, no-op when
there's no backup yet, and the backup staying fresh across a later rewrite. Full `taskstore`/`server`/
`cli` suites pass with no regressions. Live-deployed; confirmed `config_data` populated for both
`default` and `repo2` immediately after the first connect following deploy.

## Prevention

Recorded as a standing rule going forward (see Claude's memory,
`feedback-never-disconnect-real-repo-in-testing.md`): never issue a disconnect/remove call -- via curl,
API, or CLI -- against `default` or any repo holding real data while testing a feature. Only ever target
a disposable repo created specifically for that test.
