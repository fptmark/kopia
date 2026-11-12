package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/gather"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo/content"
)

// TestContentStatsReadsTheIndexNotStorage is the new fast-stats endpoint's own test: it must report live
// vs. pending-deletion bytes straight from the content index (what calculateStorageUsage's blob listing
// cannot do cheaply), without needing a background calculation.
func TestContentStatsReadsTheIndexNotStorage(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	_, err := env.RepositoryWriter.ContentManager().WriteContent(ctx, gather.FromSlice([]byte("hello world")), "", content.NoCompression)
	require.NoError(t, err)

	res, aerr := handleRepoContentStats(ctx, requestContext{rep: env.RepositoryWriter})
	require.Nil(t, aerr)

	r, ok := res.(*serverapi.ContentStatsResponse)
	require.True(t, ok)
	require.EqualValues(t, 1, r.ContentCount)
	require.Positive(t, r.TotalBytes)
	require.EqualValues(t, len("hello world"), r.LogicalBytes)
	require.Zero(t, r.PendingDeletionBytes, "nothing has been deleted yet")
}

// TestContentStatsRequiresDirectRepository mirrors handleRepoStorageUsage's own guard: an API-server-backed
// (non-direct) repository connection has no local content index to read.
func TestContentStatsRequiresDirectRepository(t *testing.T) {
	_, aerr := handleRepoContentStats(context.Background(), requestContext{rep: nil})
	require.NotNil(t, aerr)
}
