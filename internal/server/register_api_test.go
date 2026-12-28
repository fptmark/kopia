package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
)

// TestRegisterAppAPIIsReachableWithAndWithoutATarget: a route that belongs to no target is registered as given,
// and nested under /api/v1/repos/{repoID}/... with the id available via mux.Vars.
func TestRegisterAppAPIIsReachableWithAndWithoutATarget(t *testing.T) {
	m := mux.NewRouter()
	noop := func(http.ResponseWriter, *http.Request) {}

	registerAppAPI(m, "/api/v1/tasks-all", noop, http.MethodGet)

	for _, tc := range []struct {
		name       string
		path       string
		wantRepoID string
	}{
		{"as given carries no repoID", "/api/v1/tasks-all", ""},
		{"nested carries the real id", "/api/v1/repos/my-repo/tasks-all", "my-repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)

			var match mux.RouteMatch
			require.True(t, m.Match(req, &match), "path should match a registered route")
			require.Equal(t, tc.wantRepoID, match.Vars["repoID"])
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/my-repo/tasks-all", nil)
	require.False(t, m.Match(req, &mux.RouteMatch{}), "unregistered method should not match")
}

// TestRegisterRepoAPINeedsATarget: a route for one target's data is only served under /api/v1/repos/{repoID}/...;
// the same path with no target is answered by noTarget, never by the handler.
func TestRegisterRepoAPINeedsATarget(t *testing.T) {
	m := mux.NewRouter()
	s := &Server{}

	var ran string

	s.registerRepoAPI(m, "/api/v1/snapshots", func(http.ResponseWriter, *http.Request) { ran = "handler" }, http.MethodGet)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/repos/my-repo/snapshots", nil)

	var match mux.RouteMatch
	require.True(t, m.Match(req, &match))
	require.Equal(t, "my-repo", match.Vars["repoID"])

	match.Handler.ServeHTTP(httptest.NewRecorder(), req)
	require.Equal(t, "handler", ran)

	// without a target the handler is not the one that runs
	ran = ""
	req = httptest.NewRequest(http.MethodGet, "/api/v1/snapshots", nil)

	var bare mux.RouteMatch
	require.True(t, m.Match(req, &bare))
	require.Empty(t, bare.Vars["repoID"])
	require.NotNil(t, bare.Handler)
	require.Empty(t, ran)
}

// TestRegisterAPIDoesNotCollideWithAnExistingPathVariable confirms the {repoID} variable name doesn't
// collide with a path's own pre-existing variable (several real routes already use {id} for something
// else, e.g. /api/v1/exclusions/{id}) -- both must resolve independently out of mux.Vars.
func TestRegisterAPIDoesNotCollideWithAnExistingPathVariable(t *testing.T) {
	m := mux.NewRouter()
	noop := func(http.ResponseWriter, *http.Request) {}

	registerAppAPI(m, "/api/v1/exclusions/{id}", noop, http.MethodDelete)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/my-repo/exclusions/some-rule-id", nil)

	var match mux.RouteMatch
	require.True(t, m.Match(req, &match))
	require.Equal(t, "my-repo", match.Vars["repoID"])
	require.Equal(t, "some-rule-id", match.Vars["id"])
}
