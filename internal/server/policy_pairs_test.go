package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func pairRequest(srv *Server, method, path string, q url.Values, body string) requestContext {
	req := httptest.NewRequest(method, path+"?"+q.Encode(), nil)

	return requestContext{req: req, srv: srv, body: []byte(body)}
}

func TestSetPairTemplatesChecksWhatAPairMayUseAndAlwaysKeepsGlobal(t *testing.T) {
	s := newGenerateTestServer(t)
	db := s.options.LocalDB

	src := &policy.Policy{}
	src.RetentionPolicy.KeepDaily = optInt(7)
	setTemplate(t, db, taskstore.PolicyTemplateSource, "/home", src)

	g := rules.TemplateRef{Level: rules.TemplateGlobal}
	sr := rules.TemplateRef{Level: rules.TemplateSource, Key: "/home"}

	// a pair may use only its own source's and its own target's templates, and only ones that exist
	require.Error(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateTarget, Key: "repo-b"}}))
	require.Error(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateSource, Key: "/elsewhere"}}))
	require.Error(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateTarget, Key: "repo-a"}}), "that Target template was never created")

	require.NoError(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{sr}))
	require.Equal(t, []rules.TemplateRef{g, sr}, s.rules.AppliedTemplates("/home", "repo-a"), "Global applies without being asked for")

	require.NoError(t, s.setPairTemplates("/home", "repo-a", nil))
	require.Equal(t, []rules.TemplateRef{g}, s.rules.AppliedTemplates("/home", "repo-a"), "Global cannot be taken off")
}

func TestTemplateCrudNeverRemovesGlobalAndTakesARemovedTemplateOffItsPairs(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	db := s.options.LocalDB

	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "repo-a", DisplayName: "A", ConfigFile: "x"}))

	q := url.Values{"level": {"target"}, "key": {"repo-a"}}

	_, apiErr := handlePolicyTemplatesCreate(ctx, pairRequest(s, http.MethodPost, "/api/v1/policy-templates", q, ""))
	require.Nil(t, apiErr)

	_, apiErr = handlePolicyTemplatesCreate(ctx, pairRequest(s, http.MethodPost, "/api/v1/policy-templates", q, ""))
	require.NotNil(t, apiErr, "creating one twice is refused")

	_, apiErr = handlePolicyTemplatesCreate(ctx, pairRequest(s, http.MethodPost, "/api/v1/policy-templates",
		url.Values{"level": {"target"}, "key": {"no-such-target"}}, ""))
	require.NotNil(t, apiErr)

	_, apiErr = handlePolicyTemplatesDelete(ctx, pairRequest(s, http.MethodDelete, "/api/v1/policy-templates", url.Values{"level": {"global"}}, ""))
	require.NotNil(t, apiErr, "the Global template cannot be removed")

	list, err := s.listTemplates()
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, rules.TemplateGlobal, list[0].Level)
	require.Equal(t, rules.TemplateTarget, list[1].Level)

	// a pair uses it; removing the template takes it off the pair
	tgt := &policy.Policy{}
	tgt.RetentionPolicy.KeepWeekly = optInt(5)
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", tgt)
	_, _, err = s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.zip", AddedBy: rules.AddedManual})
	require.NoError(t, err)

	home := env.LocalPathSourceInfo("/home")
	require.NoError(t, db.AssignSource("repo-a", home))

	ref := rules.TemplateRef{Level: rules.TemplateTarget, Key: "repo-a"}
	require.NoError(t, s.setPairTemplates("/home", "repo-a", []rules.TemplateRef{ref}))

	list, err = s.listTemplates()
	require.NoError(t, err)
	require.Len(t, list[1].Pairs, 1)

	out, apiErr := handlePolicyTemplatesDelete(ctx, pairRequest(s, http.MethodDelete, "/api/v1/policy-templates", q, ""))
	require.Nil(t, apiErr)
	require.Equal(t, 1, out.(map[string]any)["pairsUpdated"])

	list, err = s.listTemplates()
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.False(t, s.rules.UsesTemplate("/home", "repo-a", ref))
	require.Empty(t, s.rules.TemplateRules(ref), "the template's own rules went with it")
}

func TestHandlePolicyPairGetShowsCandidatesAndWhichAreUsed(t *testing.T) {
	ctx := context.Background()
	s := newGenerateTestServer(t)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, s.options.LocalDB, taskstore.PolicyTemplateGlobal, "", global)

	require.NoError(t, s.setPairTemplates("/home", "repo-a", nil))

	rc := pairRequest(s, http.MethodGet, "/api/v1/policy-pairs", url.Values{"source": {"/home"}}, "")
	rc.repoID = "repo-a"

	out, apiErr := handlePolicyPairGet(ctx, rc)
	require.Nil(t, apiErr)

	resp := out.(*pairResponse)
	require.Len(t, resp.Templates, 3)
	require.True(t, resp.Templates[0].Applied)
	require.True(t, resp.Templates[0].Exists)
	require.False(t, resp.Templates[1].Exists, "no Source template was created")
}

func setDefinedPolicy(ctx context.Context, env *repotesting.Environment, si snapshot.SourceInfo, pol *policy.Policy) error {
	return repo.WriteSession(ctx, env.Repository, repo.WriteSessionOptions{Purpose: "test"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, si, pol)
	})
}

func TestCreatingATemplateWithCopyFromCopiesItsSettingsAndRules(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	s.repos = map[string]*connectedRepo{"repo-a": {id: "repo-a", rep: env.Repository}, "repo-b": {id: "repo-b", rep: env.Repository}}
	db := s.options.LocalDB

	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "repo-a", DisplayName: "A", ConfigFile: "x"}))
	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "repo-b", DisplayName: "B", ConfigFile: "y"}))

	from := &policy.Policy{}
	from.RetentionPolicy.KeepWeekly = optInt(7)
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", from)

	_, _, err := s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.zip", AddedBy: rules.AddedManual})
	require.NoError(t, err)
	_, _, err = s.rules.Add(rules.Rule{RepoID: "repo-a", Pattern: "*.iso", Type: rules.RuleInclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	q := url.Values{"level": {"target"}, "key": {"repo-b"}, "copyFrom": {"repo-a"}}
	_, apiErr := handlePolicyTemplatesCreate(ctx, pairRequest(s, http.MethodPost, "/api/v1/policy-templates", q, ""))
	require.Nil(t, apiErr)

	got, ok, err := db.GetPolicyTemplate(taskstore.PolicyTemplateTarget, "repo-b")
	require.NoError(t, err)
	require.True(t, ok)

	var pol policy.Policy
	require.NoError(t, json.Unmarshal(got.PolicyJSON, &pol))
	require.EqualValues(t, 7, *pol.RetentionPolicy.KeepWeekly)

	copied := s.rules.BucketRules("", "repo-b")
	require.Len(t, copied, 2)
	require.Equal(t, "*.zip", copied[0].Pattern)
	require.Equal(t, rules.RuleInclude, copied[1].EffectiveType())
	require.Len(t, s.rules.BucketRules("", "repo-a"), 2, "the original is untouched")

	// copying from a template that does not exist is refused
	_, apiErr = handlePolicyTemplatesCreate(ctx, pairRequest(s, http.MethodPost, "/api/v1/policy-templates",
		url.Values{"level": {"source"}, "key": {"/x"}, "copyFrom": {"/nope"}}, ""))
	require.NotNil(t, apiErr)
}

func TestRememberingASourceListsItWithNoTarget(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)

	dir := t.TempDir()
	rc := pairRequest(s, http.MethodPost, "/api/v1/sources/remember", url.Values{}, `{"path":"`+dir+`"}`)
	rc.rep = env.Repository

	_, apiErr := handleSourcesRemember(ctx, rc)
	require.Nil(t, apiErr)

	known, err := s.options.LocalDB.KnownSources()
	require.NoError(t, err)
	require.Len(t, known, 1)
	require.Equal(t, dir, known[0].Path)

	rc.body = []byte(`{"path":"` + dir + `/missing"}`)
	_, apiErr = handleSourcesRemember(ctx, rc)
	require.NotNil(t, apiErr, "a folder that does not exist is refused")
}
