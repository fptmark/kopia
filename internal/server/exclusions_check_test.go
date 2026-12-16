package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func TestExclusionHealthCheckWaitsForTheRulesToBeApplied(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	home := env.LocalPathSourceInfo("/home")

	require.NoError(t, repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{Purpose: "Test"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		g := &policy.Policy{}
		g.FilesPolicy.IgnoreRules = []string{"node_modules/"}

		if err := policy.SetPolicy(ctx, w, policy.GlobalPolicySourceInfo, g); err != nil {
			return err
		}

		h := &policy.Policy{}
		h.FilesPolicy.IgnoreRules = []string{"/milo.db-wal"}

		return policy.SetPolicy(ctx, w, home, h)
	}))

	store, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	srv := &Server{rules: store}

	// nothing is set up yet: no check
	_, ok := srv.exclusionCheck(ctx, LegacyRepoID, env.Repository)
	require.False(t, ok)

	require.NoError(t, srv.ensureExclusionsImported(ctx, LegacyRepoID, env.Repository))

	// /home does not follow the global rule, but nothing has been applied, so that is not a failure
	c, ok := srv.exclusionCheck(ctx, LegacyRepoID, env.Repository)
	require.True(t, ok)
	require.True(t, c.OK, c.Detail)
	require.Contains(t, c.Detail, "not applied")

	_, err = srv.applyExclusions(ctx, env.Repository, LegacyRepoID, []snapshot.SourceInfo{home}, true)
	require.NoError(t, err)

	c, _ = srv.exclusionCheck(ctx, LegacyRepoID, env.Repository)
	require.True(t, c.OK, c.Detail)
	require.Contains(t, c.Detail, "in force")

	// once applied, a policy that drifts away from the rules is a problem
	g, err := policy.GetDefinedPolicy(ctx, env.Repository, policy.GlobalPolicySourceInfo)
	require.NoError(t, err)

	g.FilesPolicy.IgnoreRules = nil

	require.NoError(t, repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{Purpose: "Test"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, policy.GlobalPolicySourceInfo, g)
	}))

	c, _ = srv.exclusionCheck(ctx, LegacyRepoID, env.Repository)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "the global policy doesn't match the Ignores rules")
	require.Len(t, c.ExclusionDrift, 1)
	require.Equal(t, "global", c.ExclusionDrift[0].Target)
	require.Equal(t, []string{"node_modules/"}, c.ExclusionDrift[0].Missing)
}

// TestExclusionDriftIgnoresTargetLevelRulesCorrectlyApplied is a regression test: exclusionDriftReport
// used to compare a source's actual policy (which legitimately includes this repo's own Target-level
// rules, since pushRulesToAssignedRepos writes them there) against store.NetPatterns, which never looks at
// Target rows at all -- so a correctly-applied Target rule permanently showed up as "extra" drift that no
// Fix could ever resolve.
func TestExclusionDriftIgnoresTargetLevelRulesCorrectlyApplied(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	home := env.LocalPathSourceInfo("/home")

	store, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	srv := &Server{rules: store}

	require.NoError(t, srv.ensureExclusionsImported(ctx, LegacyRepoID, env.Repository))

	_, _, err = store.Add(rules.Rule{Source: home.Path, RepoID: LegacyRepoID, Type: rules.RuleExclude, Pattern: "*.jpg"})
	require.NoError(t, err)

	_, err = srv.applyExclusions(ctx, env.Repository, LegacyRepoID, []snapshot.SourceInfo{home}, true)
	require.NoError(t, err)

	c, ok := srv.exclusionCheck(ctx, LegacyRepoID, env.Repository)
	require.True(t, ok)
	require.True(t, c.OK, c.Detail)
	require.Empty(t, c.ExclusionDrift)
}
