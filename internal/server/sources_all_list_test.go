package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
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

	dir := t.TempDir()
	localDB, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = localDB.Close() })

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		LocalDB:                localDB,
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

// TestSourcesAllListSurvivesADisconnectedRepo is the regression test for the actual bug this table was
// built to fix: before the sources table existed, a source's only record of existing was its assigned
// repo's own live manifest store, so a source whose one repo went unreachable had no record anywhere and
// vanished from the Sources page entirely. It must now keep showing up, marked Disconnected, with its
// last-cached status, once its one assigned repo is no longer connected.
func TestSourcesAllListSurvivesADisconnectedRepo(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	dir := t.TempDir()
	localDB, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = localDB.Close() })

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		LocalDB:                localDB,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"

	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	srcDir := testutil.TempDirectory(t)

	body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
		Path: srcDir,
		Policy: &policy.Policy{
			SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 1800},
		},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repoID+"/sources", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

	src := env.LocalPathSourceInfo(srcDir)

	listSources := func() *serverapi.AllSourcesResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sources-all", nil)
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

		var resp serverapi.AllSourcesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

		return &resp
	}

	findRepoStatus := func(resp *serverapi.AllSourcesResponse) *serverapi.RepoSourceStatus {
		for _, g := range resp.Sources {
			if g.Source != src {
				continue
			}

			for _, rs := range g.Repos {
				if rs.RepoID == repoID {
					return rs
				}
			}
		}

		return nil
	}

	before := findRepoStatus(listSources())
	require.NotNil(t, before, "the source must appear while its repo is connected")
	require.False(t, before.Disconnected)
	require.NotNil(t, before.Status)
	require.EqualValues(t, 1800, before.Status.SchedulingPolicy.IntervalSeconds)

	require.NoError(t, s.DisconnectRepo(ctx, repoID))

	after := findRepoStatus(listSources())
	require.NotNil(t, after, "the source must still appear once its one assigned repo is disconnected")
	require.True(t, after.Disconnected)
	require.NotNil(t, after.Status, "its last-cached status must be shown instead of nothing")
	require.EqualValues(t, 1800, after.Status.SchedulingPolicy.IntervalSeconds)
}

// TestSourceWithZeroTargetsPersistsUntilForgotten is the regression test for a second, related bug: before
// known_sources existed, unassigning a source's only (or last) target deleted its only row anywhere, so
// the source vanished from the Sources page the same way a fully-deleted source would -- even though the
// caller only meant to unassign one target, not delete the source entirely. A source must keep appearing,
// with no targets, until the distinct "delete source" action (handleSourcesForget) is called.
func TestSourceWithZeroTargetsPersistsUntilForgotten(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	dir := t.TempDir()
	localDB, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = localDB.Close() })

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
		LocalDB:                localDB,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoID = "repo-a"

	require.NoError(t, s.ConnectRepo(ctx, repoID, env.Repository))

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	srcDir := testutil.TempDirectory(t)

	body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
		Path:   srcDir,
		Policy: &policy.Policy{},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repoID+"/sources", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

	src := env.LocalPathSourceInfo(srcDir)

	listSources := func() *serverapi.AllSourcesResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sources-all", nil)
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

		var resp serverapi.AllSourcesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

		return &resp
	}

	findGroup := func(resp *serverapi.AllSourcesResponse) *serverapi.SourceGroup {
		for _, g := range resp.Sources {
			if g.Source == src {
				return g
			}
		}

		return nil
	}

	// Unassign the source's only target, keeping its snapshots -- this must not make the source vanish.
	unassignBody, err := json.Marshal(serverapi.UnassignSourceRequest{Source: src, KeepSnapshots: true})
	require.NoError(t, err)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repoID+"/sources/unassign", bytes.NewReader(unassignBody))
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

	afterUnassign := findGroup(listSources())
	require.NotNil(t, afterUnassign, "the source must still be listed once its only target is unassigned")
	require.Empty(t, afterUnassign.Repos, "it has no targets right now, but it must not be nil/omitted")

	// Now actually delete the source -- this is the one thing that should make it disappear.
	forgetBody, err := json.Marshal(serverapi.ForgetSourceRequest{Source: src})
	require.NoError(t, err)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/sources/forget", bytes.NewReader(forgetBody))
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "%s", rec.Body.String())

	require.Nil(t, findGroup(listSources()), "forgetting the source must remove it from the list entirely")
}
