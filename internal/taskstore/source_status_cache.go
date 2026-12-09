package taskstore

import (
	"encoding/json"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
)

// SaveSourceStatus records (repoID, source)'s current status, overwriting whatever was cached before.
// Called every time handleSourcesAllList reads a live status from a connected repo, so the cache is never
// older than the repo's last successful connection.
func (s *Store) SaveSourceStatus(repoID, source string, statusJSON json.RawMessage) error {
	_, err := s.opsDB.Exec(
		`INSERT INTO source_status_cache (repo_id, source, status_json, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (repo_id, source) DO UPDATE SET status_json = excluded.status_json, updated_at = excluded.updated_at`,
		repoID, source, string(statusJSON), clock.Now().Unix())

	return errors.Wrap(err, "unable to save cached source status")
}

// CachedSourcesForRepo returns every source cached for repoID, keyed by source string, as the raw
// serverapi.SourceStatus JSON last saved for it -- the last-known status to show while repoID is
// disconnected.
func (s *Store) CachedSourcesForRepo(repoID string) (map[string]json.RawMessage, error) {
	rows, err := s.opsDB.Query(`SELECT source, status_json FROM source_status_cache WHERE repo_id = ?`, repoID)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read cached sources")
	}
	defer rows.Close() //nolint:errcheck

	out := map[string]json.RawMessage{}

	for rows.Next() {
		var source, statusJSON string

		if err := rows.Scan(&source, &statusJSON); err != nil {
			return nil, errors.Wrap(err, "unable to scan cached source")
		}

		out[source] = json.RawMessage(statusJSON)
	}

	return out, errors.Wrap(rows.Err(), "unable to read cached sources")
}

// DeleteCachedSource removes (repoID, source) from the cache, e.g. once it's unassigned from repoID --
// otherwise it would keep showing up as a "target unreachable" ghost on that repo forever. A no-op if
// nothing was cached for it.
func (s *Store) DeleteCachedSource(repoID, source string) error {
	_, err := s.opsDB.Exec(`DELETE FROM source_status_cache WHERE repo_id = ? AND source = ?`, repoID, source)

	return errors.Wrap(err, "unable to delete cached source")
}
