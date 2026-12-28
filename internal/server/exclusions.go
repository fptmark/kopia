package server

import (
	"context"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// Kopia uses the ignore list of the most specific policy that has one and ignores the lists of the policies
// above it. The rules are never written into a policy: policy_layers.go hands the resolved list to Kopia's
// merge as the most specific layer, so what Kopia does is always what the rules say.

// setupRules opens the Backup Rules store (Exclude/Include/Ignore-errors). Without it the server runs as
// before: the rules pages report that they are not set up, and policies are not touched. Open itself does
// the one-shot migration from this package's two predecessor files, the first time it runs after a deploy.
func (s *Server) setupRules(ctx context.Context) {
	if s.options.LocalStateDir == "" {
		return
	}

	store, err := rules.Open(s.options.LocalStateDir, clock.Now)
	if err != nil {
		userLog(ctx).Errorf("unable to read the backup rules, policies are left as they are: %v", err)

		return
	}

	s.rules = store
}

// effectiveIgnore returns the ignore list Kopia uses for a source.
func effectiveIgnore(ctx context.Context, rep repo.Repository, si snapshot.SourceInfo) ([]string, error) {
	p, _, _, err := policy.GetEffectivePolicy(ctx, rep, si)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read the effective policy")
	}

	return p.FilesPolicy.IgnoreRules, nil
}

// resolveEffectiveRules returns the Exclude/Include rules that apply to one (source, repoID) bucket, read
// live from the templates -- nothing is copied into the pair. They come weakest first, own rows LAST, so
// they are the ones fs/ignorefs.go's sequential, last-match-wins evaluation honors: that is what makes a
// Source-level Include override a broader Global Exclude, and a Target override its Source. repoID=="" resolves
// the Source bucket (no target tier).
//
// A source on a target reads Global, then its Source template and its Target template when it uses them,
// then the rows typed on the pair itself. An explicitly respectUpstream=false bucket with no rows of its
// own legitimately resolves to an EMPTY list, not to upstream's.
func (s *Server) resolveEffectiveRules(si snapshot.SourceInfo, repoID string) []rules.Rule {
	store := s.rules
	if store == nil {
		return nil
	}

	if si.Path != "" && repoID != "" {
		return resolvePair(store, si.Path, repoID)
	}

	return resolveBucket(store, si.Path, repoID)
}

// resolvePair is the rules of a source on a target: see resolveEffectiveRules.
func resolvePair(store *rules.Store, source, repoID string) []rules.Rule {
	own := store.BucketRules(source, repoID, rules.RuleExclude, rules.RuleInclude)

	if !store.RespectsUpstream(source, repoID) {
		return own
	}

	var out []rules.Rule

	used := store.AppliedTemplates(source, repoID)

	for _, ref := range []rules.TemplateRef{{Level: rules.TemplateGlobal}, {Level: rules.TemplateSource, Key: source}, {Level: rules.TemplateTarget, Key: repoID}} {
		if ref.Level != rules.TemplateGlobal && !containsRef(used, ref) {
			continue
		}

		if ref.Level == rules.TemplateSource && !store.RespectsUpstream(source, "") {
			out = nil // the Source template asks not to inherit Global
		}

		out = append(out, store.TemplateRules(ref)...)
	}

	return append(out, own...)
}

func resolveBucket(store *rules.Store, source, repoID string) []rules.Rule {
	own := store.BucketRules(source, repoID, rules.RuleExclude, rules.RuleInclude)

	if source == "" && repoID == "" {
		// Global has no upstream.
		return own
	}

	if !store.RespectsUpstream(source, repoID) {
		return own
	}

	// a Source or Target template follows Global
	upstream := resolveBucket(store, "", "")

	return append(upstream, own...) //nolint:gocritic // own is a fresh BucketRules() slice, safe to append onto upstream's tail
}

// restoreRule is the Server-level half of restoring a removed rule: Store.Restore is purely mechanical
// (restores into whatever bucket it's told), since internal/rules has no idea whether a repo assignment
// still exists. This looks up the removed rule's original (Source, RepoID), and -- for a Target-level
// removal whose repo is no longer assigned to that source, or a Source-level removal whose source no
// longer exists -- falls back a level (target -> source -> global), matching the prototype.
func (s *Server) restoreRule(id string) (rules.Rule, bool, error) {
	store := s.rules
	if store == nil {
		return rules.Rule{}, false, nil
	}

	var target *rules.RemovedRule

	for _, r := range store.Removed() {
		if r.ID == id {
			t := r
			target = &t
		}
	}

	if target == nil {
		return rules.Rule{}, false, nil
	}

	source, repoID := target.Source, target.RepoID

	// no source with a repo id is that repo's Target template, which has no assignment to check
	if repoID != "" && source != "" && !s.repoAssignedToSource(repoID, source) {
		repoID = ""
	}

	if source != "" && repoID == "" && !s.sourceKnown(source) {
		source = ""
	}

	return store.Restore(id, source, repoID)
}

// repoAssignedToSource reports whether repoID is still recorded as assigned to source (regardless of
// whether that repo is connected right now -- the same authoritative data the assignment pages read).
func (s *Server) repoAssignedToSource(repoID, source string) bool {
	if s.options.LocalDB == nil {
		return false
	}

	assignments, err := s.options.LocalDB.AllAssignments()
	if err != nil {
		return false
	}

	for _, a := range assignments {
		if a.RepoID == repoID && a.Source.Path == source {
			return true
		}
	}

	return false
}

// sourceKnown reports whether source is still assigned to any repo at all.
func (s *Server) sourceKnown(source string) bool {
	if s.options.LocalDB == nil {
		return false
	}

	assignments, err := s.options.LocalDB.AllAssignments()
	if err != nil {
		return false
	}

	for _, a := range assignments {
		if a.Source.Path == source {
			return true
		}
	}

	return false
}
