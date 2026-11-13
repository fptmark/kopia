package server

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
)

// TestPendingDeleteRoundTripsThroughCacheAndFile is recordPendingDelete/handleRepoPendingDelete's own
// test: a figure recorded (as recordPendingDeleteFromMaintenance would, as a byproduct of a real full
// maintenance run) must read back through the handler, and survive the in-memory cache being dropped (the
// server-restart case) by falling back to the persisted file.
func TestPendingDeleteRoundTripsThroughCacheAndFile(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	id := "TestPendingDeleteRoundTripsThroughCacheAndFile"
	now := clock.Now()

	// the config-directory cleanup repotesting does at the end of the test expects only what it created
	// there itself -- recordPendingDelete also drops pending-delete.json into that same directory.
	t.Cleanup(func() { _ = os.Remove(pendingDeleteFile(env.RepositoryWriter)) })

	recordPendingDelete(ctx, id, env.RepositoryWriter, 12345, now)

	res, aerr := handleRepoPendingDelete(ctx, requestContext{rep: env.RepositoryWriter, repoID: id})
	require.Nil(t, aerr)

	r, ok := res.(*serverapi.PendingDeleteResponse)
	require.True(t, ok)
	require.EqualValues(t, 12345, r.Bytes)
	require.WithinDuration(t, now, r.ComputedAt, time.Second)

	// drop the in-memory cache to simulate a server restart -- the handler must fall back to the file.
	pendingDeleteMu.Lock()
	delete(pendingDeleteByID, id)
	pendingDeleteMu.Unlock()

	res2, aerr := handleRepoPendingDelete(ctx, requestContext{rep: env.RepositoryWriter, repoID: id})
	require.Nil(t, aerr)

	r2, ok := res2.(*serverapi.PendingDeleteResponse)
	require.True(t, ok)
	require.EqualValues(t, 12345, r2.Bytes)
}

// TestPendingDeleteRequiresDirectRepository mirrors handleRepoContentStats/handleRepoStorageUsage's own
// guard: an API-server-backed (non-direct) repository connection has nothing to report.
func TestPendingDeleteRequiresDirectRepository(t *testing.T) {
	_, aerr := handleRepoPendingDelete(context.Background(), requestContext{rep: nil})
	require.NotNil(t, aerr)
}

// TestPendingDeleteEmptyWhenNeverRecorded confirms a repo id with nothing cached yet gets a zero-value
// response instead of an error -- the page should treat this as "no full maintenance run has reported a
// number yet," not a failure.
func TestPendingDeleteEmptyWhenNeverRecorded(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	res, aerr := handleRepoPendingDelete(ctx, requestContext{
		rep:    env.RepositoryWriter,
		repoID: "TestPendingDeleteEmptyWhenNeverRecorded",
	})
	require.Nil(t, aerr)

	r, ok := res.(*serverapi.PendingDeleteResponse)
	require.True(t, ok)
	require.Zero(t, r.Bytes)
	require.True(t, r.ComputedAt.IsZero())
}
