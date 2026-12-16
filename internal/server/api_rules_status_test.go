package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
)

// rulesStatusServer has both stores set up, with the exclusion store already marked imported so
// handleRulesStatus's ensureExclusionsImported call is a no-op and needs no connected repo.
func rulesStatusServer(t *testing.T) *Server {
	t.Helper()

	s, _, dir := newHistoryServer(t)
	s.options.LocalStateDir = dir
	s.setupRules(context.Background())
	require.NotNil(t, s.rules)

	_, err := s.rules.Import(nil, nil)
	require.NoError(t, err)

	return s
}

func TestRulesStatusReportsEveryCombination(t *testing.T) {
	s := rulesStatusServer(t)
	ctx := context.Background()

	for _, r := range []rules.Rule{
		{Pattern: "node_modules/"},                               // global, broad
		{Source: "/Users/me", Pattern: "/Config/settings.cache"}, // source, exact
		{Source: "/Users/me", Pattern: "/Shared/both.txt"},       // source, exact -- also ignored below
	} {
		_, _, err := s.rules.Add(r)
		require.NoError(t, err)
	}

	for _, r := range []rules.Rule{
		{Type: rules.RuleIgnore, Pattern: "*.log"},                                  // global, broad
		{Source: "/Users/me", Type: rules.RuleIgnore, Pattern: "/Notes/private.db"}, // source, exact
		{Source: "/Users/me", Type: rules.RuleIgnore, Pattern: "/Shared/both.txt"},  // source, exact -- also excluded above
	} {
		_, _, err := s.rules.Add(r)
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
