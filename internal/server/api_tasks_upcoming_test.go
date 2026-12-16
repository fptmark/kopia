package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// TestUpcomingTasksAcrossConnectedRepos proves the fix for a real bug: handleTasksUpcoming used to call
// rc.srv.snapshotAllSourceManagers(rc.repoID), scoped to whichever one repo the un-aliased
// /api/v1/tasks/upcoming request resolved to (the legacy repo) -- so a source assigned to several targets
// only ever showed one target's upcoming schedule, silently. It must now cover every connected repo and
// tag each entry with the repo it belongs to.
func TestUpcomingTasksAcrossConnectedRepos(t *testing.T) {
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

	// Deliberately the same source path on both repos -- same real-world shape as this machine's own
	// Downloads source, assigned to several targets.
	path := strings.TrimRight(os.TempDir(), "/")

	createSource := func(url string, intervalSeconds int64) {
		body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
			Path: path,
			Policy: &policy.Policy{
				SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: intervalSeconds},
			},
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", url, rec.Body.String())
	}

	// Different intervals on each repo, same as two targets with independently-set schedules.
	createSource("/api/v1/repos/"+repoAID+"/sources", 3600)
	createSource("/api/v1/repos/"+repoBID+"/sources", 7200)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/upcoming?limit=50", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp serverapi.UpcomingTasksResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	byRepo := map[string]int{}
	for _, task := range resp.Tasks {
		require.Equal(t, "Snapshot", task.Kind)
		require.Equal(t, path, task.Source.Path)
		byRepo[task.RepoID]++
	}

	require.NotZero(t, byRepo[repoAID], "repo A's own upcoming snapshot for this source must be reported, not silently dropped")
	require.NotZero(t, byRepo[repoBID], "repo B's own upcoming snapshot for this source must be reported too -- this is the bug: it used to only ever see one repo")
}

// TestUpcomingTasksFiltersByKindSourceRepo proves the kind/source/repoId query params (added so the Tasks
// page's Future tab can offer the same Kind/Source/Target filter row as its History tab) each narrow the
// result on their own, matching exactly -- same params History's /api/v1/tasks(-all) already accepts.
func TestUpcomingTasksFiltersByKindSourceRepo(t *testing.T) {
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

	pathA := t.TempDir()
	pathB := t.TempDir()

	// Both sources only ever produce Snapshot entries here -- a Verify entry needs a completed snapshot to
	// exist first (naturalVerifyTask: "nothing to verify yet"), out of scope for this test -- but that's
	// still enough to prove the exact-match Kind filter actually narrows instead of being ignored.
	newSourceBody := func(path string) []byte {
		body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
			Path:   path,
			Policy: &policy.Policy{SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 3600}},
		})
		require.NoError(t, err)

		return body
	}

	bodyA := newSourceBody(pathA)
	bodyB := newSourceBody(pathB)

	for _, c := range []struct {
		url  string
		body []byte
	}{
		{"/api/v1/repos/" + repoAID + "/sources", bodyA},
		{"/api/v1/repos/" + repoBID + "/sources", bodyB},
	} {
		req := httptest.NewRequest(http.MethodPost, c.url, bytes.NewReader(c.body))
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", c.url, rec.Body.String())
	}

	get := func(query string) serverapi.UpcomingTasksResponse {
		t.Helper()

		req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/upcoming?limit=50&"+query, nil)
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var resp serverapi.UpcomingTasksResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

		return resp
	}

	byRepo := get("repoId=" + repoAID)
	for _, task := range byRepo.Tasks {
		require.Equal(t, repoAID, task.RepoID)
	}
	require.NotEmpty(t, byRepo.Tasks)

	byKind := get("kind=Snapshot")
	for _, task := range byKind.Tasks {
		require.Equal(t, "Snapshot", task.Kind)
	}
	require.NotEmpty(t, byKind.Tasks)

	noKind := get("kind=Verify")
	require.Empty(t, noKind.Tasks, "neither source has a completed snapshot yet, so no Verify can be due")

	all := get("")

	var sourceA snapshot.SourceInfo

	for _, task := range all.Tasks {
		if task.Source.Path == pathA {
			sourceA = task.Source
			break
		}
	}

	require.NotEmpty(t, sourceA.Path, "fixture sanity: pathA's source must actually appear unfiltered")

	bySource := get("source=" + url.QueryEscape(sourceA.String()))

	for _, task := range bySource.Tasks {
		require.Equal(t, pathA, task.Source.Path)
	}
	require.NotEmpty(t, bySource.Tasks)
}

// TestUpcomingTasksSkipsDisconnectedRepo proves a source assigned only to a disconnected repo produces no
// upcoming entries (nothing to query a disconnected repo's policy against), rather than erroring the
// whole request -- same tolerance handleSourcesAllList already has for a disconnected legacy repo.
func TestUpcomingTasksSkipsDisconnectedRepo(t *testing.T) {
	ctx, envA := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s, err := New(ctx, &Options{
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		DisableCSRFTokenChecks: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })

	const repoAID = "repo-a"

	require.NoError(t, s.ConnectRepo(ctx, repoAID, envA.Repository))

	m := mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	path := strings.TrimRight(os.TempDir(), "/")

	body, err := json.Marshal(serverapi.CreateSnapshotSourceRequest{
		Path:   path,
		Policy: &policy.Policy{SchedulingPolicy: policy.SchedulingPolicy{IntervalSeconds: 3600}},
	})
	require.NoError(t, err)

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repoAID+"/sources", bytes.NewReader(body))
	createRec := httptest.NewRecorder()
	m.ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusOK, createRec.Code, createRec.Body.String())

	require.NoError(t, s.DisconnectRepo(ctx, repoAID))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/upcoming?limit=50", nil)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, "a disconnected repo must not make the whole request error out with NOT_CONNECTED: %s", rec.Body.String())

	var resp serverapi.UpcomingTasksResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Empty(t, resp.Tasks, "a disconnected repo's sources have nothing to report")
}
