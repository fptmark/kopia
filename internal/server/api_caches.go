package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo"
)

// A repository's cache folder holds copies of data fetched from the target, kept so the next read is faster. All of it
// can be rebuilt from the target, but only the data and metadata parts can be removed while the repository is in use:
// the index files are what the repository opens against.
const (
	cacheContents = "contents"
	cacheMetadata = "metadata"
)

// cacheParts are the folders inside a cache folder, in the order they are listed; Clearable ones can be emptied.
var cacheParts = []struct { //nolint:gochecknoglobals
	Name      string
	Label     string
	Clearable bool
}{
	{cacheContents, "File data", true},
	{cacheMetadata, "Folder listings", true},
	{"indexes", "Index", false},
	{"index-blobs", "Index files", false},
	{"blob-list", "Blob listings", false},
	{"own-writes", "Recent writes", false},
}

type cacheFolderInfo struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Bytes     int64  `json:"bytes"`
	Files     int    `json:"files"`
	Clearable bool   `json:"clearable"`
}

type cacheEntry struct {
	RepoID    string            `json:"repoId"`
	Name      string            `json:"name"`
	Directory string            `json:"directory"`
	Folders   []cacheFolderInfo `json:"folders"`
	Bytes     int64             `json:"bytes"`
	// LimitBytes are how large the data and metadata caches may grow before the least recently used are removed.
	ContentLimitBytes  int64 `json:"contentLimitBytes"`
	MetadataLimitBytes int64 `json:"metadataLimitBytes"`
}

type cachesResponse struct {
	Caches []cacheEntry `json:"caches"`
}

type cacheActionResponse struct {
	FreedBytes int64 `json:"freedBytes"`
}

// dirSize adds up the files below dir. The small ".shards" file that says how a cache folder is laid out is not
// cached data, so an emptied cache reads as empty.
func dirSize(dir string) (bytes int64, files int) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".shards" {
			return nil //nolint:nilerr // a file that vanishes while counting is just not counted
		}

		if info, err := d.Info(); err == nil {
			bytes += info.Size()
			files++
		}

		return nil
	})

	return bytes, files
}

// cacheFolders measures each part of the cache folder at dir.
func cacheFolders(dir string) (folders []cacheFolderInfo, total int64) {
	for _, p := range cacheParts {
		b, n := dirSize(filepath.Join(dir, p.Name))
		folders = append(folders, cacheFolderInfo{Name: p.Name, Label: p.Label, Bytes: b, Files: n, Clearable: p.Clearable})
		total += b
	}

	return folders, total
}

// clearCachePart empties one clearable part of the cache folder at dir and reports how many bytes that freed. The
// folder itself, and the small ".shards" file that says how it is laid out, stay.
func clearCachePart(dir, part string) (int64, error) {
	ok := false

	for _, p := range cacheParts {
		if p.Name == part && p.Clearable {
			ok = true
		}
	}

	if !ok {
		return 0, errors.Errorf("%q cannot be cleared", part)
	}

	target := filepath.Join(dir, part)

	entries, err := os.ReadDir(target)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}

		return 0, errors.Wrap(err, "unable to read the cache folder")
	}

	before, _ := dirSize(target)

	for _, e := range entries {
		if e.Name() == ".shards" {
			continue
		}

		if err := os.RemoveAll(filepath.Join(target, e.Name())); err != nil {
			return 0, errors.Wrap(err, "unable to remove cached data")
		}
	}

	after, _ := dirSize(target)

	return before - after, nil
}

// cacheDirOf is the cache folder named in a repository's config file, or "" when it has none.
func cacheDirOf(configFile string) (string, error) {
	lc, err := repo.LoadConfigFromFile(configFile)
	if err != nil {
		return "", errors.Wrap(err, "unable to read a repository config")
	}

	if lc.Caching == nil {
		return "", nil
	}

	return filepath.Clean(lc.Caching.CacheDirectory), nil
}

// cacheTargets are every target's cache folder. A target whose config cannot be read is an error: the caller
// must not conclude a folder is unused from a partial list.
func (s *Server) cacheTargets() ([]cacheEntry, error) {
	if s.options.LocalDB == nil {
		return nil, nil
	}

	repos, err := s.options.LocalDB.Repos()
	if err != nil {
		return nil, errors.Wrap(err, "unable to list the targets")
	}

	var out []cacheEntry

	for _, r := range repos {
		dir, err := cacheDirOf(r.ConfigFile)
		if err != nil {
			return nil, err
		}

		e := cacheEntry{RepoID: r.ID, Name: r.DisplayName, Directory: dir}

		if lc, err := repo.LoadConfigFromFile(r.ConfigFile); err == nil && lc.Caching != nil {
			e.ContentLimitBytes = lc.Caching.ContentCacheSizeBytes
			e.MetadataLimitBytes = lc.Caching.EffectiveMetadataCacheSizeBytes()
		}

		out = append(out, e)
	}

	return out, nil
}

// clearFileDataCaches empties the file-data cache of target id, or of every target when id is "". Nothing in the
// app asks for file data to be kept, except a mounted snapshot, which reads the same pieces over and over; once
// nothing is mounted a copy is only leftover. A failure is logged and otherwise ignored: the cache is a copy, and
// the size limit still bounds it.
func (s *Server) clearFileDataCaches(ctx context.Context, id string) {
	targets, err := s.cacheTargets()
	if err != nil {
		userLog(ctx).Errorf("unable to find the file data caches: %v", err)
		return
	}

	for _, t := range targets {
		if t.Directory == "" || (id != "" && t.RepoID != id) {
			continue
		}

		if _, err := clearCachePart(t.Directory, cacheContents); err != nil {
			userLog(ctx).Errorf("unable to clear the file data cache of %v: %v", t.Name, err)
		}
	}
}

// handleCachesList describes each target's cache folder.
func handleCachesList(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "there is no server")
	}

	targets, err := srv.cacheTargets()
	if err != nil {
		return nil, internalServerError(err)
	}

	out := cachesResponse{Caches: []cacheEntry{}}

	for _, t := range targets {
		if t.Directory != "" {
			t.Folders, t.Bytes = cacheFolders(t.Directory)
		}

		out.Caches = append(out.Caches, t)
	}

	return out, nil
}

// handleCacheClear empties the data or the metadata cache of one target.
func handleCacheClear(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "there is no server")
	}

	targets, err := srv.cacheTargets()
	if err != nil {
		return nil, internalServerError(err)
	}

	id := rc.queryParam("repo")

	for _, t := range targets {
		if t.RepoID != id || t.Directory == "" {
			continue
		}

		freed, err := clearCachePart(t.Directory, rc.queryParam("part"))
		if err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
		}

		return cacheActionResponse{FreedBytes: freed}, nil
	}

	return nil, requestError(serverapi.ErrorMalformedRequest, "no such target")
}
