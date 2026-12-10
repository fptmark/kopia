package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/testutil"
)

func postPathList(t *testing.T, m interface{ ServeHTTP(http.ResponseWriter, *http.Request) }, path string) (*httptest.ResponseRecorder, serverapi.ListDirectoryResponse) {
	t.Helper()

	b, err := json.Marshal(serverapi.ListDirectoryRequest{Path: path})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/paths/list", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)

	var resp serverapi.ListDirectoryResponse
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	}

	return rec, resp
}

func TestPathsListWorksWithoutAConnectedRepo(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	dir := testutil.TempDirectory(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "b-dir"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a-dir"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".hidden"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "some-file.txt"), []byte("x"), 0o600))

	rec, resp := postPathList(t, m, dir)
	require.Equal(t, http.StatusOK, rec.Code)

	require.Equal(t, filepath.Clean(dir), resp.Path)
	require.Equal(t, filepath.Dir(dir), resp.Parent)
	require.Len(t, resp.Entries, 2)
	require.Equal(t, "a-dir", resp.Entries[0].Name)
	require.Equal(t, filepath.Join(dir, "a-dir"), resp.Entries[0].Path)
	require.Equal(t, "b-dir", resp.Entries[1].Name)
}

func TestPathsListDefaultsToHomeDirWhenPathEmpty(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	home, err := os.UserHomeDir()
	require.NoError(t, err)

	rec, resp := postPathList(t, m, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, filepath.Clean(home), resp.Path)
}

func TestPathsListRejectsNonexistentPath(t *testing.T) {
	_, _, m, _ := newTargetTestServer(t)

	rec, _ := postPathList(t, m, filepath.Join(testutil.TempDirectory(t), "does-not-exist"))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
