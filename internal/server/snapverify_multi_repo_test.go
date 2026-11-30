package server

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/taskstore"
)

// TestConnectRepoKeepsTwoSnapVerifsSeparate is snapVerifs's own capstone test, the same shape as
// TestConnectRepoKeepsTwoReposSourceManagersAndMountsSeparate (multi_repo_isolation_test.go) and
// TestConnectRepoKeepsTwoVerifiersSeparate (verifier_multi_repo_test.go): snapVerifs moved into
// connectedRepo (multi-repo-implementation-plan.md's Stage 4 prerequisite) precisely so that two repos'
// read-back verifications never share one "one at a time" gate or collision-detection map that belongs to
// a single repo's own storage.
func TestConnectRepoKeepsTwoSnapVerifsSeparate(t *testing.T) {
	ctx, env1 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, env2 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:      auth.LegacyAuthorizer(),
		PasswordPersist: passwordpersist.File(),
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

	regA := s.snapVerifsFor(repoAID)
	regB := s.snapVerifsFor(repoBID)
	require.NotSame(t, regA, regB, "two connected repos must never share one snapVerifyRegistry")

	// Deliberately the SAME snapshot ID in both repos -- the actual collision risk a shared registry would
	// create (one repo's "already queued" would wrongly block the other's, which reads from different
	// storage entirely).
	rvA := &runningVerify{SnapshotID: "shared-id", Mode: taskstore.VerifyModeFull}
	rvB := &runningVerify{SnapshotID: "shared-id", Mode: taskstore.VerifyModeFull}

	require.True(t, regA.add(rvA), "repo A's registry starts empty")
	require.True(t, regB.add(rvB), "repo B queuing the SAME snapshot ID must not collide with repo A's own entry")
	require.False(t, regA.add(rvA), "repo A's own registry still correctly detects its own duplicate")

	require.NoError(t, s.DisconnectRepo(ctx, repoAID))
	require.Len(t, regB.list(nil), 1, "disconnecting A must not touch B's still-queued verify")

	require.Empty(t, s.snapVerifsFor(repoAID).list(nil), "a disconnected id falls back to a fresh, unshared registry")
}
