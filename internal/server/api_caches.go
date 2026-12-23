package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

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

	// recentCacheDir is how old an unreferenced cache folder must be before it counts as unused, so one that a
	// connection is creating right now is never taken for leftovers.
	recentCacheDir = 10 * time.Minute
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

type unusedCaches struct {
	Directory string `json:"directory"`
	Count     int    `json:"count"`
	Bytes     int64  `json:"bytes"`
}

type cachesResponse struct {
	Caches []cacheEntry `json:"caches"`
	// Unused are cache folders under the same parent that no connected target refers to (left behind by
	// connections that have since gone, such as test runs).
	Unused unusedCaches `json:"unused"`
}

type cacheActionResponse struct {
	FreedBytes int64 `json:"freedBytes"`
	Removed    int   `json:"removed,omitempty"`
}

// dirSize adds up the files below dir.
func dirSize(dir string) (bytes int64, files int) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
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

// unusedCacheDirs lists the folders directly under root that look like repository caches, are not one of used,
// and were not touched within recentCacheDir of now.
func unusedCacheDirs(root string, used map[string]bool, now time.Time) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}

	var out []string

	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		if !e.IsDir() || used[dir] {
			continue
		}

		// only what a repository's cache looks like: a stray folder that is not one is left alone
		if _, err := os.Stat(filepath.Join(dir, "kopia.repository")); err != nil {
			if _, err := os.Stat(filepath.Join(dir, "CACHEDIR.TAG")); err != nil {
				continue
			}
		}

		if info, err := e.Info(); err != nil || now.Sub(info.ModTime()) < recentCacheDir {
			continue
		}

		out = append(out, dir)
	}

	sort.Strings(out)

	return out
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

func (s *Server) unusedCaches(targets []cacheEntry) ([]string, string) {
	used := map[string]bool{}
	roots := map[string]bool{}

	for _, t := range targets {
		if t.Directory == "" {
			continue
		}

		used[t.Directory] = true
		roots[filepath.Dir(t.Directory)] = true
	}

	// only ever look beside a cache folder a target really has, never at a path guessed from elsewhere
	if len(roots) != 1 {
		return nil, ""
	}

	var root string
	for r := range roots {
		root = r
	}

	return unusedCacheDirs(root, used, time.Now()), root
}

// handleCachesList describes each target's cache folder and the cache folders no target uses.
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

	unused, root := srv.unusedCaches(targets)
	out.Unused.Directory = root
	out.Unused.Count = len(unused)

	for _, d := range unused {
		b, _ := dirSize(d)
		out.Unused.Bytes += b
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

// handleCacheClearUnused removes the cache folders no target uses.
func handleCacheClearUnused(_ context.Context, rc requestContext) (any, *apiError) {
	srv, ok := rc.srv.(*Server)
	if !ok {
		return nil, requestError(serverapi.ErrorNotConnected, "there is no server")
	}

	targets, err := srv.cacheTargets()
	if err != nil {
		return nil, internalServerError(err)
	}

	unused, _ := srv.unusedCaches(targets)

	var out cacheActionResponse

	for _, d := range unused {
		b, _ := dirSize(d)

		if err := os.RemoveAll(d); err != nil {
			return nil, internalServerError(errors.Wrap(err, "unable to remove an unused cache"))
		}

		out.FreedBytes += b
		out.Removed++
	}

	return out, nil
}
