package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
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

func TestValidateTemplateLevel(t *testing.T) {
	require.Nil(t, validateTemplateLevel("global", ""))
	require.Nil(t, validateTemplateLevel("source", "/home"))
	require.Nil(t, validateTemplateLevel("target", "repo-a"))
	require.NotNil(t, validateTemplateLevel("global", "x"))
	require.NotNil(t, validateTemplateLevel("source", ""))
	require.NotNil(t, validateTemplateLevel("target", ""))
	require.NotNil(t, validateTemplateLevel("repo", "x"))
}

func templateRequest(level, key, body string) requestContext {
	rc := requestContext{repoID: "repo-a"}
	q := url.Values{"level": {level}, "key": {key}}
	rc.req = httptest.NewRequest(http.MethodPut, "/api/v1/policy-templates?"+q.Encode(), nil)
	rc.body = []byte(body)

	return rc
}

func TestPolicyTemplatePutThenGet(t *testing.T) {
	ctx := context.Background()
	s := newGenerateTestServer(t)

	put := templateRequest("source", "/home/", `{"retention":{"keepDaily":7},"files":{"ignore":["x"],"maxFileSize":5}}`)
	put.srv = s
	_, apiErr := handlePolicyTemplatesPut(ctx, put)
	require.Nil(t, apiErr)

	get := templateRequest("source", "/home", "")
	get.srv = s
	res, apiErr := handlePolicyTemplatesGet(ctx, get)
	require.Nil(t, apiErr)

	got, ok := res.(*templateResponse)
	require.True(t, ok)
	require.EqualValues(t, 7, *got.Policy.RetentionPolicy.KeepDaily)
	require.EqualValues(t, 5, got.Policy.FilesPolicy.MaxFileSize)
	require.Empty(t, got.Policy.FilesPolicy.IgnoreRules)
	require.Empty(t, got.Targets)

	// only the global template may limit parallel snapshots
	const parallel = `{"upload":{"maxParallelSnapshots":2}}`

	bad := templateRequest("target", "repo-a", parallel)
	bad.srv = s
	_, apiErr = handlePolicyTemplatesPut(ctx, bad)
	require.NotNil(t, apiErr)

	good := templateRequest("global", "", parallel)
	good.srv = s
	_, apiErr = handlePolicyTemplatesPut(ctx, good)
	require.Nil(t, apiErr)
}

func TestRestoringATargetTemplateRuleKeepsItsTarget(t *testing.T) {
	s := newGenerateTestServer(t)

	r, _, err := s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.tmp"})
	require.NoError(t, err)

	_, _, err = s.rules.Remove(r.ID)
	require.NoError(t, err)

	restored, ok, err := s.restoreRule(r.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "repo-a", restored.RepoID)
}
