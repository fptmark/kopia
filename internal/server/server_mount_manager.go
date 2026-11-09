package server

import (
	"context"
	"maps"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/mount"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/object"
	"github.com/kopia/kopia/snapshot/snapshotfs"
)

// getMountController, listMounts and deleteMount keep their pre-multi-repo signatures -- callers (HTTP
// handlers, via serverInterface) have no repo ID to pass yet, since request routing doesn't carry one
// until a later stage. They resolve LegacyRepoID internally instead, and gracefully no-op (as they always
// have) when nothing is connected.
func (s *Server) getMountController(ctx context.Context, rep repo.Repository, oid object.ID, createIfNotFound bool) (mount.Controller, error) {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	cr := s.legacyRepo()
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

	c, err := mount.Directory(ctx, snapshotfs.DirectoryEntry(rep, oid, nil), "*", mount.Options{})
	if err != nil {
		return nil, errors.Wrap(err, "unable to mount")
	}

	cr.mounts[oid] = c

	return c, nil
}

func (s *Server) listMounts() map[object.ID]mount.Controller {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	cr := s.legacyRepo()
	if cr == nil {
		return map[object.ID]mount.Controller{}
	}

	return maps.Clone(cr.mounts)
}

func (s *Server) deleteMount(oid object.ID) {
	s.serverMutex.Lock()
	defer s.serverMutex.Unlock()

	if cr := s.legacyRepo(); cr != nil {
		delete(cr.mounts, oid)
	}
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
