// Package taskstore keeps a permanent record of server tasks (snapshots, maintenance, restores, ...),
// their logs, the files that failed in each snapshot, and the size of the repository over time,
// in a SQLite database that can also be examined with the sqlite3 command line tool.
package taskstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pkg/errors"
	_ "modernc.org/sqlite" // pure Go SQLite driver

	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/snapshot"
)

const (
	defaultListLimit = 50
	maxListLimit     = 1000

	interruptedMessage = "interrupted: the server stopped while this task was running"
)

// Store is the server's two local SQLite databases: configDB for rarely-changing, user-authored state
// (the repo registry, source assignments, retired-source guards, UI preferences), and opsDB for
// everything the server itself writes continuously while running (task history, verification results,
// notification log, storage-usage history, cached source status). Splitting them means a task-writing
// burst can never contend with, grow, or risk the one file that must always stay simple and trustworthy:
// what repos and sources exist.
type Store struct {
	configDB   *sql.DB
	opsDB      *sql.DB
	configPath string
	opsPath    string
}

func openSQLite(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, errors.Wrap(err, "unable to create directory")
	}

	dsn := "file:" + path +
		"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errors.Wrap(err, "unable to open database")
	}

	// WAL lets readers run while one writer writes; a few connections keep a long backup from blocking writes.
	db.SetMaxOpenConns(4) //nolint:mnd

	return db, nil
}

// Open opens (creating if needed) the config and ops databases at the given paths. If neither exists yet
// but legacyCombinedPath does (the single kopia-server.db file this fork used before the config/ops
// split), its tables are copied into the two new files once and the old file is renamed aside as
// "<legacyCombinedPath>.pre-split-backup" -- never deleted. Pass legacyCombinedPath as "" to skip this
// (e.g. in tests that don't care about upgrading old data). Tasks that were still running when the server
// last stopped are marked as failed (interrupted).
func Open(configPath, opsPath, legacyCombinedPath string) (*Store, error) {
	if shouldMigrateFromLegacy(configPath, opsPath, legacyCombinedPath) {
		if err := migrateFromLegacyCombinedDB(legacyCombinedPath, configPath, opsPath); err != nil {
			return nil, errors.Wrap(err, "unable to split the legacy combined database")
		}
	}

	configDB, err := openSQLite(configPath)
	if err != nil {
		return nil, errors.Wrap(err, "unable to open config database")
	}

	opsDB, err := openSQLite(opsPath)
	if err != nil {
		_ = configDB.Close()

		return nil, errors.Wrap(err, "unable to open operations database")
	}

	s := &Store{configDB: configDB, opsDB: opsDB, configPath: configPath, opsPath: opsPath}

	if err := s.migrate(); err != nil {
		_ = s.Close()

		return nil, err
	}

	if err := s.markInterrupted(); err != nil {
		_ = s.Close()

		return nil, err
	}

	if err := s.backfillVerifyTaskSources(); err != nil {
		_ = s.Close()

		return nil, err
	}

	return s, nil
}

// shouldMigrateFromLegacy reports whether a one-time split of an old combined database into configPath +
// opsPath is needed: both new files are still absent and the legacy file is there to copy from.
func shouldMigrateFromLegacy(configPath, opsPath, legacyCombinedPath string) bool {
	if legacyCombinedPath == "" {
		return false
	}

	if _, err := os.Stat(configPath); err == nil {
		return false
	}

	if _, err := os.Stat(opsPath); err == nil {
		return false
	}

	_, err := os.Stat(legacyCombinedPath)

	return err == nil
}

// legacyConfigTables and legacyOpsTables are the pre-split combined database's own table names, used only
// to copy rows out of it once. Every one of these tables already exists, at this exact name, in any
// kopia-server.db this fork has ever written (schemaV1..schemaV15) -- there's nothing older to handle.
var legacyConfigTables = []string{"repos", "local_state", "retired_sources"} //nolint:gochecknoglobals

var legacyOpsTables = []string{ //nolint:gochecknoglobals
	"tasks", "task_logs", "snapshot_errors", "storage_usage",
	"notification_log", "notification_state", "notification_repeat",
	"snapshot_verifications", "verification_failures", "dismissed_verifications",
}

// migrateFromLegacyCombinedDB creates fresh configPath/opsPath databases, brings each fully up to its own
// current schema, copies the relevant legacy tables into each, and sets legacyPath aside (never deletes
// it) once both copies succeed.
func migrateFromLegacyCombinedDB(legacyPath, configPath, opsPath string) error {
	configDB, err := openSQLite(configPath)
	if err != nil {
		return errors.Wrap(err, "unable to create config database")
	}
	defer configDB.Close() //nolint:errcheck

	if err := runMigrations(configDB, configMigrations); err != nil {
		return err
	}

	opsDB, err := openSQLite(opsPath)
	if err != nil {
		return errors.Wrap(err, "unable to create operations database")
	}
	defer opsDB.Close() //nolint:errcheck

	if err := runMigrations(opsDB, opsMigrations); err != nil {
		return err
	}

	if err := copyLegacyTables(configDB, legacyPath, legacyConfigTables); err != nil {
		return errors.Wrap(err, "unable to copy configuration out of the legacy database")
	}

	if err := copyLegacyTables(opsDB, legacyPath, legacyOpsTables); err != nil {
		return errors.Wrap(err, "unable to copy task history out of the legacy database")
	}

	if err := os.Rename(legacyPath, legacyPath+".pre-split-backup"); err != nil {
		return errors.Wrap(err, "unable to set aside the legacy database")
	}

	// best-effort: these WAL sidecar files are harmless left where they are, but move them out of the way
	// too when present, so nothing on disk still looks like a live database at the old path.
	_ = os.Rename(legacyPath+"-wal", legacyPath+".pre-split-backup-wal")
	_ = os.Rename(legacyPath+"-shm", legacyPath+".pre-split-backup-shm")

	return nil
}

// copyLegacyTables ATTACHes legacyPath to db (already migrated to its own current schema) and copies
// every named table's rows across. Table names come only from the fixed lists above, never from request
// or file input.
func copyLegacyTables(db *sql.DB, legacyPath string, tables []string) error {
	if _, err := db.Exec(`ATTACH DATABASE ? AS legacy`, legacyPath); err != nil {
		return errors.Wrap(err, "unable to attach the legacy database")
	}
	defer db.Exec(`DETACH DATABASE legacy`) //nolint:errcheck,sqlclosecheck

	for _, t := range tables {
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s SELECT * FROM legacy.%s`, t, t)); err != nil { //nolint:gosec
			return errors.Wrapf(err, "unable to copy table %q", t)
		}
	}

	return nil
}

// Close closes both databases.
func (s *Store) Close() error {
	errConfig := s.configDB.Close()
	errOps := s.opsDB.Close()

	if errConfig != nil {
		return errors.Wrap(errConfig, "unable to close config database")
	}

	return errors.Wrap(errOps, "unable to close operations database")
}

// ConfigPath returns the config database's file path.
func (s *Store) ConfigPath() string {
	return s.configPath
}

// OpsPath returns the operations database's file path.
func (s *Store) OpsPath() string {
	return s.opsPath
}

const schemaV1 = `
CREATE TABLE tasks (
	seq          INTEGER PRIMARY KEY,
	kind         TEXT    NOT NULL,
	description  TEXT    NOT NULL,
	status       TEXT    NOT NULL,
	start_time   INTEGER NOT NULL, -- unix nanoseconds, UTC
	end_time     INTEGER,
	error        TEXT    NOT NULL DEFAULT '',
	counters     TEXT    NOT NULL DEFAULT '{}',
	source       TEXT    NOT NULL DEFAULT '',
	snapshot_id  TEXT    NOT NULL DEFAULT '',
	total_size   INTEGER NOT NULL DEFAULT 0,
	total_files  INTEGER NOT NULL DEFAULT 0,
	failed_files INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX tasks_by_start  ON tasks (start_time);
CREATE INDEX tasks_by_status ON tasks (status, seq);
CREATE INDEX tasks_by_kind   ON tasks (kind, seq);

CREATE TABLE task_logs (
	task_seq INTEGER NOT NULL REFERENCES tasks (seq) ON DELETE CASCADE,
	n        INTEGER NOT NULL,
	line     TEXT    NOT NULL,
	PRIMARY KEY (task_seq, n)
) WITHOUT ROWID;

CREATE TABLE snapshot_errors (
	task_seq INTEGER NOT NULL REFERENCES tasks (seq) ON DELETE CASCADE,
	path     TEXT    NOT NULL,
	error    TEXT    NOT NULL
);
CREATE INDEX snapshot_errors_by_task ON snapshot_errors (task_seq);

CREATE TABLE storage_usage (
	computed_at INTEGER PRIMARY KEY, -- unix nanoseconds, UTC
	total_bytes INTEGER NOT NULL,
	blob_count  INTEGER NOT NULL,
	elapsed_ms  INTEGER NOT NULL
);

-- readable times for use from the sqlite3 command line
CREATE VIEW task_history AS
SELECT printf('%x', seq) AS id, kind, status,
       datetime(start_time / 1000000000, 'unixepoch', 'localtime') AS started,
       datetime(end_time / 1000000000, 'unixepoch', 'localtime') AS ended,
       (end_time - start_time) / 1000000000.0 AS seconds,
       description, source, total_files, failed_files, error
FROM tasks;

CREATE VIEW snapshot_error_history AS
SELECT printf('%x', t.seq) AS task, datetime(t.start_time / 1000000000, 'unixepoch', 'localtime') AS started,
       t.source, e.path, e.error
FROM snapshot_errors e JOIN tasks t ON t.seq = e.task_seq;
`

// schemaV2 adds the record of notifications sent.
const schemaV2 = `
CREATE TABLE notification_log (
	seq         INTEGER PRIMARY KEY AUTOINCREMENT,
	sent_at     INTEGER NOT NULL, -- unix nanoseconds, UTC
	destination TEXT    NOT NULL,
	event       TEXT    NOT NULL,
	mode        TEXT    NOT NULL, -- now or roll
	status      TEXT    NOT NULL, -- sent or failed
	attempts    INTEGER NOT NULL,
	error       TEXT    NOT NULL
);
CREATE INDEX notification_log_by_time ON notification_log (sent_at);
`

// schemaV3 adds when each destination last received its periodic summary.
const schemaV3 = `
CREATE TABLE notification_state (
	destination    TEXT PRIMARY KEY,
	last_rollup_at INTEGER NOT NULL -- unix nanoseconds, UTC
);
`

// schemaV4 remembers which failures each destination was told about, and when, so a failure that goes on is
// reported once per period and its end is reported only to those who heard of it.
const schemaV4 = `
CREATE TABLE notification_repeat (
	destination  TEXT    NOT NULL,
	kind         TEXT    NOT NULL, -- failure type
	detail       TEXT    NOT NULL, -- what makes it the same failure again (a source, a problem code)
	last_sent_at INTEGER NOT NULL, -- unix nanoseconds, UTC
	PRIMARY KEY (destination, kind, detail)
);
`

// schemaV5 keeps the result of each read-back verification of a snapshot, with every file that failed.
const schemaV5 = `
CREATE TABLE snapshot_verifications (
	seq          INTEGER PRIMARY KEY AUTOINCREMENT,
	snapshot_id  TEXT    NOT NULL,
	source       TEXT    NOT NULL,
	mode         TEXT    NOT NULL, -- full, sample or new
	percent      REAL    NOT NULL, -- share of the files read back in full
	started_at   INTEGER NOT NULL, -- unix nanoseconds, UTC
	finished_at  INTEGER NOT NULL,
	ok           INTEGER NOT NULL,
	files        INTEGER NOT NULL,
	bytes        INTEGER NOT NULL,
	read_files   INTEGER NOT NULL,
	read_bytes   INTEGER NOT NULL,
	error_count  INTEGER NOT NULL,
	error        TEXT    NOT NULL DEFAULT '',
	task_seq     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX snapshot_verifications_by_snapshot ON snapshot_verifications (snapshot_id, seq);

CREATE TABLE verification_failures (
	verification_seq INTEGER NOT NULL REFERENCES snapshot_verifications (seq) ON DELETE CASCADE,
	path             TEXT    NOT NULL,
	error            TEXT    NOT NULL
);
CREATE INDEX verification_failures_by_verification ON verification_failures (verification_seq);
`

const schemaV6 = `
CREATE TABLE dismissed_verifications (
	verification_seq INTEGER PRIMARY KEY REFERENCES snapshot_verifications (seq) ON DELETE CASCADE
);
`

const schemaV7 = `
ALTER TABLE snapshot_verifications ADD COLUMN cleared_seq INTEGER NOT NULL DEFAULT 0;
`

// schemaV8 tracks reads that didn't happen because of a connection problem or a cancellation, separately from
// reads that actually came back bad -- so a flaky connection never shows up looking like data corruption.
const schemaV8 = `
ALTER TABLE snapshot_verifications ADD COLUMN interrupted_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE verification_failures ADD COLUMN interrupted INTEGER NOT NULL DEFAULT 0;
`

// schemaV9 records why a task was canceled, when it wasn't a user clicking Stop -- e.g. the server canceling
// a Snapshot/Verify/Maintenance task itself because the machine looked like it had just woken from sleep.
const schemaV9 = `
ALTER TABLE tasks ADD COLUMN cancel_reason TEXT NOT NULL DEFAULT '';
`

// schemaV10 adds a repo_id column to the three tables that have no other way to tell which connected repo
// a row belongs to: tasks, snapshot_verifications, and storage_usage (see multi-repo-implementation-plan.md's
// Stage 3b notes for why these three and not the other seven -- the rest are FK-scoped to one of these
// three, or are notifyHub's own exclusive tables left for a later stage). Existing rows backfill to
// "default" -- server.LegacyRepoID's literal value, hardcoded here rather than imported to avoid a
// taskstore -> server import cycle; it's the one repo id that has ever written anything before this
// migration. storage_usage's natural key changes from computed_at alone to (repo_id, computed_at), since
// two repos recording at the same instant would otherwise still collide -- SQLite's ALTER TABLE can't
// change a PRIMARY KEY, so that table is rebuilt instead.
const schemaV10 = `
ALTER TABLE tasks ADD COLUMN repo_id TEXT NOT NULL DEFAULT 'default';
ALTER TABLE snapshot_verifications ADD COLUMN repo_id TEXT NOT NULL DEFAULT 'default';

CREATE TABLE storage_usage_new (
	repo_id     TEXT    NOT NULL DEFAULT 'default',
	computed_at INTEGER NOT NULL, -- unix nanoseconds, UTC
	total_bytes INTEGER NOT NULL,
	blob_count  INTEGER NOT NULL,
	elapsed_ms  INTEGER NOT NULL,
	PRIMARY KEY (repo_id, computed_at)
);
INSERT INTO storage_usage_new (repo_id, computed_at, total_bytes, blob_count, elapsed_ms)
	SELECT 'default', computed_at, total_bytes, blob_count, elapsed_ms FROM storage_usage;
DROP TABLE storage_usage;
ALTER TABLE storage_usage_new RENAME TO storage_usage;
`

// schemaV11 tags notification_log with the repo id an event came from, purely so the History page can show
// it -- notification_state/notification_repeat (rollup cadence and repeat-suppression) are deliberately left
// alone: the user chose to keep the digest and repeat-suppression window shared across every connected
// repo, not split per repo (see multi-repo-implementation-plan.md's Stage 3c notes).
const schemaV11 = `
ALTER TABLE notification_log ADD COLUMN repo_id TEXT NOT NULL DEFAULT 'default';
`

// schemaV12 adds the repo registry: which repos the server knows about and where each one's
// repository.config lives. This is what cli/command_server_start.go's startup loop reads instead of a
// single hardcoded --config-file, once a server manages more than one repo (multi-repo Stage 4).
const schemaV12 = `
CREATE TABLE repos (
	id           TEXT PRIMARY KEY,
	display_name TEXT NOT NULL DEFAULT '',
	config_file  TEXT NOT NULL
);
`

// schemaV13 adds a generic key/value table for small, whole-blob local server state -- UI preferences
// today, a natural home for similar small JSON blobs later. One more table in the same db instead of one
// more file with its own independently-computed default path: that sprawl (five separate files, each
// deriving its own default) is exactly what let the "checked, unchanged" test-isolation bug slip through
// a cli test that forgot to redirect one of them.
const schemaV13 = `
CREATE TABLE local_state (
	key   TEXT PRIMARY KEY,
	value BLOB NOT NULL
);
`

// schemaV14 adds the retired-sources guard (multi-repo Stage 6): a (repo, source) pair unassigned with
// "keep snapshots" leaves that source's manifests and policy in place in the repo, so syncSourcesLocked
// would otherwise rediscover and resume scheduling it on the next periodic resync or reconnect. A row
// here means "deliberately unassigned, do not resurrect".
const schemaV14 = `
CREATE TABLE retired_sources (
	repo_id TEXT NOT NULL,
	source  TEXT NOT NULL,
	PRIMARY KEY (repo_id, source)
);
`

// schemaV15 backs up each registered repo's own repository.config bytes in the registry itself: before
// this, config_file only ever stored a path, so a config file lost outside our own control (a stray
// disconnect/remove call, accidental deletion, disk corruption) had no recovery path except the user's
// own memory of their original connect command -- confirmed the hard way in a real incident. config_data
// mirrors that file's bytes, refreshed on every successful connect, so a missing file can be
// regenerated from the registry instead of requiring the repo to be reconnected from scratch.
const schemaV15 = `
ALTER TABLE repos ADD COLUMN config_data BLOB;
`

// schemaV17 adds a per-repo override of how long a Snapshot/Verify/Maintenance task against that repo may
// go with no single storage operation completing before the server cancels it on its own (see
// uitask.Manager.StallTimeout). 0 means "no override" -- storageStallTimeout then falls back to a default
// based on the repo's own storage type, since a cloud object store (S3, B2, GCS, Azure) can legitimately
// stall tens of seconds mid-retry/backoff where a local disk or LAN NAS going that long really is stuck;
// one flat number for every repo was the root cause of a real false-positive cancellation of a healthy S3
// upload (see setup/docs/todo.md).
const schemaV17 = `
ALTER TABLE repos ADD COLUMN stall_timeout_seconds INTEGER NOT NULL DEFAULT 0;
`

// schemaV18 adds policy templates: Global, Source and Target levels storing native Kopia policy fields
// independent of any one concrete source/target -- the policy counterpart of the Global/Source/Target
// buckets internal/rules already keeps for Backup Rules. policy_templates holds one row per (level, key):
// key is "" for Global, a source path for a Source template, or a repo id for a Target template.
// policy_json mirrors the shape a concrete source/target's own native policy is already stored in (see
// snapshot/policy.Policy), so a later generate/propagate step can merge or apply it without translation.
//
// st_policy_field_source records, for one concrete (repo, source) policy, which template (if any) last
// wrote each top-level policy field -- so a later propagate can remove exactly what it previously wrote
// and reapply fresh, without touching a field set by hand. No row for a field means it was never written
// by a template (manual, or never set). Mirrors the Rule.TemplateLevel/TemplateKey fields internal/rules
// now carries for the same purpose on a Backup Rule row.
const schemaV18 = `
CREATE TABLE policy_templates (
	level       TEXT    NOT NULL,
	key         TEXT    NOT NULL DEFAULT '',
	policy_json TEXT    NOT NULL DEFAULT '{}',
	updated_at  INTEGER NOT NULL,
	PRIMARY KEY (level, key)
);

CREATE TABLE st_policy_field_source (
	repo_id        TEXT    NOT NULL,
	source         TEXT    NOT NULL,
	field          TEXT    NOT NULL,
	template_level TEXT    NOT NULL,
	template_key   TEXT    NOT NULL,
	applied_at     INTEGER NOT NULL,
	PRIMARY KEY (repo_id, source, field)
);
`

// schemaV16 adds a cache of each source's own last-known status on each repo it's assigned to (ops
// database: server-computed telemetry, refreshed on every successful read of the live status, not
// user-authored). A repo's live sourceManagers map is the *only* other place that status lives, and it
// exists only while that repo is connected -- so a source whose one assigned repo is unreachable had,
// before this table, no record of its status anywhere. See schemaConfigSources for the separate, more
// fundamental fix: the assignment itself (which repo a source belongs to) is no longer reconstructed live
// at all, it's real config.
// schemaV19 keeps, for each snapshot, how many times a later run found its source unchanged and when
// (ops database). A run that finds nothing new saves nothing, so this is the only record that the check
// happened besides the task itself, and it lives as long as the snapshot it vouches for.
const schemaV19 = `
CREATE TABLE snapshot_checks (
	repo_id       TEXT    NOT NULL,
	source        TEXT    NOT NULL,
	snapshot_id   TEXT    NOT NULL,
	root_id       TEXT    NOT NULL,
	first_checked INTEGER NOT NULL, -- unix nanoseconds, UTC
	last_checked  INTEGER NOT NULL,
	checks        INTEGER NOT NULL,
	PRIMARY KEY (repo_id, source, snapshot_id)
);
`

const schemaV16 = `
CREATE TABLE source_status_cache (
	repo_id     TEXT NOT NULL,
	source      TEXT NOT NULL,
	status_json TEXT NOT NULL,
	updated_at  INTEGER NOT NULL,
	PRIMARY KEY (repo_id, source)
);
`

// schemaConfigSources (config database) adds the sources table: which (repo, source) pairs are actually
// assigned, as a fact recorded independently of whether that repo is currently connected. Before this,
// the only record of an assignment was each connected repo's own live manifest store -- so a source whose
// one assigned repo went unreachable had no record anywhere and vanished from the Sources page entirely,
// and a source assigned to several repos silently lost just the unreachable one from its list with no
// sign it had ever been there. userName/host/path are stored decomposed, not just the "user@host:path"
// string, so a path containing '@' or ':' (a Windows drive letter) can never be misparsed reconstructing it.
const schemaConfigSources = `
CREATE TABLE sources (
	repo_id     TEXT    NOT NULL,
	source      TEXT    NOT NULL,
	user_name   TEXT    NOT NULL,
	host        TEXT    NOT NULL,
	path        TEXT    NOT NULL,
	assigned_at INTEGER NOT NULL,
	PRIMARY KEY (repo_id, source)
);
CREATE INDEX sources_by_source ON sources (source);
`

// schemaConfigKnownSources (config database) adds a record of every source the user has ever created,
// independent of whether it is currently assigned to any repo. Before this, a source's only record was
// its row(s) in the sources table, one per assigned repo -- so unassigning a source's last (or only)
// target deleted its last row and the source vanished from the Sources page entirely, with no way to
// tell "this source has no target right now" apart from "this source was never created". A source can
// legitimately have zero targets (e.g. between removing one target and assigning another, or
// deliberately left unmanaged for a while), so its existence is now recorded here once, at creation, and
// only removed by an explicit delete -- never implicitly by unassigning its last target.
const schemaConfigKnownSources = `
CREATE TABLE known_sources (
	source      TEXT    NOT NULL PRIMARY KEY,
	user_name   TEXT    NOT NULL,
	host        TEXT    NOT NULL,
	path        TEXT    NOT NULL,
	created_at  INTEGER NOT NULL
);
`

// configMigrations and opsMigrations are each applied in order, independently, to their own database --
// see the Store doc comment for which tables belong in which.
var configMigrations = []string{schemaV12, schemaV13, schemaV14, schemaV15, schemaConfigSources, schemaConfigKnownSources, schemaV17, schemaV18} //nolint:gochecknoglobals

var opsMigrations = []string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV16, schemaV19} //nolint:gochecknoglobals

// runMigrations applies list's entries, in order, to db -- starting from whatever PRAGMA user_version
// says is already applied -- and leaves user_version at len(list).
func runMigrations(db *sql.DB, list []string) error {
	var v int

	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return errors.Wrap(err, "unable to read schema version")
	}

	if v > len(list) {
		return errors.Errorf("database was written by a newer version (schema %d, this build understands %d)", v, len(list))
	}

	if v == len(list) {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return errors.Wrap(err, "unable to start schema setup")
	}

	defer tx.Rollback() //nolint:errcheck

	for _, m := range list[v:] {
		if _, err := tx.Exec(m); err != nil {
			return errors.Wrap(err, "unable to update schema")
		}
	}

	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(list))); err != nil {
		return errors.Wrap(err, "unable to set schema version")
	}

	return errors.Wrap(tx.Commit(), "unable to commit schema setup")
}

func (s *Store) migrate() error {
	if err := runMigrations(s.configDB, configMigrations); err != nil {
		return errors.Wrap(err, "unable to update config database")
	}

	return errors.Wrap(runMigrations(s.opsDB, opsMigrations), "unable to update operations database")
}

func (s *Store) markInterrupted() error {
	_, err := s.opsDB.Exec(
		`UPDATE tasks SET status = ?, end_time = ?, error = ? WHERE status IN (?, ?)`,
		string(uitask.StatusFailed), time.Now().UnixNano(), interruptedMessage,
		string(uitask.StatusRunning), string(uitask.StatusCanceling))

	return errors.Wrap(err, "unable to mark interrupted tasks")
}

func seqOf(info uitask.Info) (int, error) {
	seq, ok := uitask.ParseTaskID(info.TaskID)
	if !ok {
		return 0, errors.Errorf("invalid task ID %q", info.TaskID)
	}

	return seq, nil
}

func countersJSON(c map[string]uitask.CounterValue) string {
	if c == nil {
		return "{}"
	}

	b, err := json.Marshal(c)
	if err != nil {
		return "{}"
	}

	return string(b)
}

// TaskStarted implements uitask.HistoryStore.
func (s *Store) TaskStarted(info uitask.Info) error {
	seq, err := seqOf(info)
	if err != nil {
		return err
	}

	_, err = s.opsDB.Exec(
		`INSERT OR REPLACE INTO tasks (seq, repo_id, kind, description, status, start_time, counters) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		seq, info.RepoID, info.Kind, info.Description, string(info.Status), info.StartTime.UnixNano(), countersJSON(info.Counters))

	return errors.Wrap(err, "unable to record task start")
}

// TaskFinished implements uitask.HistoryStore.
func (s *Store) TaskFinished(info uitask.Info, logLines []json.RawMessage) error {
	seq, err := seqOf(info)
	if err != nil {
		return err
	}

	tx, err := s.opsDB.Begin()
	if err != nil {
		return errors.Wrap(err, "unable to record task end")
	}

	defer tx.Rollback() //nolint:errcheck

	var end any
	if info.EndTime != nil {
		end = info.EndTime.UnixNano()
	}

	res, err := tx.Exec(
		`UPDATE tasks SET status = ?, end_time = ?, error = ?, counters = ?, description = ?, cancel_reason = ? WHERE seq = ?`,
		string(info.Status), end, info.ErrorMessage, countersJSON(info.Counters), info.Description, info.CancelReason, seq)
	if err != nil {
		return errors.Wrap(err, "unable to record task end")
	}

	if n, _ := res.RowsAffected(); n == 0 {
		// the start was not recorded (e.g. the history was attached while the task was running)
		if _, err := tx.Exec(
			`INSERT INTO tasks (seq, repo_id, kind, description, status, start_time, end_time, error, counters, cancel_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			seq, info.RepoID, info.Kind, info.Description, string(info.Status), info.StartTime.UnixNano(), end, info.ErrorMessage, countersJSON(info.Counters), info.CancelReason); err != nil {
			return errors.Wrap(err, "unable to record task")
		}
	}

	if _, err := tx.Exec(`DELETE FROM task_logs WHERE task_seq = ?`, seq); err != nil {
		return errors.Wrap(err, "unable to record task log")
	}

	if len(logLines) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO task_logs (task_seq, n, line) VALUES (?, ?, ?)`)
		if err != nil {
			return errors.Wrap(err, "unable to record task log")
		}

		defer stmt.Close() //nolint:errcheck

		for i, l := range logLines {
			if _, err := stmt.Exec(seq, i, string(l)); err != nil {
				return errors.Wrap(err, "unable to record task log")
			}
		}
	}

	return errors.Wrap(tx.Commit(), "unable to record task end")
}

// MaxTaskSeq implements uitask.HistoryStore.
func (s *Store) MaxTaskSeq() (int, error) {
	var n sql.NullInt64

	if err := s.opsDB.QueryRow(`SELECT MAX(seq) FROM tasks`).Scan(&n); err != nil {
		return 0, errors.Wrap(err, "unable to read last task number")
	}

	return int(n.Int64), nil
}

func scanTask(row interface{ Scan(...any) error }) (uitask.Info, error) {
	var (
		seq        int
		start      int64
		end        sql.NullInt64
		counters   string
		info       uitask.Info
		statusText string
	)

	if err := row.Scan(&seq, &info.RepoID, &info.Kind, &info.Description, &statusText, &start, &end, &info.ErrorMessage, &counters, &info.FailedFiles, &info.CancelReason); err != nil {
		return uitask.Info{}, err //nolint:wrapcheck
	}

	info.TaskID = uitask.FormatTaskID(seq)
	info.Status = uitask.Status(statusText)
	info.StartTime = time.Unix(0, start)

	if end.Valid {
		t := time.Unix(0, end.Int64)
		info.EndTime = &t
	}

	info.Counters = map[string]uitask.CounterValue{}
	_ = json.Unmarshal([]byte(counters), &info.Counters)

	return info, nil
}

const taskColumns = `seq, repo_id, kind, description, status, start_time, end_time, error, counters, failed_files, cancel_reason`

// escapeLike escapes a literal value for safe use inside a SQLite LIKE pattern (with ESCAPE '\'), so a
// source path that happens to contain a literal % or _ can't corrupt the match.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ListTasks implements uitask.HistoryStore.
func (s *Store) ListTasks(q uitask.TaskQuery) ([]uitask.Info, int, error) {
	var (
		where []string
		args  []any
	)

	add := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}

	if q.RepoID != "" {
		add("repo_id = ?", q.RepoID)
	}

	if q.Status != "" {
		add("status = ?", q.Status)
	}

	if q.Kind != "" {
		add("kind = ?", q.Kind)
	}

	if !q.From.IsZero() {
		add("start_time >= ?", q.From.UnixNano())
	}

	if !q.To.IsZero() {
		add("start_time <= ?", q.To.UnixNano())
	}

	if q.Text != "" {
		add("(instr(lower(description), lower(?)) > 0 OR instr(lower(error), lower(?)) > 0)", q.Text, q.Text)
	}

	if q.Source != "" {
		// Mirrors uitask.SourceMatches exactly (same two description prefixes), as a SQL predicate instead
		// of a Go string check, so the DB can filter and paginate correctly in one pass instead of a page
		// being filtered down after the fact. A Snapshot's own source is only ever a prefix of its
		// description; a Verify's description only ever names the path, not user@host.
		if si, err := snapshot.ParseSourceInfo(q.Source, "", ""); err == nil && si.Path != "" {
			add("((kind = 'Snapshot' AND description LIKE ? ESCAPE '\\') OR (kind = 'Verify' AND description LIKE ? ESCAPE '\\'))",
				escapeLike(q.Source)+" at %", "Verify snapshot of "+escapeLike(si.Path)+" from %")
		} else {
			// an unparseable filter value can never match a real task -- fail closed, not open
			add("0 = 1")
		}
	}

	filter := ""
	if len(where) > 0 {
		filter = " WHERE " + strings.Join(where, " AND ")
	}

	var total int

	if err := s.opsDB.QueryRow(`SELECT COUNT(*) FROM tasks`+filter, args...).Scan(&total); err != nil {
		return nil, 0, errors.Wrap(err, "unable to count tasks")
	}

	pageWhere := filter
	pageArgs := append([]any(nil), args...)

	if q.BeforeSeq > 0 {
		if pageWhere == "" {
			pageWhere = " WHERE seq < ?"
		} else {
			pageWhere += " AND seq < ?"
		}

		pageArgs = append(pageArgs, q.BeforeSeq)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}

	limit = min(limit, maxListLimit)

	rows, err := s.opsDB.Query(`SELECT `+taskColumns+` FROM tasks`+pageWhere+` ORDER BY seq DESC LIMIT ?`, append(pageArgs, limit)...)
	if err != nil {
		return nil, 0, errors.Wrap(err, "unable to list tasks")
	}

	defer rows.Close() //nolint:errcheck

	var out []uitask.Info

	for rows.Next() {
		info, err := scanTask(rows)
		if err != nil {
			return nil, 0, errors.Wrap(err, "unable to read task")
		}

		out = append(out, info)
	}

	return out, total, errors.Wrap(rows.Err(), "unable to list tasks")
}

// GetTask implements uitask.HistoryStore.
func (s *Store) GetTask(seq int) (uitask.Info, bool, error) {
	info, err := scanTask(s.opsDB.QueryRow(`SELECT `+taskColumns+` FROM tasks WHERE seq = ?`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return uitask.Info{}, false, nil
	}

	if err != nil {
		return uitask.Info{}, false, errors.Wrap(err, "unable to read task")
	}

	return info, true, nil
}

// TaskLogs implements uitask.HistoryStore.
func (s *Store) TaskLogs(seq int) ([]json.RawMessage, error) {
	rows, err := s.opsDB.Query(`SELECT line FROM task_logs WHERE task_seq = ? ORDER BY n`, seq)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read task log")
	}

	defer rows.Close() //nolint:errcheck

	var out []json.RawMessage

	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, errors.Wrap(err, "unable to read task log")
		}

		out = append(out, json.RawMessage(l))
	}

	return out, errors.Wrap(rows.Err(), "unable to read task log")
}

// SnapshotError is a file or directory that could not be backed up.
type SnapshotError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// SnapshotResult is what a snapshot task produced.
type SnapshotResult struct {
	Source      string
	SnapshotID  string
	TotalSize   int64
	TotalFiles  int64
	FailedFiles int64
	Errors      []SnapshotError
}

// RecordSnapshotResult attaches the outcome of a snapshot, including each failed file, to its task.
func (s *Store) RecordSnapshotResult(taskID string, r SnapshotResult) error {
	seq, ok := uitask.ParseTaskID(taskID)
	if !ok {
		return errors.Errorf("invalid task ID %q", taskID)
	}

	tx, err := s.opsDB.Begin()
	if err != nil {
		return errors.Wrap(err, "unable to record snapshot result")
	}

	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.Exec(
		`UPDATE tasks SET source = ?, snapshot_id = ?, total_size = ?, total_files = ?, failed_files = ? WHERE seq = ?`,
		r.Source, r.SnapshotID, r.TotalSize, r.TotalFiles, r.FailedFiles, seq); err != nil {
		return errors.Wrap(err, "unable to record snapshot result")
	}

	if _, err := tx.Exec(`DELETE FROM snapshot_errors WHERE task_seq = ?`, seq); err != nil {
		return errors.Wrap(err, "unable to record snapshot errors")
	}

	if len(r.Errors) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO snapshot_errors (task_seq, path, error) VALUES (?, ?, ?)`)
		if err != nil {
			return errors.Wrap(err, "unable to record snapshot errors")
		}

		defer stmt.Close() //nolint:errcheck

		for _, e := range r.Errors {
			if _, err := stmt.Exec(seq, e.Path, e.Error); err != nil {
				return errors.Wrap(err, "unable to record snapshot errors")
			}
		}
	}

	return errors.Wrap(tx.Commit(), "unable to record snapshot result")
}

// SnapshotErrors returns the files that failed in the given snapshot task.
func (s *Store) SnapshotErrors(taskID string) ([]SnapshotError, error) {
	seq, ok := uitask.ParseTaskID(taskID)
	if !ok {
		return nil, errors.Errorf("invalid task ID %q", taskID)
	}

	rows, err := s.opsDB.Query(`SELECT path, error FROM snapshot_errors WHERE task_seq = ? ORDER BY path`, seq)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read snapshot errors")
	}

	defer rows.Close() //nolint:errcheck

	out := []SnapshotError{}

	for rows.Next() {
		var e SnapshotError
		if err := rows.Scan(&e.Path, &e.Error); err != nil {
			return nil, errors.Wrap(err, "unable to read snapshot errors")
		}

		out = append(out, e)
	}

	return out, errors.Wrap(rows.Err(), "unable to read snapshot errors")
}

// StorageUsage is the size of the repository at one point in time.
type StorageUsage struct {
	// RepoID is the connected-repo id this size was computed for (see server.LegacyRepoID). Part of the
	// table's own primary key alongside ComputedAt -- see schemaV10.
	RepoID     string    `json:"repoId,omitempty"`
	ComputedAt time.Time `json:"computedAt"`
	TotalBytes int64     `json:"totalBytes"`
	BlobCount  int64     `json:"blobCount"`
	ElapsedMS  int64     `json:"elapsedMs"`
}

// RecordStorageUsage keeps the result of a repository size calculation.
func (s *Store) RecordStorageUsage(u StorageUsage) error {
	_, err := s.opsDB.Exec(
		`INSERT OR REPLACE INTO storage_usage (repo_id, computed_at, total_bytes, blob_count, elapsed_ms) VALUES (?, ?, ?, ?, ?)`,
		u.RepoID, u.ComputedAt.UnixNano(), u.TotalBytes, u.BlobCount, u.ElapsedMS)

	return errors.Wrap(err, "unable to record storage usage")
}

// StorageUsageHistory returns one repo's recorded sizes, newest first.
func (s *Store) StorageUsageHistory(repoID string, limit int) ([]StorageUsage, error) {
	if limit <= 0 {
		limit = defaultListLimit
	}

	rows, err := s.opsDB.Query(
		`SELECT repo_id, computed_at, total_bytes, blob_count, elapsed_ms FROM storage_usage WHERE repo_id = ? ORDER BY computed_at DESC LIMIT ?`,
		repoID, limit)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read storage usage history")
	}

	defer rows.Close() //nolint:errcheck

	out := []StorageUsage{}

	for rows.Next() {
		var (
			u  StorageUsage
			at int64
		)

		if err := rows.Scan(&u.RepoID, &at, &u.TotalBytes, &u.BlobCount, &u.ElapsedMS); err != nil {
			return nil, errors.Wrap(err, "unable to read storage usage history")
		}

		u.ComputedAt = time.Unix(0, at)
		out = append(out, u)
	}

	return out, errors.Wrap(rows.Err(), "unable to read storage usage history")
}

// Prune deletes finished tasks (with their logs and snapshot errors) that started before the cutoff
// and returns how many were deleted.
func (s *Store) Prune(cutoff time.Time) (int64, error) {
	res, err := s.opsDB.Exec(`DELETE FROM tasks WHERE start_time < ? AND status NOT IN (?, ?)`,
		cutoff.UnixNano(), string(uitask.StatusRunning), string(uitask.StatusCanceling))
	if err != nil {
		return 0, errors.Wrap(err, "unable to prune task history")
	}

	n, _ := res.RowsAffected()

	return n, nil
}

// BackupTo writes a consistent copy of the operations database to the given file (replacing it). The copy
// is a normal SQLite database, safe to include in a file backup even while this one is being written.
func (s *Store) BackupTo(ctx context.Context, dest string) error {
	return backupDBTo(ctx, s.opsDB, dest, "task history")
}

// BackupConfigTo is BackupTo's counterpart for the config database -- the repo registry and source
// assignments change far less often, but losing them is worse, so they get the same VACUUM INTO backup.
func (s *Store) BackupConfigTo(ctx context.Context, dest string) error {
	return backupDBTo(ctx, s.configDB, dest, "config")
}

func backupDBTo(ctx context.Context, db *sql.DB, dest, what string) error {
	tmp := dest + ".tmp"

	_ = os.Remove(tmp)

	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return errors.Wrapf(err, "unable to back up %s", what)
	}

	return errors.Wrapf(os.Rename(tmp, dest), "unable to back up %s", what)
}

// Kinds returns the distinct kinds of tasks recorded (Snapshot, Maintenance, ...), for filtering.
func (s *Store) Kinds() ([]string, error) {
	rows, err := s.opsDB.Query(`SELECT DISTINCT kind FROM tasks ORDER BY kind`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read task kinds")
	}

	defer rows.Close() //nolint:errcheck

	out := []string{}

	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, errors.Wrap(err, "unable to read task kinds")
		}

		out = append(out, k)
	}

	return out, errors.Wrap(rows.Err(), "unable to read task kinds")
}

// SnapshotSource returns the source (user@host:/path) a snapshot task ran for.
func (s *Store) SnapshotSource(taskID string) (string, error) {
	seq, ok := uitask.ParseTaskID(taskID)
	if !ok {
		return "", errors.Errorf("invalid task ID %q", taskID)
	}

	var src string

	err := s.opsDB.QueryRow(`SELECT source FROM tasks WHERE seq = ?`, seq).Scan(&src)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	return src, errors.Wrap(err, "unable to read the task source")
}

// SnapshotIDOf returns the ID of the snapshot a snapshot task made, or "" when it made none or predates the record.
func (s *Store) SnapshotIDOf(taskID string) (string, error) {
	seq, ok := uitask.ParseTaskID(taskID)
	if !ok {
		return "", errors.Errorf("invalid task ID %q", taskID)
	}

	var id string

	err := s.opsDB.QueryRow(`SELECT snapshot_id FROM tasks WHERE seq = ?`, seq).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	return id, errors.Wrap(err, "unable to read the task snapshot")
}

// TaskOfSnapshot returns the ID of the snapshot task that made the snapshot, or "" when none is on record.
func (s *Store) TaskOfSnapshot(snapshotID string) (string, error) {
	if snapshotID == "" {
		return "", nil
	}

	var seq int

	err := s.opsDB.QueryRow(
		`SELECT seq FROM tasks WHERE snapshot_id = ? AND kind = 'Snapshot' ORDER BY seq DESC LIMIT 1`, snapshotID).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", errors.Wrap(err, "unable to find the task of the snapshot")
	}

	return uitask.FormatTaskID(seq), nil
}

// TaskFailure is the most recent Snapshot task against one (repo, source) that did not succeed. It needs no
// dismiss/clear state of its own: the moment a later attempt against the same (repo, source) succeeds, that
// later task becomes the newest one and this stops being returned at all.
//
// Snapshot only, not Verify: a Verify task's own tasks row never gets its source column populated (that's
// only ever set by RecordSnapshotResult) -- Verify's per-source outcome lives in snapshot_verifications
// instead (see RecordVerification), a separate thing to surface, not added here.
type TaskFailure struct {
	RepoID  string
	Source  string
	Kind    string // always "Snapshot" today; see doc comment
	Status  string // "FAILED" or "CANCELED"
	Error   string
	EndTime time.Time
}

// RecentTaskFailures returns, for every (repo, source) with at least one finished Snapshot task on record,
// the newest one -- but only when that newest task is itself FAILED or CANCELED (a server-initiated
// cancellation, e.g. the stall watchdog, as well as a user Stop both end up here; Error carries whichever
// reason applies). A (repo, source) whose newest task succeeded is left out entirely, so this is naturally
// self-clearing and needs no separate acknowledgement.
func (s *Store) RecentTaskFailures() ([]TaskFailure, error) {
	rows, err := s.opsDB.Query(`
SELECT t.repo_id, t.source, t.kind, t.status, t.error, t.end_time
FROM tasks t
JOIN (
	SELECT repo_id, source, kind, MAX(seq) AS max_seq
	FROM tasks
	WHERE kind = 'Snapshot' AND source <> ''
	GROUP BY repo_id, source, kind
) latest ON t.seq = latest.max_seq
WHERE t.status IN ('FAILED', 'CANCELED')`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read recent task failures")
	}
	defer rows.Close() //nolint:errcheck

	out := []TaskFailure{}

	for rows.Next() {
		var f TaskFailure

		var endTimeNanos sql.NullInt64

		if err := rows.Scan(&f.RepoID, &f.Source, &f.Kind, &f.Status, &f.Error, &endTimeNanos); err != nil {
			return nil, errors.Wrap(err, "unable to read recent task failures")
		}

		if endTimeNanos.Valid {
			f.EndTime = time.Unix(0, endTimeNanos.Int64).UTC()
		}

		out = append(out, f)
	}

	return out, errors.Wrap(rows.Err(), "unable to read recent task failures")
}

// SourceError is a failed file of a snapshot, with the source it belongs to.
type SourceError struct {
	Source string
	SnapshotError
}

// LatestSnapshotErrors returns the failed files of the newest finished snapshot of every source in one repo.
func (s *Store) LatestSnapshotErrors(repoID string) ([]SourceError, error) {
	rows, err := s.opsDB.Query(`SELECT t.source, e.path, e.error FROM snapshot_errors e JOIN tasks t ON t.seq = e.task_seq
WHERE t.seq IN (SELECT MAX(seq) FROM tasks WHERE repo_id = ? AND source <> '' AND kind = 'Snapshot' AND status = 'SUCCESS' GROUP BY source)`,
		repoID)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read snapshot errors")
	}

	defer rows.Close() //nolint:errcheck

	var out []SourceError

	for rows.Next() {
		var e SourceError
		if err := rows.Scan(&e.Source, &e.Path, &e.Error); err != nil {
			return nil, errors.Wrap(err, "unable to read snapshot errors")
		}

		out = append(out, e)
	}

	return out, errors.Wrap(rows.Err(), "unable to read snapshot errors")
}
