package taskstore

import (
	"database/sql"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/uitask"
)

// LastSnapshotRun reads, from the task history itself, how the most recent successful Snapshot task of
// source on repoID ended: when it finished, and whether it saved nothing new (its snapshot id is empty).
// Every such task is recorded however it started -- scheduled, "Snapshot now", or a retry -- so this is
// the one place that knows the answer after a restart. ok is false when there is none (never ran, or its
// history has been pruned).
func (s *Store) LastSnapshotRun(repoID, source string) (finished time.Time, unchanged, ok bool, err error) {
	var (
		end        sql.NullInt64
		snapshotID string
	)

	err = s.opsDB.QueryRow(
		`SELECT end_time, snapshot_id FROM tasks
		 WHERE kind = 'Snapshot' AND status = ? AND repo_id = ? AND source = ?
		 ORDER BY seq DESC LIMIT 1`,
		string(uitask.StatusSuccess), repoID, source).Scan(&end, &snapshotID)

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, false, false, nil
	case err != nil:
		return time.Time{}, false, false, errors.Wrap(err, "unable to read the last snapshot run")
	case !end.Valid:
		return time.Time{}, false, false, nil
	}

	return time.Unix(0, end.Int64), snapshotID == "", true, nil
}
