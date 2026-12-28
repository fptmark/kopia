package policy

import (
	"context"
	"sync"

	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
)

// HierarchyExtender lets an application supply the policy layers below a source's own policy, in place of
// the repository's user@host, host and global policies. Layers are returned most specific first and are
// merged by MergePolicies at read time, so the application's templates are never copied into the repository.
//
// ok false means the extender has nothing to say about this source, and the repository's own policies are used.
type HierarchyExtender func(ctx context.Context, si snapshot.SourceInfo) (layers []*Policy, ok bool, err error)

//nolint:gochecknoglobals
var (
	extendersMu sync.RWMutex
	extenders   = map[string]HierarchyExtender{}
)

// SetHierarchyExtender registers fn for the repository whose UniqueID is repoID, or removes it when fn is nil.
// It is keyed by repository so several connected repositories (and tests) never share a template set.
func SetHierarchyExtender(repoID []byte, fn HierarchyExtender) {
	extendersMu.Lock()
	defer extendersMu.Unlock()

	if fn == nil {
		delete(extenders, string(repoID))
		return
	}

	extenders[string(repoID)] = fn
}

// hierarchyExtenderFor returns the extender of rep, if rep is a direct repository that has one: a repository
// reached through another server has no unique id here, and keeps the policies it holds.
func hierarchyExtenderFor(rep repo.Repository) HierarchyExtender {
	direct, ok := rep.(repo.DirectRepository)
	if !ok {
		return nil
	}

	extendersMu.RLock()
	defer extendersMu.RUnlock()

	return extenders[string(direct.UniqueID())]
}
