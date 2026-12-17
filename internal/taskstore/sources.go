package taskstore

import (
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/snapshot"
)

// SourceAssignment is one (repo, source) pair recorded as actually assigned -- the authoritative fact,
// independent of whether that repo happens to be connected right now. See schemaConfigSources.
type SourceAssignment struct {
	RepoID string
	Source snapshot.SourceInfo
}

// AssignSource records that src is assigned to repoID. Idempotent: assigning an already-assigned pair
// again is a no-op (its assigned_at is not disturbed).
func (s *Store) AssignSource(repoID string, src snapshot.SourceInfo) error {
	_, err := s.configDB.Exec(
		`INSERT INTO sources (repo_id, source, user_name, host, path, assigned_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (repo_id, source) DO NOTHING`,
		repoID, src.String(), src.UserName, src.Host, src.Path, clock.Now().Unix())

	return errors.Wrap(err, "unable to record source assignment")
}

// UnassignSource removes the (repoID, src) assignment. A no-op (not an error) if it wasn't assigned.
func (s *Store) UnassignSource(repoID string, src snapshot.SourceInfo) error {
	_, err := s.configDB.Exec(`DELETE FROM sources WHERE repo_id = ? AND source = ?`, repoID, src.String())

	return errors.Wrap(err, "unable to remove source assignment")
}

// UnassignAllSourcesForRepo removes every assignment recorded under repoID -- used when a repo is removed
// outright (RemoveRepo), so a source that was still assigned to it doesn't keep a dangling row pointing at
// a repo id nothing can resolve anymore (its own Remove/Delete action would otherwise fail forever, since
// there's no live repo left to alias the request to).
func (s *Store) UnassignAllSourcesForRepo(repoID string) error {
	_, err := s.configDB.Exec(`DELETE FROM sources WHERE repo_id = ?`, repoID)

	return errors.Wrap(err, "unable to remove repo's source assignments")
}

// AllAssignments returns every recorded (repo, source) assignment, across every repo the server has ever
// connected -- whether or not that repo is connected now. This, not any connected repo's own live
// manifest list, is the authoritative answer to "what sources exist and where are they assigned."
func (s *Store) AllAssignments() ([]SourceAssignment, error) {
	rows, err := s.configDB.Query(`SELECT repo_id, user_name, host, path FROM sources ORDER BY repo_id, source`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read source assignments")
	}
	defer rows.Close() //nolint:errcheck

	var out []SourceAssignment

	for rows.Next() {
		var a SourceAssignment

		if err := rows.Scan(&a.RepoID, &a.Source.UserName, &a.Source.Host, &a.Source.Path); err != nil {
			return nil, errors.Wrap(err, "unable to read source assignments")
		}

		out = append(out, a)
	}

	return out, errors.Wrap(rows.Err(), "unable to read source assignments")
}
