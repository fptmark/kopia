package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/snapshot"
)

// ignoringServer is a server with task history for a snapshot of u@h:/data that failed on 3 files
// under Library/Accounts, and rules that can be added to.
func ignoringServer(t *testing.T) (*Server, string) {
	t.Helper()

	s, h, dir := newHistoryServer(t)
	s.options.LocalStateDir = dir
	s.options.LocalDB = h

	require.NoError(t, h.AddRepo(taskstore.RegisteredRepo{ID: testRepoID, DisplayName: "Test", ConfigFile: filepath.Join(dir, "repository.config")}))
	s.setupRules(context.Background())
	require.NotNil(t, s.rules)

	id := runTask(t, s, "Snapshot", "u@h:/data at 2026-10-01", false)
	s.recordSnapshotResult(context.Background(), id, snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/data"}, manifestWithErrors(3))

	return s, id
}

func addRule(t *testing.T, s *Server, body string) *apiError {
	t.Helper()

	_, aerr := handleIgnoredErrorsAdd(context.Background(), rcFor(s, http.MethodPost, "/", body, nil))

	return aerr
}

func TestIgnoredErrorsAddListRemove(t *testing.T) {
	s, _ := ignoringServer(t)
	ctx := context.Background()

	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/Library/Accounts/","kind":"permission","expiresDays":30}`))
	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/nothing/here"}`))

	for _, bad := range []string{`{}`, `{"pattern":"!bad"}`, `{"pattern":"/a","kind":"x"}`, `{"pattern":"/a","expiresDays":-1}`, `nope`} {
		require.NotNil(t, addRule(t, s, bad), bad)
	}

	out, aerr := handleIgnoredErrorsList(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Nil(t, aerr)

	rules := out.(ignoredErrorsResponse).Rules
	require.Len(t, rules, 2)
	require.Equal(t, 3, rules[0].Hides, "all 3 errors of the newest snapshot")
	require.Zero(t, rules[1].Hides)
	require.NotNil(t, rules[0].Expires)
	require.Nil(t, rules[1].Expires)

	_, aerr = handleIgnoredErrorsRemove(ctx, rcFor(s, http.MethodDelete, "/", "", map[string]string{"id": rules[0].ID}))
	require.Nil(t, aerr)

	_, aerr = handleIgnoredErrorsRemove(ctx, rcFor(s, http.MethodDelete, "/", "", map[string]string{"id": rules[0].ID}))
	require.NotNil(t, aerr)

	out, _ = handleIgnoredErrorsList(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Len(t, out.(ignoredErrorsResponse).Rules, 1)
}

func TestIgnoredErrorsEditRewritesTheRuleInPlace(t *testing.T) {
	s, _ := ignoringServer(t)
	ctx := context.Background()

	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/Library/Accounts/","kind":"permission","expiresDays":30}`))
	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/Other/"}`))

	out, _ := handleIgnoredErrorsList(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	listRules := out.(ignoredErrorsResponse).Rules
	id := listRules[0].ID

	edited, aerr := handleIgnoredErrorsEdit(ctx, rcFor(s, http.MethodPut, "/", `{"source":"/data","pattern":"/Library/Docs/","kind":"missing"}`, map[string]string{"id": id}))
	require.Nil(t, aerr)
	r := edited.(rules.Rule)
	require.Equal(t, id, r.ID)
	require.Equal(t, "/Library/Docs/", r.Pattern)
	require.Equal(t, rules.ErrorMissing, r.Kind)
	require.Nil(t, r.Expires, "expiresDays omitted (0) clears the old expiry")

	out, _ = handleIgnoredErrorsList(ctx, rcFor(s, http.MethodGet, "/", "", nil))
	require.Len(t, out.(ignoredErrorsResponse).Rules, 2, "the edit changed the rule in place, not remove-then-add")

	for _, bad := range []string{`{"pattern":"!bad"}`, `{"pattern":"/a","kind":"x"}`, `{"pattern":"/a","expiresDays":-1}`, `nope`} {
		_, aerr := handleIgnoredErrorsEdit(ctx, rcFor(s, http.MethodPut, "/", bad, map[string]string{"id": id}))
		require.NotNil(t, aerr, bad)
	}

	_, aerr = handleIgnoredErrorsEdit(ctx, rcFor(s, http.MethodPut, "/", `{"pattern":"/x"}`, map[string]string{"id": "nope"}))
	require.NotNil(t, aerr)
}

func TestIgnoredErrorsNeedAPreferencesFile(t *testing.T) {
	s, _, _ := newHistoryServer(t)
	s.setupRules(context.Background())
	require.Nil(t, s.rules)

	_, aerr := handleIgnoredErrorsList(context.Background(), rcFor(s, http.MethodGet, "/", "", nil))
	require.NotNil(t, aerr)
}

func TestIgnoredErrorsAreHiddenFromTasks(t *testing.T) {
	s, id := ignoringServer(t)

	errsOf := func() serverapi.TaskErrorsResponse {
		res, aerr := callAPIWithVars(t, s, handleTaskErrors, id)
		require.Nil(t, aerr)

		return res.(serverapi.TaskErrorsResponse)
	}

	listed := func() uitask.Info {
		res, aerr := callAPI(t, s, handleTaskList, "")
		require.Nil(t, aerr)

		return res.(serverapi.TaskListResponse).Tasks[0]
	}

	before := errsOf()
	require.Equal(t, "/data", before.Source)
	require.Equal(t, "u", before.UserName)
	require.Equal(t, "h", before.Host)
	require.Len(t, before.Errors, 3)
	require.Equal(t, "permission", before.Errors[0].Kind)
	require.False(t, before.Errors[0].Ignored)
	require.Equal(t, 3, listed().FailedFiles)

	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/Library/Accounts/f1"}`))

	after := errsOf()
	require.Len(t, after.Errors, 3, "ignored errors are still recorded")

	ignored := 0
	for _, e := range after.Errors {
		if e.Ignored {
			ignored++
		}
	}

	require.Equal(t, 1, ignored)
	require.Equal(t, 2, listed().FailedFiles)
	require.Equal(t, 1, listed().IgnoredFiles)

	require.Nil(t, addRule(t, s, `{"pattern":"/Library/"}`))
	require.Zero(t, listed().FailedFiles)
	require.Equal(t, 3, listed().IgnoredFiles)
}

func TestIgnoredErrorsDoNotCountForTheVerifier(t *testing.T) {
	s, _ := ignoringServer(t)
	src := snapshot.SourceInfo{Host: "h", UserName: "u", Path: "/data"}

	m := manifestWithErrors(30)
	m.Source = src

	require.Equal(t, 30, failedFiles(m, s.rules))
	require.False(t, checkFailedFiles(map[snapshot.SourceInfo][]*snapshot.Manifest{src: {m}}, s.rules).OK)

	require.Nil(t, addRule(t, s, `{"source":"/data","pattern":"/Library/Accounts/","kind":"permission"}`))
	require.Zero(t, failedFiles(m, s.rules))
	require.True(t, checkFailedFiles(map[snapshot.SourceInfo][]*snapshot.Manifest{src: {m}}, s.rules).OK)
}
