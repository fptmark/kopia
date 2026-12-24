package taskstore

import (
	"database/sql"
	"regexp"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/uitask"
)

// VerifyAttempt is how the most recent verify task of a source on a repo ended, when it did not succeed. A
// verify that was canceled before it read everything (for instance because the target stopped answering)
// records no Verification at all, so without this the Sources page could not tell it happened.
type VerifyAttempt struct {
	RepoID       string    `json:"repoId"`
	Source       string    `json:"source"`
	TaskID       string    `json:"taskId"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
	CancelReason string    `json:"cancelReason,omitempty"`
	FinishedAt   time.Time `json:"finishedAt"`
}

// SetTaskSource notes which source (and snapshot) a task works on, so history can be asked about a source
// without parsing task descriptions. Snapshot tasks get this from RecordSnapshotResult; verify tasks call
// this as they start.
func (s *Store) SetTaskSource(taskID, source, snapshotID string) error {
	seq, ok := uitask.ParseTaskID(taskID)
	if !ok {
		return errors.Errorf("invalid task ID %q", taskID)
	}

	_, err := s.opsDB.Exec(`UPDATE tasks SET source = ?, snapshot_id = ? WHERE seq = ?`, source, snapshotID, seq)

	return errors.Wrap(err, "unable to record the task's source")
}

// LatestVerifyAttempts returns, for each (repo, source) among sources, the latest finished verify task when
// it did not succeed -- failed or canceled. A source whose latest verify task succeeded has no entry.
func (s *Store) LatestVerifyAttempts(sources []string) ([]VerifyAttempt, error) {
	if len(sources) == 0 {
		return []VerifyAttempt{}, nil
	}

	marks := strings.TrimSuffix(strings.Repeat("?,", len(sources)), ",")
	args := make([]any, 0, len(sources)+1)

	for _, src := range sources {
		args = append(args, src)
	}

	args = append(args, string(uitask.StatusSuccess))

	rows, err := s.opsDB.Query(
		`SELECT t.seq, t.repo_id, t.source, t.status, t.error, t.cancel_reason, t.end_time FROM tasks t
		 WHERE t.kind = 'Verify' AND t.source IN (`+marks+`) AND t.status != ?
		   AND t.seq = (
		     SELECT MAX(w.seq) FROM tasks w
		     WHERE w.kind = 'Verify' AND w.source = t.source AND w.repo_id = t.repo_id
		       AND w.status IN ('SUCCESS', 'FAILED', 'CANCELED')
		   )
		 ORDER BY t.seq`, args...)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read the verify attempts")
	}

	defer rows.Close() //nolint:errcheck

	out := []VerifyAttempt{}

	for rows.Next() {
		var (
			a   VerifyAttempt
			seq int
			end sql.NullInt64
		)

		if err := rows.Scan(&seq, &a.RepoID, &a.Source, &a.Status, &a.Error, &a.CancelReason, &end); err != nil {
			return nil, errors.Wrap(err, "unable to read a verify attempt")
		}

		a.TaskID = uitask.FormatTaskID(seq)

		if end.Valid {
			a.FinishedAt = time.Unix(0, end.Int64).UTC()
		}

		out = append(out, a)
	}

	return out, errors.Wrap(rows.Err(), "unable to read the verify attempts")
}

var verifyDescription = regexp.MustCompile(`^Verify snapshot of (.*) from \d{4}-\d{2}-\d{2} \d{2}:\d{2} \(`)

// backfillVerifyTaskSources gives verify tasks recorded before SetTaskSource existed their source, read from
// their description and matched to the one source string that has that path. A path that more than one owner
// backs up is left alone rather than guessed.
func (s *Store) backfillVerifyTaskSources() error {
	byPath, err := s.sourcesByPath()
	if err != nil || len(byPath) == 0 {
		return err
	}

	rows, err := s.opsDB.Query(`SELECT seq, description FROM tasks WHERE kind = 'Verify' AND source = ''`)
	if err != nil {
		return errors.Wrap(err, "unable to read the verify tasks")
	}

	defer rows.Close() //nolint:errcheck

	updates := map[int]string{}

	for rows.Next() {
		var (
			seq  int
			desc string
		)

		if err := rows.Scan(&seq, &desc); err != nil {
			return errors.Wrap(err, "unable to read a verify task")
		}

		if m := verifyDescription.FindStringSubmatch(desc); m != nil && byPath[m[1]] != "" {
			updates[seq] = byPath[m[1]]
		}
	}

	if err := rows.Err(); err != nil {
		return errors.Wrap(err, "unable to read the verify tasks")
	}

	_ = rows.Close()

	for seq, src := range updates {
		if _, err := s.opsDB.Exec(`UPDATE tasks SET source = ? WHERE seq = ?`, src, seq); err != nil {
			return errors.Wrap(err, "unable to record a verify task's source")
		}
	}

	return nil
}

// sourcesByPath maps each folder path to its source string, leaving out any path with more than one.
func (s *Store) sourcesByPath() (map[string]string, error) {
	rows, err := s.opsDB.Query(
		`SELECT DISTINCT source FROM snapshot_verifications UNION SELECT DISTINCT source FROM tasks WHERE source != ''`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read the known sources")
	}

	defer rows.Close() //nolint:errcheck

	out := map[string]string{}

	for rows.Next() {
		var src string

		if err := rows.Scan(&src); err != nil {
			return nil, errors.Wrap(err, "unable to read a source")
		}

		_, path, ok := strings.Cut(src, ":")
		if !ok {
			continue
		}

		if _, dup := out[path]; dup {
			out[path] = ""
		} else {
			out[path] = src
		}
	}

	return out, errors.Wrap(rows.Err(), "unable to read the known sources")
}
