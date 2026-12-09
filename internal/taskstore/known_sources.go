package taskstore

import (
	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/snapshot"
)

// RememberSource records that src exists, independent of which (if any) repo it's currently assigned to
// -- see schemaConfigKnownSources. Idempotent: remembering an already-known source again is a no-op (its
// created_at is not disturbed).
func (s *Store) RememberSource(src snapshot.SourceInfo) error {
	_, err := s.configDB.Exec(
		`INSERT INTO known_sources (source, user_name, host, path, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (source) DO NOTHING`,
		src.String(), src.UserName, src.Host, src.Path, clock.Now().Unix())

	return errors.Wrap(err, "unable to remember source")
}

// ForgetSource removes src's record entirely -- the explicit "delete this source" action, as opposed to
// unassigning it from a repo (which leaves it remembered with zero targets). A no-op (not an error) if it
// wasn't remembered.
func (s *Store) ForgetSource(src snapshot.SourceInfo) error {
	_, err := s.configDB.Exec(`DELETE FROM known_sources WHERE source = ?`, src.String())

	return errors.Wrap(err, "unable to forget source")
}

// KnownSources returns every source ever remembered, whether or not it's currently assigned to any repo.
func (s *Store) KnownSources() ([]snapshot.SourceInfo, error) {
	rows, err := s.configDB.Query(`SELECT user_name, host, path FROM known_sources ORDER BY source`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read known sources")
	}
	defer rows.Close() //nolint:errcheck

	var out []snapshot.SourceInfo

	for rows.Next() {
		var src snapshot.SourceInfo

		if err := rows.Scan(&src.UserName, &src.Host, &src.Path); err != nil {
			return nil, errors.Wrap(err, "unable to read known sources")
		}

		out = append(out, src)
	}

	return out, errors.Wrap(rows.Err(), "unable to read known sources")
}
