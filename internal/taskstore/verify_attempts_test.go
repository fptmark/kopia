package taskstore_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
)

const attemptSource = "me@host:/Users/me/Downloads"

func startAndFinishVerify(t *testing.T, s *taskstore.Store, seq int, repoID string, status uitask.Status, errText, cancelReason string) {
	t.Helper()

	info := uitask.Info{TaskID: uitask.FormatTaskID(seq), RepoID: repoID, Kind: "Verify", Description: "Verify snapshot of /Users/me/Downloads from 2026-12-23 09:40 (data it added)", StartTime: time.Now(), Status: uitask.StatusRunning}
	require.NoError(t, s.TaskStarted(info))
	require.NoError(t, s.SetTaskSource(info.TaskID, attemptSource, "snap"))

	end := time.Now()
	info.Status, info.EndTime, info.ErrorMessage, info.CancelReason = status, &end, errText, cancelReason
	require.NoError(t, s.TaskFinished(info, nil))
}

func TestLatestVerifyAttemptsReportsOnlyAnUnsuccessfulLatestOne(t *testing.T) {
	s, _, _ := openStore(t)

	startAndFinishVerify(t, s, 1, "nas", uitask.StatusSuccess, "", "")
	startAndFinishVerify(t, s, 2, "nas", uitask.StatusCanceled, "canceled before the whole snapshot was read", "no response from storage for 2m15s")
	startAndFinishVerify(t, s, 3, "s3", uitask.StatusFailed, "1 of 5 failed to read back", "")
	startAndFinishVerify(t, s, 4, "s3", uitask.StatusSuccess, "", "")

	got, err := s.LatestVerifyAttempts([]string{attemptSource})
	require.NoError(t, err)
	require.Len(t, got, 1, "s3's latest verify succeeded, so only nas is reported")
	require.Equal(t, "nas", got[0].RepoID)
	require.Equal(t, "CANCELED", got[0].Status)
	require.Equal(t, "no response from storage for 2m15s", got[0].CancelReason)
	require.Equal(t, uitask.FormatTaskID(2), got[0].TaskID)
	require.False(t, got[0].FinishedAt.IsZero())

	startAndFinishVerify(t, s, 5, "nas", uitask.StatusSuccess, "", "")

	got, err = s.LatestVerifyAttempts([]string{attemptSource})
	require.NoError(t, err)
	require.Empty(t, got, "a later success clears it")
}

func TestOpenGivesOldVerifyTasksTheirSource(t *testing.T) {
	dir := t.TempDir()
	cfg, ops := filepath.Join(dir, "c.db"), filepath.Join(dir, "o.db")

	s, err := taskstore.Open(cfg, ops, "")
	require.NoError(t, err)

	// an old verify task: no source recorded, only its description; one verification names the full source
	info := uitask.Info{TaskID: uitask.FormatTaskID(7), RepoID: "nas", Kind: "Verify", Description: "Verify snapshot of /Users/me/Downloads from 2026-12-23 09:40 (data it added)", StartTime: time.Now(), Status: uitask.StatusRunning}
	require.NoError(t, s.TaskStarted(info))
	end := time.Now()
	info.Status, info.EndTime, info.CancelReason = uitask.StatusCanceled, &end, "no response from storage"
	require.NoError(t, s.TaskFinished(info, nil))

	_, _, err = s.RecordVerification(taskstore.Verification{RepoID: "nas", SnapshotID: "x", Source: attemptSource, Mode: "new", StartedAt: end, FinishedAt: end, OK: true}, nil)
	require.NoError(t, err)
	require.NoError(t, s.Close())

	s, err = taskstore.Open(cfg, ops, "")
	require.NoError(t, err)

	defer s.Close() //nolint:errcheck

	got, err := s.LatestVerifyAttempts([]string{attemptSource})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "CANCELED", got[0].Status)
}
