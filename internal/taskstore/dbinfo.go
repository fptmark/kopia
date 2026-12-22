package taskstore

import (
	"database/sql"
	"os"
	"strings"
	"time"

	"github.com/pkg/errors"
)

// Names of the two databases, as used by DatabaseInfo, Compact and CheckIntegrity.
const (
	DBConfig = "config"
	DBOps    = "ops"
)

// TableInfo is one table and how many rows it holds.
type TableInfo struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
}

// DBInfo describes one SQLite database file.
type DBInfo struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// SizeBytes is the main file; WALBytes the write-ahead log beside it, which holds recent changes not yet
	// folded back in.
	SizeBytes int64 `json:"sizeBytes"`
	WALBytes  int64 `json:"walBytes"`
	PageSize  int64 `json:"pageSize"`
	Pages     int64 `json:"pages"`
	// FreeBytes is space inside the file that is not holding data -- what Compact gives back.
	FreeBytes     int64       `json:"freeBytes"`
	SchemaVersion int         `json:"schemaVersion"`
	JournalMode   string      `json:"journalMode"`
	Tables        []TableInfo `json:"tables"`
}

func (s *Store) dbByName(name string) (*sql.DB, string, error) {
	switch name {
	case DBConfig:
		return s.configDB, s.configPath, nil
	case DBOps:
		return s.opsDB, s.opsPath, nil
	default:
		return nil, "", errors.Errorf("unknown database %q", name)
	}
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}

	return st.Size()
}

// DatabaseInfo describes both databases: where they are, how big, how much is reclaimable and what is in them.
func (s *Store) DatabaseInfo() ([]DBInfo, error) {
	out := make([]DBInfo, 0, 2) //nolint:mnd

	for _, name := range []string{DBConfig, DBOps} {
		info, err := s.databaseInfo(name)
		if err != nil {
			return nil, err
		}

		out = append(out, info)
	}

	return out, nil
}

func (s *Store) databaseInfo(name string) (DBInfo, error) {
	db, path, err := s.dbByName(name)
	if err != nil {
		return DBInfo{}, err
	}

	info := DBInfo{Name: name, Path: path, SizeBytes: fileSize(path), WALBytes: fileSize(path + "-wal"), Tables: []TableInfo{}}

	var free int64

	for _, q := range []struct {
		pragma string
		into   any
	}{
		{"page_size", &info.PageSize},
		{"page_count", &info.Pages},
		{"freelist_count", &free},
		{"user_version", &info.SchemaVersion},
		{"journal_mode", &info.JournalMode},
	} {
		if err := db.QueryRow("PRAGMA " + q.pragma).Scan(q.into); err != nil {
			return DBInfo{}, errors.Wrapf(err, "unable to read %s of the %s database", q.pragma, name)
		}
	}

	info.FreeBytes = free * info.PageSize

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return DBInfo{}, errors.Wrap(err, "unable to list tables")
	}

	var names []string

	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return DBInfo{}, errors.Wrap(err, "unable to list tables")
		}

		names = append(names, n)
	}

	if err := rows.Close(); err != nil {
		return DBInfo{}, errors.Wrap(err, "unable to list tables")
	}

	for _, n := range names {
		var count int64

		// n comes from sqlite_master, never from a request
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + strings.ReplaceAll(n, `"`, `""`) + `"`).Scan(&count); err != nil { //nolint:gosec
			return DBInfo{}, errors.Wrapf(err, "unable to count rows of %q", n)
		}

		info.Tables = append(info.Tables, TableInfo{Name: n, Rows: count})
	}

	return info, nil
}

// Compact rewrites a database file without its free space (VACUUM) and empties its write-ahead log. Writers
// wait while it runs. It returns the file's size, including the log, before and after.
func (s *Store) Compact(name string) (before, after int64, err error) {
	db, path, err := s.dbByName(name)
	if err != nil {
		return 0, 0, err
	}

	before = fileSize(path) + fileSize(path+"-wal")

	if _, err := db.Exec("VACUUM"); err != nil {
		return 0, 0, errors.Wrapf(err, "unable to compact the %s database", name)
	}

	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return 0, 0, errors.Wrapf(err, "unable to empty the %s database's log", name)
	}

	return before, fileSize(path) + fileSize(path+"-wal"), nil
}

// CheckIntegrity asks SQLite to verify a database end to end. It returns the problems found; none means the
// file is sound.
func (s *Store) CheckIntegrity(name string) ([]string, error) {
	db, _, err := s.dbByName(name)
	if err != nil {
		return nil, err
	}

	rows, err := db.Query("PRAGMA integrity_check")
	if err != nil {
		return nil, errors.Wrapf(err, "unable to check the %s database", name)
	}
	defer rows.Close() //nolint:errcheck

	var problems []string

	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, errors.Wrap(err, "unable to read the check result")
		}

		if line != "ok" {
			problems = append(problems, line)
		}
	}

	return problems, errors.Wrap(rows.Err(), "unable to read the check result")
}

// BackupFileInfo is a database backup copy on disk.
type BackupFileInfo struct {
	Path       string    `json:"path"`
	SizeBytes  int64     `json:"sizeBytes"`
	ModifiedAt time.Time `json:"modifiedAt"`
	Exists     bool      `json:"exists"`
}

// StatBackup describes the backup copy at path; Exists is false when it has not been written yet.
func StatBackup(path string) BackupFileInfo {
	out := BackupFileInfo{Path: path}

	if path == "" {
		return out
	}

	if st, err := os.Stat(path); err == nil {
		out.Exists, out.SizeBytes, out.ModifiedAt = true, st.Size(), st.ModTime()
	}

	return out
}
