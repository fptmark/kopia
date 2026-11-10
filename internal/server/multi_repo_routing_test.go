package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// TestHTTPRoutingKeepsTwoReposSourceManagersSeparate is Stage 2's own capstone test. Stage 1's capstone
// (multi_repo_isolation_test.go) proved the Server struct itself is collision-safe by poking s.repos[...]
// directly, since nothing routed a real id yet. This test proves what Stage 2 actually adds: that a real
// HTTP request reaching the real mux.Router -- through registerAPI's alias and captureRequestContext's
// {repoID} resolution -- is what keeps two repos separate, and that the plain, un-aliased legacy path is
// completely unaffected by the new aliases existing at all.
func TestHTTPRoutingKeepsTwoReposSourceManagersSeparate(t *testing.T) {
	ctx, envA := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, envB := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, envLegacy := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const (
		repoAID = "repo-a"
		repoBID = "repo-b"
	)

	require.NoError(t, s.ConnectRepo(ctx, repoAID, envA.Repository))
	require.NoError(t, s.ConnectRepo(ctx, repoBID, envB.Repository))
	require.NoError(t, s.ConnectRepo(ctx, LegacyRepoID, envLegacy.Repository))
	t.Cleanup(func() {
		_ = s.DisconnectRepo(ctx, repoAID)
		_ = s.DisconnectRepo(ctx, repoBID)
		_ = s.DisconnectRepo(ctx, LegacyRepoID)
	})

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	// Deliberately the SAME path for all three requests -- every connected repo's ClientOptions defaults
	// to this process's real username/hostname (repo.Connect wasn't given an override), so this is the
	// actual SourceInfo collision Stage 1's own capstone test exercised directly; here it's produced
	// entirely through real HTTP requests instead.
	path := strings.TrimRight(os.TempDir(), "/")

	createSource := func(url string) {
		body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
			Path:   path,
			Policy: &policy.Policy{},
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", url, rec.Body.String())
	}

	createSource("/api/v1/repos/" + repoAID + "/sources")
	createSource("/api/v1/repos/" + repoBID + "/sources")
	createSource("/api/v1/sources") // the plain, un-aliased legacy path -- must still resolve LegacyRepoID

	src := snapshot.SourceInfo{
		UserName: envA.Repository.ClientOptions().Username,
		Host:     envA.Repository.ClientOptions().Hostname,
		Path:     path,
	}

	s.serverMutex.RLock()
	smA := s.repos[repoAID].sourceManagers[src]
	smB := s.repos[repoBID].sourceManagers[src]
	smLegacy := s.repos[LegacyRepoID].sourceManagers[src]
	s.serverMutex.RUnlock()

	require.NotNil(t, smA, "repo A's HTTP request should have created its own source manager")
	require.NotNil(t, smB, "repo B's HTTP request should have created its own source manager")
	require.NotNil(t, smLegacy, "the legacy, un-aliased path should still create a source manager under LegacyRepoID")

	require.NotSame(t, smA, smB, "the same SourceInfo reached via two different repo-scoped URLs must get two different source managers")
	require.NotSame(t, smA, smLegacy, "a repo-scoped URL must not affect the legacy path's own source manager")
	require.NotSame(t, smB, smLegacy)
	require.Same(t, envA.Repository, smA.rep, "repo A's source manager must point at repo A's repository")
	require.Same(t, envB.Repository, smB.rep, "repo B's source manager must point at repo B's repository")
	require.Same(t, envLegacy.Repository, smLegacy.rep, "the legacy path's source manager must point at whatever is connected under LegacyRepoID")
}
