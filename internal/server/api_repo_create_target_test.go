package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/auth"
	"github.com/kopia/kopia/internal/passwordpersist"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/testlogging"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/filesystem"
	"github.com/kopia/kopia/snapshot/policy"
)

// newTargetTestServer builds a *Server with a registered-but-not-connected legacy repo, for testing
// handleReposCreate in isolation. legacyConfigFile is pre-seeded with sentinel bytes so tests can assert
// it's never touched by adding a second target -- the regression the connectAndOpen/connectAPIServerAndOpen
// refactor in this change exists to prevent.
func newTargetTestServer(t *testing.T) (ctx context.Context, s *Server, m *mux.Router, legacyConfigFile string) {
	t.Helper()

	tctx := testlogging.Context(t)
	dir := testutil.TempDirectory(t)

	legacyConfigFile = filepath.Join(dir, "repository.config")
	require.NoError(t, os.WriteFile(legacyConfigFile, []byte("legacy-sentinel"), 0o600))

	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: LegacyRepoID, DisplayName: "Default", ConfigFile: legacyConfigFile}))

	s, err = New(tctx, &Options{
		ConfigFile:             legacyConfigFile,
		Authorizer:             auth.LegacyAuthorizer(),
		PasswordPersist:        passwordpersist.File(),
		ConnectOptions:         &repo.ConnectOptions{},
		LocalDB:                db,
		DisableCSRFTokenChecks: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(tctx) })

	m = mux.NewRouter()
	s.SetupHTMLUIAPIHandlers(m)

	return tctx, s, m, legacyConfigFile
}

func postCreateTarget(t *testing.T, m *mux.Router, body any) (*httptest.ResponseRecorder, []byte) {
	t.Helper()

	b, err := json.Marshal(body)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/create", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)

	return rec, rec.Body.Bytes()
}

func initFilesystemRepo(t *testing.T, path, password string) {
	t.Helper()

	ctx := testlogging.Context(t)

	st, err := blob.NewStorage(ctx, blob.ConnectionInfo{Type: "filesystem", Config: &filesystem.Options{Path: path}}, true)
	require.NoError(t, err)

	defer st.Close(ctx) //nolint:errcheck

	require.NoError(t, repo.Initialize(ctx, st, &repo.NewRepositoryOptions{}, password))
}

func TestReposCreateConnectsToAlreadyExistingStorage(t *testing.T) {
	_, s, m, legacyConfigFile := newTargetTestServer(t)

	storageDir := testutil.TempDirectory(t)
	initFilesystemRepo(t, storageDir, "hunter2")

	rec, respBody := postCreateTarget(t, m, map[string]any{
		"displayName": "Fulcrum",
		"storage":     map[string]any{"type": "filesystem", "config": map[string]any{"path": storageDir}},
		"password":    "hunter2",
	})
	require.Equal(t, http.StatusOK, rec.Code, string(respBody))

	var resp serverapi.RegisteredRepoStatus
	require.NoError(t, json.Unmarshal(respBody, &resp))
	require.NotEmpty(t, resp.ID)
	require.NotEqual(t, LegacyRepoID, resp.ID)
	_, err := uuid.Parse(resp.ID)
	require.NoError(t, err, "id should be a server-generated UUID")
	require.Equal(t, "Fulcrum", resp.DisplayName)
	require.True(t, resp.Connected)

	entry, ok, err := s.options.LocalDB.GetRepo(resp.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, resp.ConfigFile, entry.ConfigFile)

	legacyBytes, err := os.ReadFile(legacyConfigFile)
	require.NoError(t, err)
	require.Equal(t, "legacy-sentinel", string(legacyBytes), "adding a second target must never touch the legacy repo's own config file")
}

func TestReposCreateInitializesNewStorage(t *testing.T) {
	_, s, m, legacyConfigFile := newTargetTestServer(t)

	storageDir := testutil.TempDirectory(t)

	rec, respBody := postCreateTarget(t, m, map[string]any{
		"displayName": "Brand New S3-ish Target",
		"storage":     map[string]any{"type": "filesystem", "config": map[string]any{"path": storageDir}},
		"password":    "newpass123",
		"options":     map[string]any{},
	})
	require.Equal(t, http.StatusOK, rec.Code, string(respBody))

	var resp serverapi.RegisteredRepoStatus
	require.NoError(t, json.Unmarshal(respBody, &resp))
	require.True(t, resp.Connected)
	require.FileExists(t, resp.ConfigFile)

	entry, ok, err := s.options.LocalDB.GetRepo(resp.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, entry.ConfigData, "the new target's config should be backed up immediately, like any other registered repo")

	legacyBytes, err := os.ReadFile(legacyConfigFile)
	require.NoError(t, err)
	require.Equal(t, "legacy-sentinel", string(legacyBytes))
}

func TestReposCreateRejectsEmptyDisplayName(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	storageDir := testutil.TempDirectory(t)

	rec, respBody := postCreateTarget(t, m, map[string]any{
		"displayName": "",
		"storage":     map[string]any{"type": "filesystem", "config": map[string]any{"path": storageDir}},
		"password":    "whatever",
		"options":     map[string]any{},
	})
	require.Equal(t, http.StatusBadRequest, rec.Code, string(respBody))
}

func TestReposCreateReportsNotInitializedWhenConnectingWithoutCreateOptions(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	storageDir := testutil.TempDirectory(t) // never initialized

	rec, respBody := postCreateTarget(t, m, map[string]any{
		"displayName": "Nothing Here Yet",
		"storage":     map[string]any{"type": "filesystem", "config": map[string]any{"path": storageDir}},
		"password":    "whatever",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code, string(respBody))

	var errResp serverapi.ErrorResponse
	require.NoError(t, json.Unmarshal(respBody, &errResp))
	require.Equal(t, serverapi.ErrorNotInitialized, errResp.Code)
}

// A new target's global policy must start out saying what the global rules say; otherwise the health check
// reports "the global policy doesn't match the rules" the moment a target is added.
func TestSeedNewRepoPutsTheGlobalRulesInItsGlobalPolicy(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s := newGenerateTestServer(t)

	_, _, err := s.rules.Add(rules.Rule{Pattern: "node_modules/", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	require.NoError(t, s.seedNewRepo(ctx, env.Repository, "new-target"))

	got, err := definedIgnore(ctx, env.Repository, policy.GlobalPolicySourceInfo)
	require.NoError(t, err)
	require.Contains(t, got, "node_modules/")

	// and the rest of it is the Global template, not Kopia's built-in defaults
	tpl := &policy.Policy{}
	seven := policy.OptionalInt(7)
	tpl.RetentionPolicy.KeepLatest = &seven

	data, err := json.Marshal(tpl)
	require.NoError(t, err)
	require.NoError(t, s.options.LocalDB.SetPolicyTemplate(taskstore.PolicyTemplateGlobal, "", data, time.Now()))

	ctx2, env2 := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	require.NoError(t, s.seedNewRepo(ctx2, env2.Repository, "second-target"))

	pol, err := policy.GetDefinedPolicy(ctx2, env2.Repository, policy.GlobalPolicySourceInfo)
	require.NoError(t, err)
	require.NotNil(t, pol.RetentionPolicy.KeepLatest)
	require.Equal(t, policy.OptionalInt(7), *pol.RetentionPolicy.KeepLatest)
}
