package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/filesystem"
)

func postRepoExists(t *testing.T, m *mux.Router, path string) *httptest.ResponseRecorder {
	t.Helper()

	body, err := json.Marshal(serverapi.CheckRepositoryExistsRequest{
		Storage: blob.ConnectionInfo{Type: "filesystem", Config: &filesystem.Options{Path: path}},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/repo/exists", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)

	return rec
}

func requireNotInitialized(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	var apiErr serverapi.ErrorResponse

	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &apiErr))
	require.Equal(t, serverapi.ErrorNotInitialized, apiErr.Code)
}

// TestRepoExistsFilesystemMissingDirectoryIsNotInitialized is the regression test for a real bug: adding a
// brand-new filesystem-backed target (the normal first-time-setup case, where the directory doesn't exist
// yet) surfaced a scary "internal server error: cannot access storage path: ... no such file or directory"
// instead of the same NOT_INITIALIZED outcome every other backend reports for "nothing here yet" --
// filesystem storage is the one backend that stats its own directory just to open it, so a missing
// directory failed before ever reaching the usual ErrBlobNotFound check.
func TestRepoExistsFilesystemMissingDirectoryIsNotInitialized(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	requireNotInitialized(t, postRepoExists(t, m, filepath.Join(testutil.TempDirectory(t), "does-not-exist-yet")))
}

// TestRepoExistsFilesystemEmptyExistingDirectoryIsNotInitialized confirms the pre-existing, already-correct
// case is untouched by the fix above: a directory that exists but has no kopia.repository blob in it is
// still NOT_INITIALIZED, reached via the ErrBlobNotFound branch instead of the new ErrNotExist one.
func TestRepoExistsFilesystemEmptyExistingDirectoryIsNotInitialized(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	requireNotInitialized(t, postRepoExists(t, m, testutil.TempDirectory(t)))
}
