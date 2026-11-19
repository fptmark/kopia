package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/snapshot"
)

// TestConnectRepoKeepsTwoVerifiersSeparate is the fix for the verifier singleton bug: before this fix,
// Server.verify was one shared atomic.Pointer[verifier], so connecting a second repo id silently clobbered
// the first repo's verifier (leaking its goroutine, with its own stop never reachable again) and attributed
// disconnects to whichever verifier happened to still be sitting in the shared slot, not the id actually
// being disconnected. Mirrors TestConnectRepoKeepsTwoReposSourceManagersAndMountsSeparate's own pattern
// (multi_repo_isolation_test.go) for the analogous sourceManagers/mounts bug Stage 1 already fixed.
func TestConnectRepoKeepsTwoVerifiersSeparate(t *testing.T) {
	ctx, env1 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, env2 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	src := snapshot.SourceInfo{Host: "host", UserName: "user", Path: "/tmp/same-path"}

	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	saveTestSnapshot(t, env1, src, now)
	saveTestSnapshot(t, env2, src, now)

	require.NoError(t, env1.RepositoryWriter.Flush(ctx))
	require.NoError(t, env2.RepositoryWriter.Flush(ctx))
	require.NoError(t, env1.Repository.Refresh(ctx))
	require.NoError(t, env2.Repository.Refresh(ctx))

	s, err := New(ctx, &Options{
		Authorizer:      auth.LegacyAuthorizer(),
		PasswordPersist: passwordpersist.File(),
		EnableVerifier:  true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const (
		repoAID = "repo-a"
		repoBID = "repo-b"
	)

	require.NoError(t, s.ConnectRepo(ctx, repoAID, env1.Repository))
	require.NoError(t, s.ConnectRepo(ctx, repoBID, env2.Repository))
	t.Cleanup(func() {
		_ = s.DisconnectRepo(ctx, repoAID)
		_ = s.DisconnectRepo(ctx, repoBID)
	})

	vA := s.currentVerifier(repoAID)
	vB := s.currentVerifier(repoBID)
	require.NotNil(t, vA, "repo A must have its own verifier")
	require.NotNil(t, vB, "repo B must have its own verifier")
	require.NotSame(t, vA, vB, "connecting repo B must not clobber repo A's verifier")
	require.Equal(t, repoAID, vA.id)
	require.Equal(t, repoBID, vB.id)

	require.NoError(t, s.DisconnectRepo(ctx, repoAID))

	require.Nil(t, s.currentVerifier(repoAID), "disconnecting A must clear only A's verifier")
	require.Same(t, vB, s.currentVerifier(repoBID), "disconnecting A must leave B's verifier running, not stopped or swapped")
}
