package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot"
)

// fakeMountController is a minimal mount.Controller test double. Real mounts (mount.Directory) touch the
// OS, which this test has no reason to exercise -- the point here is the server's own bookkeeping, not the
// mount mechanism itself.
type fakeMountController struct {
	done chan struct{}
}

func (f *fakeMountController) Unmount(context.Context) error { return nil }
func (f *fakeMountController) MountPath() string              { return "" }
func (f *fakeMountController) Done() <-chan struct{}          { return f.done }

// TestConnectRepoKeepsTwoReposSourceManagersAndMountsSeparate is Stage 1's actual capstone test: the point
// of nesting sourceManagers/mounts inside connectedRepo (instead of keying them server-wide) is that
// snapshot.SourceInfo and object.ID carry no repo identity of their own, so two different repos producing
// the identical SourceInfo or object.ID must never conflate state. Nothing exercises this today -- the
// legacy single-repo API/CLI/GUI only ever connects one repo under LegacyRepoID -- so this connects two
// repos under two different, non-legacy IDs directly via ConnectRepo and inspects connectedRepo's own
// per-repo maps, since the public getOrCreateSourceManager/getMountController accessors deliberately only
// resolve LegacyRepoID until a later stage threads a real repo ID through requests.
func TestConnectRepoKeepsTwoReposSourceManagersAndMountsSeparate(t *testing.T) {
	ctx, env1 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, env2 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	// Deliberately the SAME SourceInfo in both repos -- the actual collision risk.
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

	s.serverMutex.RLock()
	smA := s.repos[repoAID].sourceManagers[src]
	smB := s.repos[repoBID].sourceManagers[src]
	s.serverMutex.RUnlock()

	require.NotNil(t, smA, "repo A should have its own source manager for src")
	require.NotNil(t, smB, "repo B should have its own source manager for src")
	require.NotSame(t, smA, smB, "the same SourceInfo in two different repos must get two different source managers")
	require.Same(t, env1.Repository, smA.rep, "repo A's source manager must point at repo A's repository")
	require.Same(t, env2.Repository, smB.rep, "repo B's source manager must point at repo B's repository")

	// Deliberately the SAME object.ID in both repos' mounts -- same collision-risk reasoning as above.
	// Poked directly rather than through getMountController, which only mounts for real (an OS operation
	// this test has no reason to perform) and only resolves LegacyRepoID, not an arbitrary id.
	oid, err := object.ParseID("abcd")
	require.NoError(t, err)

	ctrlA := &fakeMountController{done: make(chan struct{})}
	ctrlB := &fakeMountController{done: make(chan struct{})}

	s.serverMutex.Lock()
	s.repos[repoAID].mounts[oid] = ctrlA
	s.repos[repoBID].mounts[oid] = ctrlB
	gotA := s.repos[repoAID].mounts[oid]
	gotB := s.repos[repoBID].mounts[oid]
	s.serverMutex.Unlock()

	require.Same(t, mount.Controller(ctrlA), gotA, "repo A's mount for oid must be its own")
	require.Same(t, mount.Controller(ctrlB), gotB, "repo B's mount for oid must be its own, not repo A's")
}
