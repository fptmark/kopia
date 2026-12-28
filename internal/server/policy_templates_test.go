package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// newPolicyTemplateServer is a minimal *Server with a real taskstore.Store attached as LocalDB --
// the template layers only ever touch s.options.LocalDB (for templates) and the rules store.
func newPolicyTemplateServer(t *testing.T) (*Server, *taskstore.Store) {
	t.Helper()

	dir := t.TempDir()

	db, err := taskstore.Open(dir+"/kopia-config.db", dir+"/kopia-ops.db", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return &Server{options: Options{LocalDB: db}}, db
}

func setTemplate(t *testing.T, db *taskstore.Store, level taskstore.PolicyTemplateLevel, key string, pol *policy.Policy) {
	t.Helper()

	b, err := json.Marshal(pol)
	require.NoError(t, err)
	require.NoError(t, db.SetPolicyTemplate(level, key, b, time.Now()))
}

func optInt(v int) *policy.OptionalInt {
	o := policy.OptionalInt(v)
	return &o
}

// connectedForTemplates registers the template layers of s on the test repository, the way ConnectRepo does.
func connectedForTemplates(t *testing.T, s *Server, id string, rep repo.Repository) {
	t.Helper()

	s.registerTemplateLayers(id, rep)
	t.Cleanup(func() { unregisterTemplateLayers(rep) })
}

func effectiveFor(ctx context.Context, t *testing.T, rep repo.Repository, path string) (*policy.Policy, *policy.Definition) {
	t.Helper()

	opts := rep.ClientOptions()
	eff, def, _, err := policy.GetEffectivePolicy(ctx, rep, snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: path})
	require.NoError(t, err)

	return eff, def
}

// TestAPairFollowsItsTemplatesWithoutAnyCopy is the by-reference contract: a template edited after a pair was
// set up reaches the pair at once, the most specific template used wins each field, taking a template off
// drops its values, and the pair's own policy still beats them all.
func TestAPairFollowsItsTemplatesWithoutAnyCopy(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	db := s.options.LocalDB
	connectedForTemplates(t, s, "repo-a", env.Repository)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	global.CompressionPolicy.CompressorName = "zstd"
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	srcTpl := &policy.Policy{}
	srcTpl.RetentionPolicy.KeepDaily = optInt(7)
	setTemplate(t, db, taskstore.PolicyTemplateSource, "/home", srcTpl)

	src := rules.TemplateRef{Level: rules.TemplateSource, Key: "/home"}

	// Global applies with no template chosen at all
	eff, def := effectiveFor(ctx, t, env.Repository, "/home")
	require.EqualValues(t, 30, *eff.RetentionPolicy.KeepDaily)
	require.Equal(t, rules.TemplateGlobal, def.RetentionPolicy.KeepDaily.UserName)

	require.NoError(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{src}))

	eff, def = effectiveFor(ctx, t, env.Repository, "/home")
	require.EqualValues(t, 7, *eff.RetentionPolicy.KeepDaily)
	require.Equal(t, rules.TemplateSource, def.RetentionPolicy.KeepDaily.UserName)
	require.Equal(t, "/home", def.RetentionPolicy.KeepDaily.Path)
	require.Equal(t, "zstd", string(eff.CompressionPolicy.CompressorName), "a setting only Global has still shows through")

	// edit the template: no propagate step
	srcTpl.RetentionPolicy.KeepDaily = optInt(8)
	setTemplate(t, db, taskstore.PolicyTemplateSource, "/home", srcTpl)

	eff, _ = effectiveFor(ctx, t, env.Repository, "/home")
	require.EqualValues(t, 8, *eff.RetentionPolicy.KeepDaily)

	// the pair's own policy beats every template, and nothing of a template was written into the repository
	own := &policy.Policy{}
	own.RetentionPolicy.KeepDaily = optInt(3)
	require.NoError(t, setDefinedPolicy(ctx, env, env.LocalPathSourceInfo("/home"), own))

	eff, def = effectiveFor(ctx, t, env.Repository, "/home")
	require.EqualValues(t, 3, *eff.RetentionPolicy.KeepDaily)
	require.Equal(t, "/home", def.RetentionPolicy.KeepDaily.Path)

	defined, err := policy.GetDefinedPolicy(ctx, env.Repository, env.LocalPathSourceInfo("/home"))
	require.NoError(t, err)
	require.Empty(t, defined.CompressionPolicy.CompressorName)

	// take the Source template off: Global's value is what is left once the own value goes too
	require.NoError(t, s.setPairTemplates("/home", "repo-a", nil))
	require.NoError(t, repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.RemovePolicy(ctx, w, env.LocalPathSourceInfo("/home"))
	}))

	eff, _ = effectiveFor(ctx, t, env.Repository, "/home")
	require.EqualValues(t, 30, *eff.RetentionPolicy.KeepDaily)
}

// TestAPairReadsItsRulesLiveFromTheTemplatesItUses checks the order the rules come in -- Global, Source, Target,
// then the pair's own, last one wins -- and that a template the pair does not use contributes nothing.
func TestAPairReadsItsRulesLiveFromTheTemplatesItUses(t *testing.T) {
	s := newGenerateTestServer(t)

	for _, r := range []rules.Rule{
		{Pattern: "*.tmp"},
		{Source: "/home", Pattern: "Downloads/"},
		{RepoID: "repo-a", Pattern: "*.zip"},
		{Source: "/home", RepoID: "repo-a", Pattern: "cache/"},
	} {
		r.Type = rules.RuleExclude
		_, _, err := s.rules.Add(r)
		require.NoError(t, err)
	}

	patterns := func() []string {
		var out []string

		for _, r := range s.resolveEffectiveRules(snapshot.SourceInfo{Path: "/home"}, "repo-a") {
			out = append(out, r.Pattern)
		}

		return out
	}

	require.Equal(t, []string{"*.tmp", "cache/"}, patterns(), "no template chosen: Global and the pair's own")

	source := rules.TemplateRef{Level: rules.TemplateSource, Key: "/home"}
	target := rules.TemplateRef{Level: rules.TemplateTarget, Key: "repo-a"}

	require.NoError(t, s.rules.AddTemplate(source, "/home", "repo-a"))
	require.Equal(t, []string{"*.tmp", "Downloads/", "cache/"}, patterns())

	require.NoError(t, s.rules.AddTemplate(target, "/home", "repo-a"))
	require.Equal(t, []string{"*.tmp", "Downloads/", "*.zip", "cache/"}, patterns())

	// a rule added to a template is seen at once, with nothing copied into the pair
	_, _, err := s.rules.Add(rules.Rule{Source: "/home", Pattern: "Movies/", Type: rules.RuleExclude})
	require.NoError(t, err)
	require.Equal(t, []string{"*.tmp", "Downloads/", "Movies/", "*.zip", "cache/"}, patterns())
	require.Len(t, s.rules.BucketRules("/home", "repo-a"), 1, "the pair holds only the rule typed on it")

	require.NoError(t, s.rules.DetachTemplate(source, "/home", "repo-a"))
	require.Equal(t, []string{"*.tmp", "*.zip", "cache/"}, patterns())
}
