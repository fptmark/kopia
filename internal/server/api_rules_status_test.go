package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/exclusion"
	"github.com/kopia/kopia/internal/ignoreerr"
)

// rulesStatusServer has both stores set up, with the exclusion store already marked imported so
// handleRulesStatus's ensureExclusionsImported call is a no-op and needs no connected repo.
func rulesStatusServer(t *testing.T) *Server {
	t.Helper()

	s, _, dir := newHistoryServer(t)
	s.options.UIPreferencesFile = filepath.Join(dir, "ui-preferences.json")
	s.setupExclusions(context.Background())
	s.setupIgnoredErrors(context.Background())
	require.NotNil(t, s.exclusions)
	require.NotNil(t, s.ignored)

	_, err := s.exclusions.Import(nil, nil)
	require.NoError(t, err)

	return s
}

func TestRulesStatusReportsEveryCombination(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	for _, r := range []exclusion.Rule{
		{Pattern: "node_modules/"},                               // global, broad
		{Source: "/Users/me", Pattern: "/Config/settings.cache"}, // source, exact
		{Source: "/Users/me", Pattern: "/Shared/both.txt"},       // source, exact -- also ignored below
	} {
		_, _, err := s.exclusions.Add(r)
		require.NoError(t, err)
	}

	for _, r := range []ignoreerr.Rule{
		{Pattern: "*.log"}, // global, broad
		{Source: "/Users/me", Pattern: "/Notes/private.db"}, // source, exact
		{Source: "/Users/me", Pattern: "/Shared/both.txt"},  // source, exact -- also excluded above
	} {
		_, err := s.ignored.Add(r)
		require.NoError(t, err)
	}

	body := `{"source":"/Users/me","paths":[` +
		`{"path":"/Users/me/Documents/a.txt"},` +
		`{"path":"/Users/me/Config/settings.cache"},` +
		`{"path":"/Users/me/Projects/x/node_modules","isDir":true},` +
		`{"path":"/Users/me/Notes/private.db"},` +
		`{"path":"/Users/me/Logs/app.log"},` +
		`{"path":"/Users/me/Shared/both.txt"}` +
		`]}`

	out, apiErr := handleRulesStatus(ctx, rcFor(s, http.MethodPost, "/", body, nil))
	require.Nil(t, apiErr)

	byPath := map[string]ruleStatus{}
	for _, st := range out.(*rulesStatusResponse).Statuses {
		byPath[st.Path] = st
	}

	none := byPath["/Users/me/Documents/a.txt"]
	require.False(t, none.Excluded)
	require.False(t, none.Ignored)

	exclExact := byPath["/Users/me/Config/settings.cache"]
	require.True(t, exclExact.Excluded)
	require.True(t, exclExact.ExcludeExact)
	require.False(t, exclExact.Ignored)

	exclBroad := byPath["/Users/me/Projects/x/node_modules"]
	require.True(t, exclBroad.Excluded)
	require.False(t, exclBroad.ExcludeExact)
	require.False(t, exclBroad.Ignored)

	ignExact := byPath["/Users/me/Notes/private.db"]
	require.True(t, ignExact.Ignored)
	require.True(t, ignExact.IgnoreExact)
	require.False(t, ignExact.Excluded)

	ignBroad := byPath["/Users/me/Logs/app.log"]
	require.True(t, ignBroad.Ignored)
	require.False(t, ignBroad.IgnoreExact)
	require.False(t, ignBroad.Excluded)

	both := byPath["/Users/me/Shared/both.txt"]
	require.True(t, both.Excluded)
	require.True(t, both.ExcludeExact)
	require.True(t, both.Ignored)
	require.True(t, both.IgnoreExact)
}

func TestRulesStatusRejectsBadRequests(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	_, apiErr := handleRulesStatus(ctx, rcFor(s, http.MethodPost, "/", `{"paths":[{"path":"/a"}]}`, nil))
	require.NotNil(t, apiErr, "a source is required")

	_, apiErr = handleRulesStatus(ctx, rcFor(s, http.MethodPost, "/", `nope`, nil))
	require.NotNil(t, apiErr)
}

func TestRulesStatusWithNoPreferencesFileCoversNothing(t *testing.T) {
	s, _, _ := newHistoryServer(t)

	out, apiErr := handleRulesStatus(context.Background(), rcFor(s, http.MethodPost, "/", `{"source":"/Users/me","paths":[{"path":"/Users/me/a"}]}`, nil))
	require.Nil(t, apiErr)
	require.False(t, out.(*rulesStatusResponse).Statuses[0].Excluded)
	require.False(t, out.(*rulesStatusResponse).Statuses[0].Ignored)
}
