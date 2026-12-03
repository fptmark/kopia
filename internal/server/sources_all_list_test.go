package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/snapshot/policy"
)

// TestSourcesAllListGroupsAcrossRepos is Stage 6's own capstone test for the merged "sources-all" view
// and, by assigning the same path to both repos at different schedules, directly confirms the "zero
// scheduler changes needed" claim the plan's backend section made: each repo's own sourceManager/
// taskScheduler state for a shared path must stay fully independent, not just by reading the code.
func TestSourcesAllListGroupsAcrossRepos(t *testing.T) {
	ctx, envA := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, envB := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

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
	t.Cleanup(func() {
		_ = s.DisconnectRepo(ctx, repoAID)
		_ = s.DisconnectRepo(ctx, repoBID)
	})

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	// Deliberately the same path, assigned to both repos at different cadences.
	sharedDir := testutil.TempDirectory(t)
	onlyADir := testutil.TempDirectory(t)

	createSource := func(repoID, path string, pol *policy.Policy) {
		body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
			Path:   path,
			Policy: pol,
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repoID+"/sources", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())
	}

	createSource(repoAID, sharedDir, &policy.Policy{
		SchedulingPolicy: policy.SchedulingPolicy{
			IntervalSeconds: 60,
		},
	})
	createSource(repoBID, sharedDir, &policy.Policy{
		SchedulingPolicy: policy.SchedulingPolicy{
			IntervalSeconds: 3600,
		},
	})
	createSource(repoAID, onlyADir, &policy.Policy{})

	sharedSrc := envA.LocalPathSourceInfo(sharedDir)
	onlyASrc := envA.LocalPathSourceInfo(onlyADir)

	// Confirm independence directly at the sourceManager level -- the same SourceInfo, two different
	// managers, each pointed at its own repo and running its own schedule.
	s.serverMutex.RLock()
	smA := s.repos[repoAID].sourceManagers[sharedSrc]
	smB := s.repos[repoBID].sourceManagers[sharedSrc]
	s.serverMutex.RUnlock()

	require.NotNil(t, smA)
	require.NotNil(t, smB)
	require.NotSame(t, smA, smB)
	require.Same(t, envA.Repository, smA.rep)
	require.Same(t, envB.Repository, smB.rep)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/sources-all", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

	var resp serverapi.AllSourcesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	require.Len(t, resp.Sources, 2, "one group per distinct path, not per (repo, path) pair")

	var sharedGroup, onlyAGroup *serverapi.SourceGroup

	for _, g := range resp.Sources {
		switch g.Source {
		case sharedSrc:
			sharedGroup = g
		case onlyASrc:
			onlyAGroup = g
		}
	}

	require.NotNil(t, sharedGroup, "the shared path must appear exactly once")
	require.Len(t, sharedGroup.Repos, 2, "assigned to both repos")

	require.NotNil(t, onlyAGroup, "the repo-A-only path must appear too")
	require.Len(t, onlyAGroup.Repos, 1, "assigned to repo A only")
	require.Equal(t, repoAID, onlyAGroup.Repos[0].RepoID)

	byRepoID := map[string]*serverapi.RepoSourceStatus{}
	for _, rs := range sharedGroup.Repos {
		byRepoID[rs.RepoID] = rs
	}

	require.Contains(t, byRepoID, repoAID)
	require.Contains(t, byRepoID, repoBID)
	require.NotNil(t, byRepoID[repoAID].Status)
	require.NotNil(t, byRepoID[repoBID].Status)
	require.NotEqual(t,
		byRepoID[repoAID].Status.SchedulingPolicy.IntervalSeconds,
		byRepoID[repoBID].Status.SchedulingPolicy.IntervalSeconds,
		"each repo's own schedule for the shared path must be reported independently",
	)
}
