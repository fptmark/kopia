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
