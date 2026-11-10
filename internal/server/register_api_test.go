package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
)

// TestRegisterAPIAliasesEveryRouteUnderRepoID is Stage 2 step 2's own test: registerAPI must register each
// path twice -- once exactly as given (the legacy path, still resolving LegacyRepoID via
// captureRequestContext, since it carries no {repoID}) and once nested under
// /api/v1/repos/{repoID}/... with the real id available via mux.Vars. Checked directly against mux's own
// route matching rather than a live HTTP round-trip, since auth/CSRF are irrelevant to whether the alias
// exists and routes correctly -- that's covered separately by the HTTP-layer capstone test.
func TestRegisterAPIAliasesEveryRouteUnderRepoID(t *testing.T) {
	m := mux.NewRouter()
	noop := func(http.ResponseWriter, *http.Request) {}

	registerAPI(m, "/api/v1/repo/status", noop, http.MethodGet)

	for _, tc := range []struct {
		name       string
		path       string
		wantRepoID string
	}{
		{"legacy path carries no repoID", "/api/v1/repo/status", ""},
		{"repo-scoped alias carries the real id", "/api/v1/repos/my-repo/repo/status", "my-repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)

			var match mux.RouteMatch
			require.True(t, m.Match(req, &match), "path should match a registered route")
			require.Equal(t, tc.wantRepoID, match.Vars["repoID"])
		})
	}

	// a method not registered for the path must not match either alias.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/my-repo/repo/status", nil)
	require.False(t, m.Match(req, &mux.RouteMatch{}), "unregistered method should not match")
}

// TestRegisterAPIDoesNotCollideWithAnExistingPathVariable confirms the {repoID} variable name doesn't
// collide with a path's own pre-existing variable (several real routes already use {id} for something
// else, e.g. /api/v1/exclusions/{id}) -- both must resolve independently out of mux.Vars.
func TestRegisterAPIDoesNotCollideWithAnExistingPathVariable(t *testing.T) {
	m := mux.NewRouter()
	noop := func(http.ResponseWriter, *http.Request) {}

	registerAPI(m, "/api/v1/exclusions/{id}", noop, http.MethodDelete)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/repos/my-repo/exclusions/some-rule-id", nil)

	var match mux.RouteMatch
	require.True(t, m.Match(req, &match))
	require.Equal(t, "my-repo", match.Vars["repoID"])
	require.Equal(t, "some-rule-id", match.Vars["id"])
}
