package taskstore

import (
	"database/sql"

	"github.com/pkg/errors"
)

// GetState returns the raw bytes stored under key, or ok=false if nothing is stored there yet.
func (s *Store) GetState(key string) (value []byte, ok bool, err error) {
	err = s.db.QueryRow(`SELECT value FROM local_state WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, errors.Wrap(err, "unable to read local state")
	}

	return value, true, nil
}

// SetState stores value under key, replacing whatever was there before.
func (s *Store) SetState(key string, value []byte) error {
	_, err := s.db.Exec(`INSERT INTO local_state (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)

	return errors.Wrap(err, "unable to write local state")
}
