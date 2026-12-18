package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// newGenerateTestServer gives the new handler both halves of Stage 2's engine (Rules and native policy
// fields) on one *Server, the way a real server always has both together.
func newGenerateTestServer(t *testing.T) *Server {
	t.Helper()

	rulesStore, err := rules.Open(t.TempDir(), time.Now)
	require.NoError(t, err)

	_, db := newPolicyTemplateServer(t)

	return &Server{rules: rulesStore, options: Options{LocalDB: db}}
}

func generateRequest(repoID, source string) requestContext {
	req := httptest.NewRequest("POST", "/api/v1/policy-templates/generate?source="+source, nil)
	return requestContext{req: req, repoID: repoID}
}

// TestHandlePolicyTemplatesGenerateCombinesRulesAndPolicyFieldsInOneCall is Stage 3 slice 1's own seam
// test: one HTTP action (what AssignReposDialog now calls instead of its old peer-copy picker) must drive
// both Stage 2 engines -- Backup Rules and native policy fields -- for the same (source, target) pair.
func TestHandlePolicyTemplatesGenerateCombinesRulesAndPolicyFieldsInOneCall(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)

	_, _, err := s.rules.Add(rules.Rule{Pattern: "*.tmp", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)

	b, err := json.Marshal(global)
	require.NoError(t, err)
	require.NoError(t, s.options.LocalDB.SetPolicyTemplate(taskstore.PolicyTemplateGlobal, "", b, time.Now()))

	rc := generateRequest("repo-a", "/home")
	rc.rep = env.Repository
	rc.srv = s

	out, apiErr := handlePolicyTemplatesGenerate(ctx, rc)
	require.Nil(t, apiErr)

	resp, ok := out.(*generateSTResponse)
	require.True(t, ok)
	require.ElementsMatch(t, []string{"retention.keepDaily"}, resp.PolicyFields)

	si := env.LocalPathSourceInfo("/home")
	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 30, *pol.RetentionPolicy.KeepDaily)
	require.Contains(t, pol.FilesPolicy.IgnoreRules, "*.tmp")
}

func TestHandlePolicyTemplatesGenerateRejectsAMissingSource(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)

	rc := generateRequest("repo-a", "")
	rc.rep = env.Repository
	rc.srv = s

	_, apiErr := handlePolicyTemplatesGenerate(ctx, rc)
	require.NotNil(t, apiErr)
}

// TestPropagateTemplateReachesAssignedGeneratedPairsOnly runs the fan-out over two separate repos. The
// template is empty when the pairs are generated, so nothing but the generated marker identifies them.
func TestPropagateTemplateReachesAssignedGeneratedPairsOnly(t *testing.T) {
	ctx, envA := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	_, envB := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	s := newGenerateTestServer(t)
	s.repos = map[string]*connectedRepo{
		"repo-a": {id: "repo-a", rep: envA.Repository},
		"repo-b": {id: "repo-b", rep: envB.Repository},
	}

	db := s.options.LocalDB
	home := envA.LocalPathSourceInfo("/home")
	apps := envA.LocalPathSourceInfo("/apps")

	for _, a := range []struct {
		repoID   string
		src      snapshot.SourceInfo
		generate bool
	}{
		{"repo-a", home, true},
		{"repo-b", home, true},
		{"repo-a", apps, false}, // assigned, never generated
	} {
		require.NoError(t, db.AssignSource(a.repoID, a.src))

		if !a.generate {
			continue
		}

		rc := generateRequest(a.repoID, a.src.Path)
		rc.rep, rc.srv = s.repos[a.repoID].rep, s

		_, apiErr := handlePolicyTemplatesGenerate(ctx, rc)
		require.Nil(t, apiErr)
	}

	_, err := s.rules.Generate("/gone", "repo-a") // generated, no longer assigned
	require.NoError(t, err)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(12)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)
	_, _, err = s.rules.Add(rules.Rule{Pattern: "*.late"})
	require.NoError(t, err)

	results, err := s.PropagateTemplate(ctx, rules.TemplateGlobal, "")
	require.NoError(t, err)
	require.Len(t, results, 2)

	for _, r := range results {
		require.Equal(t, "/home", r.Source)
		require.Empty(t, r.RulesError)
		require.Empty(t, r.PolicyError)

		pol, err := policy.GetDefinedPolicy(ctx, s.repos[r.RepoID].rep, home)
		require.NoError(t, err)
		require.EqualValues(t, 12, *pol.RetentionPolicy.KeepDaily)
		require.Contains(t, pol.FilesPolicy.IgnoreRules, "*.late")
	}

	// a Target template reaches only its own repo, and a cleared pair drops out
	results, err = s.PropagateTemplate(ctx, rules.TemplateTarget, "repo-b")
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "repo-b", results[0].RepoID)

	require.NoError(t, s.forgetGenerated(home, "repo-b"))

	results, err = s.PropagateTemplate(ctx, rules.TemplateSource, "/home")
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "repo-a", results[0].RepoID)

	// a disconnected target is reported, not silently skipped
	delete(s.repos, "repo-a")

	results, err = s.PropagateTemplate(ctx, rules.TemplateGlobal, "")
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.NotEmpty(t, results[0].RulesError)
}

func TestValidateTemplateLevel(t *testing.T) {
	require.Nil(t, validateTemplateLevel("global", ""))
	require.Nil(t, validateTemplateLevel("source", "/home"))
	require.Nil(t, validateTemplateLevel("target", "repo-a"))
	require.NotNil(t, validateTemplateLevel("global", "x"))
	require.NotNil(t, validateTemplateLevel("source", ""))
	require.NotNil(t, validateTemplateLevel("target", ""))
	require.NotNil(t, validateTemplateLevel("repo", "x"))
}
