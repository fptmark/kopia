package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/snapshot"
)

func rulesOnlyServer(t *testing.T) (*Server, *rules.Store) {
	t.Helper()

	store, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	return &Server{rules: store}, store
}

// TestResolveEffectiveRulesPrecedence covers the fixed correctness bug: an explicitly respectUpstream=false
// bucket with zero rows of its own resolves to an EMPTY list, not to upstream's (the one real reason to
// turn the flag off on an otherwise-empty bucket) -- and that a more specific tier's own rows are evaluated
// AFTER its upstream's, so a Target/Source Include genuinely overrides a broader Exclude above it, the way
// fs/ignorefs.go's sequential, last-match-wins evaluation requires.
func TestResolveEffectiveRulesPrecedence(t *testing.T) {
	srv, store := rulesOnlyServer(t)
	si := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/data"}

	_, _, err := store.Add(rules.Rule{Pattern: "*.tmp"})
	require.NoError(t, err)

	// a Source-level Include with no rules of its own at Target, default respectUpstream=true: resolves
	// to Global's Exclude first, then the Source's own Include last -- so the Include actually wins.
	_, _, err = store.Add(rules.Rule{Source: "/data", Pattern: "keep.tmp", Type: rules.RuleInclude})
	require.NoError(t, err)

	got := srv.resolveEffectiveRules(si, "")
	require.Len(t, got, 2)
	require.Equal(t, rules.RuleExclude, got[0].EffectiveType(), "upstream (Global) resolves first")
	require.Equal(t, "*.tmp", got[0].Pattern)
	require.Equal(t, rules.RuleInclude, got[1].EffectiveType(), "the Source's own row comes last, so it wins")
	require.Equal(t, "keep.tmp", got[1].Pattern)

	lines := rules.ToKopiaLines(got)
	require.Equal(t, []string{"*.tmp", "!keep.tmp"}, lines, "the Include line comes after the Exclude it carves out of")

	// now turn respectUpstream off for the Source bucket with no rows of its own: must resolve to an
	// EMPTY list, not silently fall through to Global -- the bug this plan's self-review caught and fixed.
	store2, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	srv2 := &Server{rules: store2}

	_, _, err = store2.Add(rules.Rule{Pattern: "*.tmp"})
	require.NoError(t, err)
	require.NoError(t, store2.SetRespectsUpstream("/data", "", false))

	require.Empty(t, srv2.resolveEffectiveRules(si, ""))

	// a source on a target reads Global, then the Source template when it uses it, then its own rows --
	// unless the pair itself turns respectUpstream off.
	_, _, err = store.Add(rules.Rule{Source: "/data", RepoID: "repo1", Pattern: "repo1-only.tmp"})
	require.NoError(t, err)

	source := rules.TemplateRef{Level: rules.TemplateSource, Key: "/data"}
	require.NoError(t, store.AddTemplate(source, "/data", "repo1"))
	require.NoError(t, store.AddTemplate(source, "/data", "repo2"))

	withTarget := srv.resolveEffectiveRules(si, "repo1")
	require.Len(t, withTarget, 3)
	require.Equal(t, "repo1-only.tmp", withTarget[2].Pattern, "the Target's own row is last, highest precedence")

	require.NoError(t, store.SetRespectsUpstream("/data", "repo1", false))
	onlyOwn := srv.resolveEffectiveRules(si, "repo1")
	require.Len(t, onlyOwn, 1)
	require.Equal(t, "repo1-only.tmp", onlyOwn[0].Pattern)

	// a pair on a target with no rows of its own still sees the Source template and Global
	other := srv.resolveEffectiveRules(si, "repo2")
	require.Len(t, other, 2)

	// and one that does not use the Source template sees Global only
	require.Len(t, srv.resolveEffectiveRules(si, "repo3"), 1)
}
