package server

import (
	"context"
	"maps"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot/snapshotfs"
)

// getMountController, listMounts and deleteMount take the connected-repo id their caller resolved (see
// requestContext.repoID) instead of always resolving LegacyRepoID themselves, and gracefully no-op (as
// they always have) when nothing is connected under that id.
func (s *Server) getMountController(ctx context.Context, id string, rep repo.Repository, oid object.ID, createIfNotFound bool) (mount.Controller, error) {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	cr := s.repos[id]
	if cr == nil {
		return nil, errors.New("not connected to a repository")
	}

	c := cr.mounts[oid]
	if c != nil {
		return c, nil
	}

	if !createIfNotFound {
		return nil, nil
	}

	userLog(ctx).Debugf("mount controller for %v not found, starting", oid)

	c, err := mountWithFallback(ctx, snapshotfs.DirectoryEntry(rep, oid, nil), mount.Directory)
	if err != nil {
		return nil, errors.Wrap(err, "unable to mount")
	}

	cr.mounts[oid] = c

	return c, nil
}

// mountFunc is mount.Directory's shape, so a test can stand in for the real mounts.
type mountFunc func(ctx context.Context, entry fs.Directory, mountPoint string, opts mount.Options) (mount.Controller, error)

// mountWithFallback mounts through FUSE where it works and falls back to WebDAV where it does not, so a Mac without
// macFUSE or FUSE-T (the usual case) can still mount a snapshot: macOS mounts WebDAV itself.
func mountWithFallback(ctx context.Context, entry fs.Directory, mountDir mountFunc) (mount.Controller, error) {
	c, err := mountDir(ctx, entry, "*", mount.Options{})
	if err == nil {
		return c, nil
	}

	c, webdavErr := mountDir(ctx, entry, "*", mount.Options{PreferWebDAV: true})
	if webdavErr != nil {
		return nil, errors.Errorf("%v; WebDAV fallback: %v", err, webdavErr)
	}

	return c, nil
}

func (s *Server) listMounts(id string) map[object.ID]mount.Controller {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	cr := s.repos[id]
	if cr == nil {
		return map[object.ID]mount.Controller{}
	}

	return maps.Clone(cr.mounts)
}

func (s *Server) deleteMount(id string, oid object.ID) {
	if s.removeMount(id, oid) {
		// a mount is the one thing that keeps file data in the cache (see clearFileDataCaches); the last one is gone
		s.clearFileDataCaches(s.rootctx, id)
	}
}

// removeMount forgets a mount and reports whether it was the target's last one.
func (s *Server) removeMount(id string, oid object.ID) bool {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	cr := s.repos[id]
	if cr == nil {
		return false
	}

	delete(cr.mounts, oid)

	return len(cr.mounts) == 0
}

// +checklocks:s.serverMutex
func (s *Server) unmountAllLocked(ctx context.Context, cr *connectedRepo) {
	for oid, c := range cr.mounts {
		if err := c.Unmount(ctx); err != nil {
			userLog(ctx).Errorf("unable to unmount %v", oid)
		}

		delete(cr.mounts, oid)
	}
}
