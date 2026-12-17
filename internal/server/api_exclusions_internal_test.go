package server

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
)

// TestResolveLevelRepoIsTheTargetTemplate guards the new "repo" level: a Target template rule has no
// Source (shared by every source backed up to that repo), and -- like "target" -- always takes its
// RepoID from the request's own {repoID} alias, never the body.
func TestResolveLevelRepoIsTheTargetTemplate(t *testing.T) {
	rc := requestContext{repoID: "s3"}

	source, repoID, ruleType, err := resolveLevel(rc, exclusionRuleRequest{Level: "repo", Pattern: "*.zip"})
	require.NoError(t, err)
	require.Empty(t, source)
	require.Equal(t, "s3", repoID)
	require.Equal(t, rules.RuleExclude, ruleType)

	_, _, _, err = resolveLevel(rc, exclusionRuleRequest{Level: "repo", Source: "/home", Pattern: "*.zip"})
	require.Error(t, err, "a target-template rule has no source")
}
