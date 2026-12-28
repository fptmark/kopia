package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// fakeTemplates is a templateProvider with fixed content.
type fakeTemplates struct {
	templates map[rules.TemplateRef]*policy.Policy
	uses      []rules.TemplateRef
	lines     []string
}

func (f fakeTemplates) Template(ref rules.TemplateRef) (*policy.Policy, error) {
	if p, ok := f.templates[ref]; ok {
		cp := *p
		return &cp, nil
	}

	return &policy.Policy{}, nil
}

func (f fakeTemplates) Uses(_, _ string) []rules.TemplateRef { return f.uses }

func (f fakeTemplates) RuleLines(_ snapshot.SourceInfo, _ string) []string { return f.lines }

func keepDaily(n int) *policy.Policy {
	v := policy.OptionalInt(n)

	return &policy.Policy{RetentionPolicy: policy.RetentionPolicy{KeepDaily: &v}}
}

func TestEffectivePolicyMergesTemplatesAndSkipsTheRepositoryGlobal(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	rep := env.Repository.(repo.DirectRepository)

	opts := rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: "/data"}

	// the repository's own global policy sets a value that must NOT show up
	require.NoError(t, repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, policy.GlobalPolicySourceInfo, keepDaily(99))
	}))

	tpl := fakeTemplates{
		templates: map[rules.TemplateRef]*policy.Policy{
			{Level: rules.TemplateGlobal}:                 keepDaily(5),
			{Level: rules.TemplateSource, Key: "/data"}:   keepDaily(7),
			{Level: rules.TemplateTarget, Key: "target1"}: keepDaily(9),
		},
		uses:  []rules.TemplateRef{{Level: rules.TemplateSource, Key: "/data"}},
		lines: []string{"*.tmp"},
	}

	// nothing registered: the repository's own global policy is what applies
	eff, _, _, err := policy.GetEffectivePolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Equal(t, 99, int(*eff.RetentionPolicy.KeepDaily))

	policy.SetHierarchyExtender(rep.UniqueID(), templateLayers(tpl, "target1", opts.Hostname, opts.Username))
	t.Cleanup(func() { policy.SetHierarchyExtender(rep.UniqueID(), nil) })

	// the pair uses the Source template, not the Target one: Source (7) beats Global (5); 99 is ignored
	eff, def, _, err := policy.GetEffectivePolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Equal(t, 7, int(*eff.RetentionPolicy.KeepDaily))
	require.Equal(t, rules.TemplateSource, def.RetentionPolicy.KeepDaily.UserName)
	require.Equal(t, []string{"*.tmp"}, eff.FilesPolicy.IgnoreRules)

	// once it uses the Target template too, that one is most specific
	tpl.uses = append(tpl.uses, rules.TemplateRef{Level: rules.TemplateTarget, Key: "target1"})
	policy.SetHierarchyExtender(rep.UniqueID(), templateLayers(tpl, "target1", opts.Hostname, opts.Username))

	eff, def, _, err = policy.GetEffectivePolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Equal(t, 9, int(*eff.RetentionPolicy.KeepDaily))
	require.Equal(t, rules.TemplateTarget, def.RetentionPolicy.KeepDaily.UserName)

	// the pair's own policy beats every template
	require.NoError(t, repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, si, keepDaily(3))
	}))

	eff, _, _, err = policy.GetEffectivePolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Equal(t, 3, int(*eff.RetentionPolicy.KeepDaily))

	// a source of another host keeps the repository's policies
	other := snapshot.SourceInfo{Host: "somewhere-else", UserName: opts.Username, Path: "/data"}
	eff, _, _, err = policy.GetEffectivePolicy(ctx, env.Repository, other)
	require.NoError(t, err)
	require.Equal(t, 99, int(*eff.RetentionPolicy.KeepDaily))

	// the global read sees the Global template only
	eff, _, _, err = policy.GetEffectivePolicy(ctx, env.Repository, policy.GlobalPolicySourceInfo)
	require.NoError(t, err)
	require.Equal(t, 5, int(*eff.RetentionPolicy.KeepDaily))
}
