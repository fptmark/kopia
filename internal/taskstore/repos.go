package taskstore

import (
	"database/sql"
	"regexp"

	"github.com/pkg/errors"
)

// validRepoID matches a repo id's allowed characters -- it ends up in HTTP paths
// (/api/v1/repos/{repoID}/...) and, eventually, filenames, so it's deliberately narrow.
var validRepoID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`) //nolint:gochecknoglobals

// ErrRepoAlreadyRegistered is returned by AddRepo when id is already in the registry.
var ErrRepoAlreadyRegistered = errors.New("repo id already registered")

// ErrInvalidRepoID is returned by AddRepo when id is empty or contains characters other than
// letters, digits, underscore and hyphen.
var ErrInvalidRepoID = errors.New("repo id must be non-empty and contain only letters, digits, '_' and '-'")

// ErrInvalidDisplayName is returned by AddRepo and UpdateRepoDisplayName when the display name is empty.
// A target must always have a real, user-meaningful name -- never a placeholder that reads as one.
var ErrInvalidDisplayName = errors.New("display name must not be empty")

// RegisteredRepo is one entry in the repo registry: a repo the server knows about and where its
// repository.config lives. Nothing here describes connection state -- that's read live from
// Server.repos, not persisted (see multi-repo-implementation-plan.md's Stage 4 notes).
//
// ConfigData is a backup copy of ConfigFile's own bytes, refreshed on every successful connect (see
// SetRepoConfigData) -- it exists purely so a config file lost outside our own control is self-healing.
// It is not the source of truth for connecting: ConfigFile on disk still is, since kopia's own
// repo.Open/Connect/Disconnect require an actual file path and re-read/re-write it throughout a repo's
// connected lifetime (maintenance locking, periodic format-blob cache refresh).
type RegisteredRepo struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	ConfigFile  string `json:"configFile"`
	ConfigData  []byte `json:"-"`

	// StallTimeoutSeconds overrides how long a Snapshot/Verify/Maintenance task against this repo may go
	// with no single storage operation completing before the server cancels it on its own (see
	// uitask.Manager.StallTimeout). 0 means "no override" -- the caller falls back to a default based on
	// this repo's own storage type (see Server.storageStallTimeout).
	StallTimeoutSeconds int `json:"stallTimeoutSeconds"`
}

// Repos returns every registered repo, ordered by id.
func (s *Store) Repos() ([]RegisteredRepo, error) {
	rows, err := s.configDB.Query(`SELECT id, display_name, config_file, config_data, stall_timeout_seconds FROM repos ORDER BY id`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read repo registry")
	}
	defer rows.Close() //nolint:errcheck

	out := []RegisteredRepo{}

	for rows.Next() {
		var r RegisteredRepo

		if err := rows.Scan(&r.ID, &r.DisplayName, &r.ConfigFile, &r.ConfigData, &r.StallTimeoutSeconds); err != nil {
			return nil, errors.Wrap(err, "unable to read repo registry")
		}

		out = append(out, r)
	}

	return out, errors.Wrap(rows.Err(), "unable to read repo registry")
}

// GetRepo returns one registered repo by id, or ok=false if nothing is registered under it.
func (s *Store) GetRepo(id string) (r RegisteredRepo, ok bool, err error) {
	err = s.configDB.QueryRow(`SELECT id, display_name, config_file, config_data, stall_timeout_seconds FROM repos WHERE id = ?`, id).
		Scan(&r.ID, &r.DisplayName, &r.ConfigFile, &r.ConfigData, &r.StallTimeoutSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return RegisteredRepo{}, false, nil
	}

	if err != nil {
		return RegisteredRepo{}, false, errors.Wrap(err, "unable to read repo registry")
	}

	return r, true, nil
}

// AddRepo registers a new repo. Returns ErrInvalidRepoID for a malformed id, ErrInvalidDisplayName
// for an empty display name, or ErrRepoAlreadyRegistered if id is already registered.
func (s *Store) AddRepo(r RegisteredRepo) error {
	if !validRepoID.MatchString(r.ID) {
		return ErrInvalidRepoID
	}

	if r.DisplayName == "" {
		return ErrInvalidDisplayName
	}

	if _, ok, err := s.GetRepo(r.ID); err != nil {
		return err
	} else if ok {
		return ErrRepoAlreadyRegistered
	}

	_, err := s.configDB.Exec(`INSERT INTO repos (id, display_name, config_file, config_data, stall_timeout_seconds) VALUES (?, ?, ?, ?, ?)`,
		r.ID, r.DisplayName, r.ConfigFile, r.ConfigData, r.StallTimeoutSeconds)

	return errors.Wrap(err, "unable to register repo")
}

// SetRepoConfigData refreshes id's backed-up repository.config bytes. A no-op if id isn't registered --
// this is a best-effort refresh after a successful connect, never something that should fail startup.
func (s *Store) SetRepoConfigData(id string, data []byte) error {
	_, err := s.configDB.Exec(`UPDATE repos SET config_data = ? WHERE id = ?`, data, id)

	return errors.Wrap(err, "unable to back up repo config")
}

// RemoveRepo unregisters id. A no-op (not an error) if nothing is registered under it.
func (s *Store) RemoveRepo(id string) error {
	_, err := s.configDB.Exec(`DELETE FROM repos WHERE id = ?`, id)

	return errors.Wrap(err, "unable to unregister repo")
}

// UpdateRepoDisplayName renames an already-registered repo. Returns ok=false (not an error) if id
// isn't registered, or ErrInvalidDisplayName if displayName is empty.
func (s *Store) UpdateRepoDisplayName(id, displayName string) (ok bool, err error) {
	if displayName == "" {
		return false, ErrInvalidDisplayName
	}

	res, err := s.configDB.Exec(`UPDATE repos SET display_name = ? WHERE id = ?`, displayName, id)
	if err != nil {
		return false, errors.Wrap(err, "unable to rename repo")
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, errors.Wrap(err, "unable to rename repo")
	}

	return n > 0, nil
}

// UpdateRepoStallTimeout sets or clears id's stall-timeout override. seconds <= 0 clears the override
// (fall back to the storage-type default); the caller is responsible for range-validating a positive
// value before calling this (see the HTTP handler). Returns ok=false (not an error) if id isn't registered.
func (s *Store) UpdateRepoStallTimeout(id string, seconds int) (ok bool, err error) {
	if seconds < 0 {
		seconds = 0
	}

	res, err := s.configDB.Exec(`UPDATE repos SET stall_timeout_seconds = ? WHERE id = ?`, seconds, id)
	if err != nil {
		return false, errors.Wrap(err, "unable to set repo stall timeout")
	}

	n, err := res.RowsAffected()
	if err != nil {
		return false, errors.Wrap(err, "unable to set repo stall timeout")
	}

	return n > 0, nil
}
