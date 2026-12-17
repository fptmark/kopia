package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/snapshot"
)

// serverOwnConfigCopy gives the Server under test its own copy of env's config file, at a separate path --
// handleReposRemove's disconnect path deletes the config file it's given, which would otherwise fight with
// repotesting.Environment's own t.Cleanup-registered disconnect over the same file.
func serverOwnConfigCopy(t *testing.T, env *repotesting.Environment) string {
	t.Helper()

	data, err := os.ReadFile(env.ConfigFile())
	require.NoError(t, err)

	cp := filepath.Join(t.TempDir(), "kopia.config")
	require.NoError(t, os.WriteFile(cp, data, 0o600))

	return cp
}

func countBlobs(t *testing.T, st blob.Storage) int {
	t.Helper()

	n := 0
	require.NoError(t, st.ListBlobs(context.Background(), "", func(blob.Metadata) error {
		n++
		return nil
	}))

	return n
}

// TestDeleteRepoDataWipesStorageAndUnregisters proves ?deleteData=true actually deletes every blob in the
// repo's storage (not just unregistering it, which is all plain Remove ever did) and then unregisters it,
// same as plain Remove.
func TestDeleteRepoDataWipesStorageAndUnregisters(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		ConfigFile:             serverOwnConfigCopy(t, env),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"
	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))

	require.NotZero(t, countBlobs(t, env.RootStorage()), "fixture sanity: a freshly initialized repo already has blobs")

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/"+repoID+"?deleteData=true", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Zero(t, countBlobs(t, env.RootStorage()), "every blob must actually be deleted from storage")

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/repos", nil)
	listRec := httptest.NewRecorder()
	m.ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	require.NotContains(t, listRec.Body.String(), repoID, "unregistered, same as plain Remove")
}

// TestDeleteRepoDataUnregistersWhenStorageAlreadyGone is the regression test for a real incident: a repo
// whose storage was wiped out from under it by hand (not through this API) still had a live, stale
// repo.DirectRepository in the server's memory, so ?deleteData=true got past the "must be connected"
// check, then failed deep inside (can't even open a write session -- format blob gone) and left the
// already-unreachable repo permanently stuck registered with no way to remove it. Confirms the fallback:
// a repo that can't be opened at all now still gets unregistered, same as if there were nothing to delete.
func TestDeleteRepoDataUnregistersWhenStorageAlreadyGone(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		ConfigFile:             serverOwnConfigCopy(t, env),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"
	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))

	// simulate someone deleting the storage directory by hand, out from under the still-connected repo.
	st := env.RootStorage()

	var ids []blob.ID

	require.NoError(t, st.ListBlobs(context.Background(), "", func(bm blob.Metadata) error {
		ids = append(ids, bm.BlobID)
		return nil
	}))
	require.NotEmpty(t, ids, "fixture sanity: a freshly initialized repo already has blobs")

	for _, id := range ids {
		require.NoError(t, st.DeleteBlob(context.Background(), id))
	}

	require.Zero(t, countBlobs(t, env.RootStorage()))

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/"+repoID+"?deleteData=true", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/repos", nil)
	listRec := httptest.NewRecorder()
	m.ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	require.NotContains(t, listRec.Body.String(), repoID, "unregistered despite being unable to open its storage")
}

// TestRemoveRepoClearsSourceAssignments is the regression test for a real incident: removing a repo that
// still had a source assigned to it (e.g. Downloads/local-FS) left a dangling (repo, source) assignment
// row pointing at a repo id nothing could resolve anymore -- the GUI kept showing a ghost target for it
// (falling back to the raw id since the repo was gone from the registry), and its own Remove/Keep-or-Delete
// dialog could never succeed, since every action on it required aliasing to a repo that no longer existed.
// Confirms plain Remove (no deleteData) now also clears every assignment recorded under that repo id.
func TestRemoveRepoClearsSourceAssignments(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		ConfigFile:             serverOwnConfigCopy(t, env),
		LocalDB:                db,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"
	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))

	src := snapshot.SourceInfo{UserName: "alice", Host: "host", Path: "/data"}
	require.NoError(t, db.AssignSource(repoID, src))

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/"+repoID, nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	assignments, err := db.AllAssignments()
	require.NoError(t, err)

	for _, a := range assignments {
		require.NotEqual(t, repoID, a.RepoID, "no assignment should still point at the removed repo")
	}
}

// TestDeleteRepoDataRequiresConnection proves a disconnected repo can't have its data deleted in the same
// request -- deleting blobs needs a live storage connection, and silently skipping the deletion while still
// reporting success would be worse than refusing outright.
func TestDeleteRepoDataRequiresConnection(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"
	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))
	require.NoError(t, s.DisconnectRepo(ctx, repoID))

	before := countBlobs(t, env.RootStorage())
	require.NotZero(t, before)

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/"+repoID+"?deleteData=true", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.NotEqual(t, http.StatusOK, rec.Code, "must refuse, not silently skip the deletion")

	require.Equal(t, before, countBlobs(t, env.RootStorage()), "nothing in storage should be touched")
}
