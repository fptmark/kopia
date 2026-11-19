package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/snapshot"
)

// TestRepoScopedTaskHistoryEndToEnd is Stage 3b's capstone: the repo_id scoping added across
// taskstore.Store (step 4) and the HTTP handlers (step 5) is proven here through the real,
// exported handler functions -- not just the store's own unit tests, which only prove the SQL is
// right, not that the HTTP layer actually passes the right id into it. Two repo ids share the exact
// same source string, the actual collision risk this stage closes (e.g. the same local
// username@hostname:/path backed by two different repos), and every handler touched in this stage
// must see only its own id's rows.
func TestRepoScopedTaskHistoryEndToEnd(t *testing.T) {
	s, h, dir := newHistoryServer(t)
	s.options.UIPreferencesFile = filepath.Join(dir, "ui-preferences.json")
	s.setupIgnoredErrors(context.Background())
	require.NotNil(t, s.ignored)

	const (
		repoAID = "repo-a"
		repoBID = "repo-b"
	)

	src := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/data"}

	runSnapshot := func(repoID, desc string) string {
		var id string
		require.NoError(t, s.taskmgr.Run(context.Background(), repoID, "Snapshot", desc, func(_ context.Context, ctrl uitask.Controller) error {
			id = ctrl.CurrentTaskID()
			return nil
		}))

		return id
	}

	idA := runSnapshot(repoAID, "a's snapshot")
	idB := runSnapshot(repoBID, "b's snapshot")

	s.recordSnapshotResult(context.Background(), idA, src, manifestWithErrors(1))
	s.recordSnapshotResult(context.Background(), idB, src, manifestWithErrors(2))

	require.NoError(t, h.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoAID, ComputedAt: clock.Now(), TotalBytes: 111}))
	require.NoError(t, h.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoBID, ComputedAt: clock.Now(), TotalBytes: 222}))

	_, _, err := h.RecordVerification(taskstore.Verification{
		RepoID: repoAID, SnapshotID: "snap1", Source: src.String(), Mode: "sample", Percent: 10,
		StartedAt: clock.Now(), FinishedAt: clock.Now(), OK: false, ErrorCount: 1,
	}, nil)
	require.NoError(t, err)

	_, _, err = h.RecordVerification(taskstore.Verification{
		RepoID: repoBID, SnapshotID: "snap1", Source: src.String(), Mode: "sample", Percent: 10,
		StartedAt: clock.Now(), FinishedAt: clock.Now(), OK: false, ErrorCount: 2,
	}, nil)
	require.NoError(t, err)

	rcForRepo := func(repoID string) requestContext {
		return rcFor(s, http.MethodGet, "/", "", map[string]string{"repoID": repoID})
	}

	// handleTaskList
	outA, aerr := handleTaskList(context.Background(), rcForRepo(repoAID))
	require.Nil(t, aerr)
	tasksA := outA.(serverapi.TaskListResponse)
	require.Len(t, tasksA.Tasks, 1)
	require.Equal(t, idA, tasksA.Tasks[0].TaskID)

	outB, aerr := handleTaskList(context.Background(), rcForRepo(repoBID))
	require.Nil(t, aerr)
	tasksB := outB.(serverapi.TaskListResponse)
	require.Len(t, tasksB.Tasks, 1)
	require.Equal(t, idB, tasksB.Tasks[0].TaskID)

	// handleStorageUsageHistory
	outA, aerr = handleStorageUsageHistory(context.Background(), rcForRepo(repoAID))
	require.Nil(t, aerr)
	histA := outA.([]taskstore.StorageUsage)
	require.Len(t, histA, 1)
	require.EqualValues(t, 111, histA[0].TotalBytes)

	outB, aerr = handleStorageUsageHistory(context.Background(), rcForRepo(repoBID))
	require.Nil(t, aerr)
	histB := outB.([]taskstore.StorageUsage)
	require.Len(t, histB, 1)
	require.EqualValues(t, 222, histB[0].TotalBytes)

	// handleVerifyStatus (FailingSnapshots, via failingSnapshots -> FailingVerifications)
	outA, aerr = handleVerifyStatus(context.Background(), rcForRepo(repoAID))
	require.Nil(t, aerr)
	statusA := outA.(serverapi.VerifyStatus)
	require.Len(t, statusA.FailingSnapshots, 1)
	require.EqualValues(t, 1, statusA.FailingSnapshots[0].ErrorCount)

	outB, aerr = handleVerifyStatus(context.Background(), rcForRepo(repoBID))
	require.Nil(t, aerr)
	statusB := outB.(serverapi.VerifyStatus)
	require.Len(t, statusB.FailingSnapshots, 1)
	require.EqualValues(t, 2, statusB.FailingSnapshots[0].ErrorCount)
}
