package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/object"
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

func TestCachesListAndClearThroughTheAPI(t *testing.T) {
	s, h, dir := newHistoryServer(t)
	s.options.LocalDB = h

	root := filepath.Join(dir, "Caches", "kopia")
	nas := filepath.Join(root, "nas")
	fakeCache(t, nas, 1000, 400)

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

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/caches/clear?repo=nas&part=metadata", nil)
	cleared, apiErr := handleCacheClear(context.Background(), rc)
	require.Nil(t, apiErr)
	require.EqualValues(t, 400, cleared.(cacheActionResponse).FreedBytes)

	rc.req = httptest.NewRequest(http.MethodPost, "/api/v1/caches/clear?repo=nope&part=metadata", nil)
	_, apiErr = handleCacheClear(context.Background(), rc)
	require.NotNil(t, apiErr)
}

// File data is kept for the mount that reads the same pieces repeatedly; when the last mount is gone it is cleared,
// and the folder listings stay.
func TestUnmountingTheLastMountClearsTheFileDataCache(t *testing.T) {
	s, h, dir := newHistoryServer(t)
	s.options.LocalDB = h

	nas := filepath.Join(dir, "Caches", "kopia", "nas")
	fakeCache(t, nas, 1000, 400)

	cfg := filepath.Join(dir, "nas.config")
	raw, err := json.Marshal(map[string]any{"caching": map[string]any{"cacheDirectory": nas, "maxCacheSize": 5000}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg, raw, 0o600))
	require.NoError(t, h.AddRepo(taskstore.RegisteredRepo{ID: "nas", DisplayName: "NAS", ConfigFile: cfg}))

	cr := &connectedRepo{mounts: map[object.ID]mount.Controller{}}
	s.repos["nas"] = cr

	first, err := object.ParseID("k0123456789abcdef0123456789abcdef")
	require.NoError(t, err)

	second, err := object.ParseID("k1123456789abcdef0123456789abcdef")
	require.NoError(t, err)

	cr.mounts[first] = &fakeMountController{}
	cr.mounts[second] = &fakeMountController{}

	s.deleteMount("nas", first)

	data, _ := dirSize(filepath.Join(nas, "contents"))
	require.Positive(t, data, "another mount is still reading, so its file data stays")

	s.deleteMount("nas", second)

	data, _ = dirSize(filepath.Join(nas, "contents"))
	require.Zero(t, data-3, "only the layout file is left") // .shards is 3 bytes

	meta, _ := dirSize(filepath.Join(nas, "metadata"))
	require.EqualValues(t, 400, meta, "folder listings stay")

	// a restart clears what a crash or an earlier run left
	fakeCache(t, nas, 1000, 400)
	s.clearFileDataCaches(context.Background(), "")

	data, _ = dirSize(filepath.Join(nas, "contents"))
	require.EqualValues(t, 3, data)
}

func TestNewTargetsGetASmallFileDataCacheAndKeepTheFolderListingSize(t *testing.T) {
	s, _, _ := newHistoryServer(t)

	for _, tc := range []struct {
		name                                 string
		content, meta, wantContent, wantMeta int64
	}{
		{"both at the old default", 5000 << 20, 5000 << 20, fileDataCacheBytes, 5000 << 20},
		{"metadata unset follows the old content size", 5000 << 20, 0, fileDataCacheBytes, 5000 << 20},
		{"already smaller stays", 100 << 20, 2000 << 20, 100 << 20, 2000 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.options.ConnectOptions = &repo.ConnectOptions{CachingOptions: content.CachingOptions{ContentCacheSizeBytes: tc.content, MetadataCacheSizeBytes: tc.meta}}

			got := s.getConnectOptions(repo.ClientOptions{})
			require.EqualValues(t, tc.wantContent, got.ContentCacheSizeBytes)
			require.EqualValues(t, tc.wantMeta, got.MetadataCacheSizeBytes)
		})
	}
}
