package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
)

// newRulesServer is a minimal *Server with just a rules.Store attached -- generateSTRules/propagateSTRules
// and the applyExclusions they call only ever touch s.rules, never s.repos or any other Options-derived
// field, so there is no need for the full server.New/ConnectRepo machinery here.
func newRulesServer(t *testing.T) *Server {
	t.Helper()

	store, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	return &Server{rules: store}
}

// TestGenerateSTRulesWritesTheCombinedTemplateIntoTheRealPolicy is Stage 2's end-to-end seam test:
// generateSTRules must not just update internal/rules' own bucket, it must push the combined result into
// the concrete repo's real native policy -- the same thing a propagate later does, and the same thing the
// GUI's "effective rules" view and Kopia's own snapshotter both actually read.
func TestGenerateSTRulesWritesTheCombinedTemplateIntoTheRealPolicy(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newRulesServer(t)

	_, _, err := s.rules.Add(rules.Rule{Pattern: "*.tmp"}) // Global
	require.NoError(t, err)
	_, _, err = s.rules.Add(rules.Rule{Source: "/home", Pattern: "Downloads/"}) // Source template
	require.NoError(t, err)
	_, _, err = s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.zip"}) // Target template
	require.NoError(t, err)

	changes, err := s.generateSTRules(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)
	require.Len(t, changes, 1)

	si := env.LocalPathSourceInfo("/home")

	have, err := definedIgnore(ctx, env.Repository, si)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"*.tmp", "Downloads/", "*.zip"}, have)

	// a different repo's own generated policy stays independent -- /home assigned to repo-b never sees
	// repo-a's Target template.
	_, err = s.generateSTRules(ctx, env.Repository, "/home", "repo-b")
	require.NoError(t, err)

	bucket := s.rules.BucketRules("/home", "repo-b")
	var patterns []string
	for _, r := range bucket {
		patterns = append(patterns, r.Pattern)
	}
	require.ElementsMatch(t, []string{"*.tmp", "Downloads/"}, patterns)
}

// TestPropagateSTRulesPushesOnlyTheChangedTemplate guards that a propagate re-applies exactly the one
// template it names and still ends up live in the real policy, leaving the rest of the generated bucket
// (here, the Global-sourced pattern) untouched.
func TestPropagateSTRulesPushesOnlyTheChangedTemplate(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newRulesServer(t)

	_, _, err := s.rules.Add(rules.Rule{Pattern: "*.tmp"})
	require.NoError(t, err)
	_, _, err = s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.zip"})
	require.NoError(t, err)

	_, err = s.generateSTRules(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)

	// the Target template's content changes
	old := s.rules.BucketRules("", "repo-a")[0]
	_, _, err = s.rules.Remove(old.ID)
	require.NoError(t, err)
	_, _, err = s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.bak"})
	require.NoError(t, err)

	changes, err := s.propagateSTRules(ctx, env.Repository, rules.TemplateTarget, "repo-a", "/home", "repo-a")
	require.NoError(t, err)
	require.Len(t, changes, 1)

	si := env.LocalPathSourceInfo("/home")

	have, err := definedIgnore(ctx, env.Repository, si)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"*.tmp", "*.bak"}, have)
}
