package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
)

// TestSyncSourcesLockedSkipsRetiredSourceButRediscoversOthers is the regression test for the gap
// retired_sources.go closes: syncSourcesLocked rediscovers sources from ListSources/ListPolicies on every
// refresh, which would otherwise silently resurrect a source deliberately unassigned with "keep snapshots"
// (multi-repo Stage 6) the moment Refresh runs again -- its manifest and policy are deliberately left in
// place, so without the retired_sources guard it looks identical to any other still-assigned source.
func TestSyncSourcesLockedSkipsRetiredSourceButRediscoversOthers(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	srcKept := snapshot.SourceInfo{Host: "host", UserName: "user", Path: "/tmp/kept"}
	srcRetired := snapshot.SourceInfo{Host: "host", UserName: "user", Path: "/tmp/retired"}

	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, time.UTC)
	saveTestSnapshot(t, env, srcKept, now)
	saveTestSnapshot(t, env, srcRetired, now)
	require.NoError(t, env.RepositoryWriter.Flush(ctx))
	require.NoError(t, env.Repository.Refresh(ctx))

	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s, err := New(ctx, &Options{
		Authorizer:      auth.LegacyAuthorizer(),
		PasswordPersist: passwordpersist.File(),
		LocalDB:         db,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	require.NoError(t, s.ConnectRepo(ctx, testRepoID, env.Repository))
	t.Cleanup(func() { _ = s.DisconnectRepo(ctx, testRepoID) })

	s.serverMutex.RLock()
	_, hasKept := s.repos[testRepoID].sourceManagers[srcKept]
	_, hasRetiredBefore := s.repos[testRepoID].sourceManagers[srcRetired]
	s.serverMutex.RUnlock()

	require.True(t, hasKept)
	require.True(t, hasRetiredBefore, "both sources should be discovered on initial connect")

	require.NoError(t, db.Retire(testRepoID, srcRetired.String()))

	// A real resync (Refresh), not a direct syncSourcesLocked call -- this is the exact path that would
	// resurrect a retired source: periodic refresh or SIGHUP, both of which just call Refresh.
	s.Refresh()

	s.serverMutex.RLock()
	_, stillHasKept := s.repos[testRepoID].sourceManagers[srcKept]
	_, hasRetiredAfter := s.repos[testRepoID].sourceManagers[srcRetired]
	s.serverMutex.RUnlock()

	require.True(t, stillHasKept, "a non-retired source must still be rediscovered on resync")
	require.False(t, hasRetiredAfter, "a retired source must not be resurrected by resync")

	// Explicitly re-assigning it (the real unretire trigger) must bring it back.
	s.getOrCreateSourceManager(ctx, testRepoID, srcRetired)

	retired, err := db.IsRetired(testRepoID, srcRetired.String())
	require.NoError(t, err)
	require.False(t, retired, "an explicit (re-)assign must clear the retired flag")

	s.serverMutex.RLock()
	_, hasRetiredAfterReassign := s.repos[testRepoID].sourceManagers[srcRetired]
	s.serverMutex.RUnlock()

	require.True(t, hasRetiredAfterReassign)
}
