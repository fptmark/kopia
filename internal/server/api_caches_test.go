package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func writeFile(t *testing.T, path string, n int) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, make([]byte, n), 0o600))
}

// fakeCache lays out a cache folder the way a repository does.
func fakeCache(t *testing.T, dir string, data, meta int) {
	t.Helper()

	writeFile(t, filepath.Join(dir, "kopia.repository"), 10)
	writeFile(t, filepath.Join(dir, "CACHEDIR.TAG"), 5)
	writeFile(t, filepath.Join(dir, "contents", ".shards"), 3)
	writeFile(t, filepath.Join(dir, "contents", "04", "aa.f"), data/2)
	writeFile(t, filepath.Join(dir, "contents", "05", "bb.f"), data-data/2)
	writeFile(t, filepath.Join(dir, "metadata", "cc.f"), meta)
	writeFile(t, filepath.Join(dir, "indexes", "ix"), 7)
}

func TestClearingTheDataCacheKeepsTheLayoutAndTheOtherParts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "c1")
	fakeCache(t, dir, 1000, 400)

	freed, err := clearCachePart(dir, "contents")
	require.NoError(t, err)
	require.EqualValues(t, 1000, freed)

	_, err = os.Stat(filepath.Join(dir, "contents", ".shards"))
	require.NoError(t, err, "the layout file stays")
	require.NoDirExists(t, filepath.Join(dir, "contents", "04"))

	b, _ := dirSize(filepath.Join(dir, "metadata"))
	require.EqualValues(t, 400, b, "the metadata cache is untouched")

	_, err = clearCachePart(dir, "indexes")
	require.Error(t, err, "the index is what the repository opens against")

	freed, err = clearCachePart(filepath.Join(dir, "missing"), "contents")
	require.NoError(t, err)
	require.Zero(t, freed)
}

func TestUnusedCachesAreOnlyRepositoryCachesNobodyUsesAndNotTooNew(t *testing.T) {
	root := t.TempDir()
	used, stale, recent := filepath.Join(root, "used"), filepath.Join(root, "stale"), filepath.Join(root, "recent")
	fakeCache(t, used, 10, 10)
	fakeCache(t, stale, 10, 10)
	fakeCache(t, recent, 10, 10)
	writeFile(t, filepath.Join(root, "notacache", "file"), 10) // not a repository cache: never touched

	now := time.Now()
	old := now.Add(-time.Hour)

	for _, d := range []string{used, stale, filepath.Join(root, "notacache")} {
		require.NoError(t, os.Chtimes(d, old, old))
	}

	got := unusedCacheDirs(root, map[string]bool{used: true}, now)
	require.Equal(t, []string{stale}, got)
}

func TestCachesListAndClearThroughTheAPI(t *testing.T) {
	s, h, dir := newHistoryServer(t)
	s.options.LocalDB = h

	root := filepath.Join(dir, "Caches", "kopia")
	nas, orphan := filepath.Join(root, "nas"), filepath.Join(root, "orphan")
	fakeCache(t, nas, 1000, 400)
	fakeCache(t, orphan, 200, 100)

	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(orphan, old, old))

	cfg := filepath.Join(dir, "nas.config")
	raw, err := json.Marshal(map[string]any{"caching": map[string]any{"cacheDirectory": nas, "maxCacheSize": 5000, "maxMetadataCacheSize": 2000}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg, raw, 0o600))
	require.NoError(t, h.AddRepo(taskstore.RegisteredRepo{ID: "nas", DisplayName: "NAS", ConfigFile: cfg}))

	rc := requestContext{srv: s, req: httptest.NewRequest(http.MethodGet, "/api/v1/caches", nil)}

	out, apiErr := handleCachesList(context.Background(), rc)
	require.Nil(t, apiErr)

	res := out.(cachesResponse)
	require.Len(t, res.Caches, 1)
	require.Equal(t, "NAS", res.Caches[0].Name)
	require.EqualValues(t, 5000, res.Caches[0].ContentLimitBytes)
	require.EqualValues(t, 2000, res.Caches[0].MetadataLimitBytes)

	sizes := map[string]int64{}
	for _, f := range res.Caches[0].Folders {
		sizes[f.Name] = f.Bytes
	}

	require.EqualValues(t, 1003, sizes["contents"]) // 1000 of data plus the 3-byte layout file
	require.EqualValues(t, 400, sizes["metadata"])
	require.Equal(t, 1, res.Unused.Count)
	require.Equal(t, root, res.Unused.Directory)
	require.Positive(t, res.Unused.Bytes)

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/caches/clear?repo=nas&part=metadata", nil)
	cleared, apiErr := handleCacheClear(context.Background(), rc)
	require.Nil(t, apiErr)
	require.EqualValues(t, 400, cleared.(cacheActionResponse).FreedBytes)

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/caches/clear?repo=nope&part=metadata", nil)
	_, apiErr = handleCacheClear(context.Background(), rc)
	require.NotNil(t, apiErr)

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/caches/clear-unused", nil)
	removed, apiErr := handleCacheClearUnused(context.Background(), rc)
	require.Nil(t, apiErr)
	require.Equal(t, 1, removed.(cacheActionResponse).Removed)
	require.NoDirExists(t, orphan)
	require.DirExists(t, nas, "a target's own cache is never an orphan")
}
