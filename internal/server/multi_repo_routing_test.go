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
// HTTP request reaching the real mux.Router -- through the {repoID} route and captureRequestContext's
// resolution -- is what keeps two repos separate, and that a request naming no target reaches none.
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
	require.NoError(t, s.ConnectRepo(ctx, testRepoID, envLegacy.Repository))
	t.Cleanup(func() {
		_ = s.DisconnectRepo(ctx, repoAID)
		_ = s.DisconnectRepo(ctx, repoBID)
		_ = s.DisconnectRepo(ctx, testRepoID)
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

	// a request that names no target is refused, never given one
	bare := httptest.NewRequest(http.MethodPost, "/api/v1/sources", bytes.NewReader([]byte("{}")))
	bareRec := httptest.NewRecorder()
	m.ServeHTTP(bareRec, bare)
	require.Equal(t, http.StatusBadRequest, bareRec.Code)
	require.Contains(t, bareRec.Body.String(), "NO_TARGET")

	src := snapshot.SourceInfo{
		UserName: envA.Repository.ClientOptions().Username,
		Host:     envA.Repository.ClientOptions().Hostname,
		Path:     path,
	}

	s.serverMutex.RLock()
	smA := s.repos[repoAID].sourceManagers[src]
	smB := s.repos[repoBID].sourceManagers[src]
	s.serverMutex.RUnlock()

	require.NotNil(t, smA, "repo A's HTTP request should have created its own source manager")
	require.NotNil(t, smB, "repo B's HTTP request should have created its own source manager")
	require.Empty(t, s.repos[testRepoID].sourceManagers, "the refused request must not have created anything under another target")

	require.NotSame(t, smA, smB, "the same SourceInfo reached via two different repo-scoped URLs must get two different source managers")
	require.Same(t, envA.Repository, smA.rep, "repo A's source manager must point at repo A's repository")
	require.Same(t, envB.Repository, smB.rep, "repo B's source manager must point at repo B's repository")
}
