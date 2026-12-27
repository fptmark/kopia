package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func pairRequest(srv *Server, method, path string, q url.Values, body string) requestContext {
	req := httptest.NewRequest(method, path+"?"+q.Encode(), nil)

	return requestContext{req: req, srv: srv, body: []byte(body)}
}

func TestSetPairTemplatesAddsAndTakesBackExactlyWhatEachTemplateWrote(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	db := s.options.LocalDB

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	src := &policy.Policy{}
	src.RetentionPolicy.KeepDaily = optInt(7)
	src.RetentionPolicy.KeepWeekly = optInt(4)
	setTemplate(t, db, taskstore.PolicyTemplateSource, "/home", src)

	_, _, err := s.rules.Add(rules.Rule{Pattern: "*.tmp", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	g := rules.TemplateRef{Level: rules.TemplateGlobal}
	sr := rules.TemplateRef{Level: rules.TemplateSource, Key: "/home"}
	si := env.LocalPathSourceInfo("/home")

	// a Source template must exist before a pair may use it, and a pair may use only its own
	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateTarget, Key: "repo-a"}})
	require.Error(t, err)
	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateSource, Key: "/elsewhere"}})
	require.Error(t, err)

	res, err := s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{g, sr})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"retention.keepDaily", "retention.keepWeekly"}, res.PolicyFields)

	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 7, *pol.RetentionPolicy.KeepDaily, "the Source template is more specific than Global")
	require.Contains(t, pol.FilesPolicy.IgnoreRules, "*.tmp")

	// take Source off: its fields go, Global's value shows through, a hand-set field stays
	pol.RetentionPolicy.KeepMonthly = optInt(3)
	require.NoError(t, setDefinedPolicy(ctx, env, si, pol))

	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{g})
	require.NoError(t, err)

	pol, err = policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.EqualValues(t, 30, *pol.RetentionPolicy.KeepDaily)
	require.Nil(t, pol.RetentionPolicy.KeepWeekly)
	require.EqualValues(t, 3, *pol.RetentionPolicy.KeepMonthly)
	require.Equal(t, []rules.TemplateRef{g}, s.rules.AppliedTemplates("/home", "repo-a"))

	// take Global off too: nothing a template wrote is left, the pair leaves every propagate
	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", nil)
	require.NoError(t, err)

	pol, err = policy.GetDefinedPolicy(ctx, env.Repository, si)
	require.NoError(t, err)
	require.Nil(t, pol.RetentionPolicy.KeepDaily)
	require.NotContains(t, pol.FilesPolicy.IgnoreRules, "*.tmp")
	require.EqualValues(t, 3, *pol.RetentionPolicy.KeepMonthly)
	require.False(t, s.rules.IsGenerated("/home", "repo-a"))
}

func TestReapplyPairTemplatesTouchesOnlyTheNamedTemplates(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	db := s.options.LocalDB

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	tgt := &policy.Policy{}
	tgt.RetentionPolicy.KeepWeekly = optInt(5)
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", tgt)

	g := rules.TemplateRef{Level: rules.TemplateGlobal}
	tr := rules.TemplateRef{Level: rules.TemplateTarget, Key: "repo-a"}

	_, err := s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{g, tr})
	require.NoError(t, err)

	// both templates change; re-apply only Global to this pair
	global.RetentionPolicy.KeepDaily = optInt(99)
	setTemplate(t, db, taskstore.PolicyTemplateGlobal, "", global)

	tgt.RetentionPolicy.KeepWeekly = optInt(50)
	setTemplate(t, db, taskstore.PolicyTemplateTarget, "repo-a", tgt)

	res, err := s.reapplyPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{g})
	require.NoError(t, err)
	require.Equal(t, []string{"retention.keepDaily"}, res.PolicyFields)

	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, env.LocalPathSourceInfo("/home"))
	require.NoError(t, err)
	require.EqualValues(t, 99, *pol.RetentionPolicy.KeepDaily)
	require.EqualValues(t, 5, *pol.RetentionPolicy.KeepWeekly, "Target was not named, so it keeps its old value")

	// a template the pair does not use cannot be re-applied to it
	_, err = s.reapplyPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateSource, Key: "/home"}})
	require.Error(t, err)
}

func TestTemplateCrudNeverRemovesGlobalAndTakesARemovedTemplateOffItsPairs(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)
	s.repos = map[string]*connectedRepo{"repo-a": {id: "repo-a", rep: env.Repository}}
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
	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{ref})
	require.NoError(t, err)

	list, err = s.listTemplates()
	require.NoError(t, err)
	require.Len(t, list[1].Pairs, 1)

	out, apiErr := handlePolicyTemplatesDelete(ctx, pairRequest(s, http.MethodDelete, "/api/v1/policy-templates", q, ""))
	require.Nil(t, apiErr)
	require.Equal(t, 1, out.(map[string]any)["pairsUpdated"])

	pol, err := policy.GetDefinedPolicy(ctx, env.Repository, home)
	require.NoError(t, err)
	require.Nil(t, pol.RetentionPolicy.KeepWeekly)
	require.NotContains(t, pol.FilesPolicy.IgnoreRules, "*.zip")

	list, err = s.listTemplates()
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.False(t, s.rules.IsGenerated("/home", "repo-a"))

	// a pair on a disconnected target blocks the removal, changing nothing
	require.NoError(t, db.SetPolicyTemplate(taskstore.PolicyTemplateTarget, "repo-a", []byte("{}"), time.Now()))
	_, err = s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{ref})
	require.NoError(t, err)
	delete(s.repos, "repo-a")

	_, err = s.removeTemplate(context.Background(), ref)
	require.Error(t, err)
	require.True(t, s.rules.UsesTemplate("/home", "repo-a", ref))
}

func TestHandlePolicyPairGetShowsCandidatesAndFieldOrigins(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)

	global := &policy.Policy{}
	global.RetentionPolicy.KeepDaily = optInt(30)
	setTemplate(t, s.options.LocalDB, taskstore.PolicyTemplateGlobal, "", global)

	_, err := s.setPairTemplates(ctx, env.Repository, "/home", "repo-a", []rules.TemplateRef{{Level: rules.TemplateGlobal}})
	require.NoError(t, err)

	rc := pairRequest(s, http.MethodGet, "/api/v1/policy-pairs", url.Values{"source": {"/home"}}, "")
	rc.repoID = "repo-a"

	out, apiErr := handlePolicyPairGet(ctx, rc)
	require.Nil(t, apiErr)

	resp := out.(*pairResponse)
	require.Len(t, resp.Templates, 3)
	require.True(t, resp.Templates[0].Applied)
	require.True(t, resp.Templates[0].Exists)
	require.False(t, resp.Templates[1].Exists, "no Source template was created")
	require.Equal(t, fieldOrigin{Level: rules.TemplateGlobal}, resp.FieldOrigins["retention.keepDaily"])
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
