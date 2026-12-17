package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot/policy"
)

// newPolicyTemplateServer is a minimal *Server with a real taskstore.Store attached as LocalDB --
// syncSTPolicyFields only ever touches s.options.LocalDB (for templates and provenance) and the repo
// passed to it directly (for the real policy), never any other Options-derived field.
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

// TestGenerateSTPolicyMergesAllThreeLevelsMostSpecificWins is Stage 2 slice 2's main contract: Generate
// merges Global, the source's own Source template, and the repo's own Target template -- most specific
// (Target) wins a field more than one level sets -- writes the result into the concrete source/target's
// real native policy, and records which level wrote each touched field.
func TestGenerateSTPolicyMergesAllThreeLevelsMostSpecificWins(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, db := newPolicyTemplateServer(t)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	global.CompressionPolicy.CompressorName = "zstd"
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	sourceTpl := &policy.Policy{}
	sourceTpl.SchedulingPolicy.IntervalSeconds = 1800
	setTemplate(t, db, taskstore.PolicyTemplateSource, "/home", sourceTpl)

	target := &policy.Policy{}
	target.RetentionPolicy.KeepDaily = optInt(7) // overrides Global's 30
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", target)

	touched, err := s.GenerateSTPolicy(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"retention.keepDaily", "compression.compressorName", "scheduling.intervalSeconds"}, touched)

	si := env.LocalPathSourceInfo("/home")
	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 7, *pol.RetentionPolicy.KeepDaily, "Target's own value wins over Global's")
	require.EqualValues(t, "zstd", pol.CompressionPolicy.CompressorName)
	require.EqualValues(t, 1800, pol.SchedulingPolicy.IntervalSeconds)

	sources, err := db.PolicyFieldSources("repo-a", "/home")
	require.NoError(t, err)

	byField := map[string]taskstore.PolicyFieldSource{}
	for _, f := range sources {
		byField[f.Field] = f
	}

	require.Equal(t, taskstore.PolicyTemplateTarget, byField["retention.keepDaily"].TemplateLevel)
	require.Equal(t, "repo-a", byField["retention.keepDaily"].TemplateKey)
	require.Equal(t, taskstore.PolicyTemplateGlobal, byField["compression.compressorName"].TemplateLevel)
	require.Equal(t, taskstore.PolicyTemplateSource, byField["scheduling.intervalSeconds"].TemplateLevel)
	require.Equal(t, "/home", byField["scheduling.intervalSeconds"].TemplateKey)
}

// TestGenerateSTPolicySkipsFieldsKopiaForbidsAtPathLevel guards a real Kopia constraint discovered while
// building this: upload.maxParallelSnapshots can only be set at Global, host or user@host level, never on
// a path policy (see ValidateUploadPolicy) -- and every concrete source/target policy this engine writes
// is a path policy by definition. A template that sets it must be silently skipped for that field, not
// fail the whole sync.
func TestGenerateSTPolicySkipsFieldsKopiaForbidsAtPathLevel(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, db := newPolicyTemplateServer(t)

	global := &policy.Policy{}
	global.UploadPolicy.MaxParallelSnapshots = optInt(2)
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	touched, err := s.GenerateSTPolicy(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)
	require.Equal(t, []string{"retention.keepDaily"}, touched)

	si := env.LocalPathSourceInfo("/home")
	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Nil(t, pol.UploadPolicy.MaxParallelSnapshots)

	sources, err := db.PolicyFieldSources("repo-a", "/home")
	require.NoError(t, err)

	for _, f := range sources {
		require.NotEqual(t, "upload.maxParallelSnapshots", f.Field)
	}
}

// TestGenerateSTPolicyLeavesManualFieldsAlone guards the other half of the contract: a field the user set
// directly on the concrete source/target (no template provenance) must survive Generate untouched, even
// though Generate touches every template-attributed field in the same policy object.
func TestGenerateSTPolicyLeavesManualFieldsAlone(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, db := newPolicyTemplateServer(t)

	si := env.LocalPathSourceInfo("/home")
	manual := &policy.Policy{}
	manual.SchedulingPolicy.IntervalSeconds = 3600
	require.NoError(t, policy.SetPolicy(ctx, env.RepositoryWriter, si, manual))
	require.NoError(t, env.RepositoryWriter.Flush(ctx))

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	_, err := s.GenerateSTPolicy(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)

	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 3600, pol.SchedulingPolicy.IntervalSeconds, "the manual field must survive")
	require.EqualValues(t, 30, *pol.RetentionPolicy.KeepDaily, "the templated field is still applied")
}

// TestPropagateSTPolicySyncsOnlyTheChangedLevelAndLetsAnUnderlyingLevelShowThrough covers both halves of a
// single-level propagate: a field the Target template still sets gets refreshed to its new value, and a
// field the Target template used to set but no longer does falls back to whatever Global/Source
// contribute now (re-tagged to match), not left stuck at the stale Target value.
func TestPropagateSTPolicySyncsOnlyTheChangedLevelAndLetsAnUnderlyingLevelShowThrough(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, db := newPolicyTemplateServer(t)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	global.CompressionPolicy.CompressorName = "zstd"
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	target := &policy.Policy{}
	target.RetentionPolicy.KeepDaily = optInt(7)
	target.CompressionPolicy.CompressorName = "s2"
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", target)

	_, err := s.GenerateSTPolicy(ctx, env.Repository, "/home", "repo-a")
	require.NoError(t, err)

	// the Target template changes: compression is removed (so Global's own value should show through),
	// retention.keepDaily changes
	target2 := &policy.Policy{}
	target2.RetentionPolicy.KeepDaily = optInt(14)
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", target2)

	touched, err := s.PropagateSTPolicy(ctx, env.Repository, rules.TemplateTarget, "repo-a", "/home", "repo-a")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"retention.keepDaily", "compression.compressorName"}, touched)

	si := env.LocalPathSourceInfo("/home")
	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 14, *pol.RetentionPolicy.KeepDaily, "refreshed to the Target template's new value")
	require.EqualValues(t, "zstd", pol.CompressionPolicy.CompressorName, "Target no longer overrides this, so Global's own value shows through")

	sources, err := db.PolicyFieldSources("repo-a", "/home")
	require.NoError(t, err)

	byField := map[string]taskstore.PolicyFieldSource{}
	for _, f := range sources {
		byField[f.Field] = f
	}

	require.Equal(t, taskstore.PolicyTemplateTarget, byField["retention.keepDaily"].TemplateLevel)
	require.Equal(t, taskstore.PolicyTemplateGlobal, byField["compression.compressorName"].TemplateLevel, "re-tagged to Global, the level that actually won it now")
}
