package taskstore

import (
	"time"

	"github.com/pkg/errors"
)

// SnapshotCheck says a snapshot was found still identical to its source Checks times, between FirstChecked and
// LastChecked.
type SnapshotCheck struct {
	SnapshotID   string    `json:"snapshotId"`
	RootID       string    `json:"rootId"`
	FirstChecked time.Time `json:"firstChecked"`
	LastChecked  time.Time `json:"lastChecked"`
	Checks       int       `json:"checks"`
}

// RecordUnchangedCheck notes that a run found source on repoID identical to snapshotID. A snapshot gets one
// row however many runs repeat the finding.
func (s *Store) RecordUnchangedCheck(repoID, source, snapshotID, rootID string, at time.Time) error {
	_, err := s.opsDB.Exec(
		`INSERT INTO snapshot_checks (repo_id, source, snapshot_id, root_id, first_checked, last_checked, checks)
		 VALUES (?, ?, ?, ?, ?, ?, 1)
		 ON CONFLICT (repo_id, source, snapshot_id) DO UPDATE SET
		   last_checked = excluded.last_checked, checks = checks + 1`,
		repoID, source, snapshotID, rootID, at.UnixNano(), at.UnixNano())

	return errors.Wrap(err, "unable to record the unchanged check")
}

// SnapshotChecks returns the checks recorded for source on repoID, newest first.
func (s *Store) SnapshotChecks(repoID, source string) ([]SnapshotCheck, error) {
	rows, err := s.opsDB.Query(
		`SELECT snapshot_id, root_id, first_checked, last_checked, checks FROM snapshot_checks
		 WHERE repo_id = ? AND source = ? ORDER BY last_checked DESC`, repoID, source)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read the unchanged checks")
	}
	defer rows.Close() //nolint:errcheck

	out := []SnapshotCheck{}

	for rows.Next() {
		var (
			c           SnapshotCheck
			first, last int64
		)

		if err := rows.Scan(&c.SnapshotID, &c.RootID, &first, &last, &c.Checks); err != nil {
			return nil, errors.Wrap(err, "unable to read an unchecked check")
		}

		c.FirstChecked, c.LastChecked = time.Unix(0, first).UTC(), time.Unix(0, last).UTC()
		out = append(out, c)
	}

	return out, errors.Wrap(rows.Err(), "unable to read the unchanged checks")
}

// KeepSnapshotChecks removes the checks of source on repoID whose snapshot is not in keep -- the snapshots that
// still exist. A check means nothing once its snapshot is gone.
func (s *Store) KeepSnapshotChecks(repoID, source string, keep map[string]bool) error {
	checks, err := s.SnapshotChecks(repoID, source)
	if err != nil {
		return err
	}

	for _, c := range checks {
		if keep[c.SnapshotID] {
			continue
		}

		if _, err := s.opsDB.Exec(`DELETE FROM snapshot_checks WHERE repo_id = ? AND source = ? AND snapshot_id = ?`,
			repoID, source, c.SnapshotID); err != nil {
			return errors.Wrap(err, "unable to remove an unchanged check")
		}
	}

	return nil
}
