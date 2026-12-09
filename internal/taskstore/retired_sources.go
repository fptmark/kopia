package taskstore

import (
	"database/sql"

	"github.com/pkg/errors"
)

// IsRetired reports whether (repoID, source) was deliberately unassigned with "keep snapshots" --
// syncSourcesLocked must not recreate a sourceManager for it until Unretire is called.
func (s *Store) IsRetired(repoID, source string) (bool, error) {
	var one int

	err := s.configDB.QueryRow(`SELECT 1 FROM retired_sources WHERE repo_id = ? AND source = ?`, repoID, source).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, errors.Wrap(err, "unable to read retired sources")
	}

	return true, nil
}

// Retire marks (repoID, source) as deliberately unassigned with its snapshots kept. Idempotent.
func (s *Store) Retire(repoID, source string) error {
	_, err := s.configDB.Exec(`INSERT OR IGNORE INTO retired_sources (repo_id, source) VALUES (?, ?)`, repoID, source)

	return errors.Wrap(err, "unable to retire source")
}

// Unretire clears a previous Retire, e.g. when a source is assigned to the repo again. A no-op (not an
// error) if (repoID, source) was not retired.
func (s *Store) Unretire(repoID, source string) error {
	_, err := s.configDB.Exec(`DELETE FROM retired_sources WHERE repo_id = ? AND source = ?`, repoID, source)

	return errors.Wrap(err, "unable to unretire source")
}
