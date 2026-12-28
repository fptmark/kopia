package server

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
)

// closeTrackingRepo wraps a repo.Repository to record whether Close was actually called on it, without
// relying on post-close operations like NewWriter -- those are gated by refCountedCloser's own ref count,
// which repotesting.Environment keeps above zero for the whole test via its separate RepositoryWriter
// handle, so they don't reliably signal whether *this* reference was closed.
type closeTrackingRepo struct {
	repo.Repository

	closed atomic.Bool
}

func (r *closeTrackingRepo) Close(ctx context.Context) error {
	r.closed.Store(true)

	return r.Repository.Close(ctx)
}

// TestConnectRepoReplacesAnAlreadyConnectedRepoCleanly covers the one branch of ConnectRepo (formerly
// SetRepository) that had zero test coverage anywhere in the project before this test, unit or e2e: calling
// it a second time, with a different repo, while a repo is already connected under the same id. Every
// existing caller (every servertesting-based test, the CLI, the e2e suite) only ever connects once and
// disconnects once; nothing reconnects an in-process *Server. Originally written against the old
// SetRepository, before it was split into ConnectRepo/DisconnectRepo and the async go s.sched.Stop()
// deadlock-dodge was removed, so it served as a real regression check across that change.
func TestConnectRepoReplacesAnAlreadyConnectedRepoCleanly(t *testing.T) {
	ctx, env1 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, env2 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	src1 := snapshot.SourceInfo{Host: "host", UserName: "user", Path: "/tmp/src1"}
	src2 := snapshot.SourceInfo{Host: "host", UserName: "user", Path: "/tmp/src2"}

	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	saveTestSnapshot(t, env1, src1, now)
	saveTestSnapshot(t, env2, src2, now)

	// env{1,2}.Repository is a separate read handle from the RepositoryWriter saveTestSnapshot wrote
	// through, opened before that write -- it needs the writer flushed and then an explicit Refresh to see
	// the new manifest.
	require.NoError(t, env1.RepositoryWriter.Flush(ctx))
	require.NoError(t, env2.RepositoryWriter.Flush(ctx))
	require.NoError(t, env1.Repository.Refresh(ctx))
	require.NoError(t, env2.Repository.Refresh(ctx))

	s, err := New(ctx, &Options{
		Authorizer:      auth.LegacyAuthorizer(),
		PasswordPersist: passwordpersist.File(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	wrapped1 := &closeTrackingRepo{Repository: env1.Repository}

	require.NoError(t, s.ConnectRepo(ctx, testRepoID, wrapped1))

	s.serverMutex.RLock()
	_, hasSrc1 := s.repos[testRepoID].sourceManagers[src1]
	numManagers := len(s.repos[testRepoID].sourceManagers)
	s.serverMutex.RUnlock()

	require.True(t, hasSrc1, "connecting env1 should create a source manager for its source")
	require.Equal(t, 1, numManagers)

	// Connect a second, different repo WITHOUT disconnecting first -- the branch with no coverage today.
	require.NoError(t, s.ConnectRepo(ctx, testRepoID, env2.Repository))

	s.serverMutex.RLock()
	_, stillHasSrc1 := s.repos[testRepoID].sourceManagers[src1]
	_, hasSrc2 := s.repos[testRepoID].sourceManagers[src2]
	numManagersAfter := len(s.repos[testRepoID].sourceManagers)
	currentRep := s.repos[testRepoID].rep
	s.serverMutex.RUnlock()

	require.False(t, stillHasSrc1, "the first repo's source manager must not survive the switch")
	require.True(t, hasSrc2, "the second repo's source should come up clean")
	require.Equal(t, 1, numManagersAfter)
	require.Same(t, env2.Repository, currentRep)
	require.True(t, wrapped1.closed.Load(), "the replaced repository should have been closed")

	require.NoError(t, s.DisconnectRepo(ctx, testRepoID))
}
