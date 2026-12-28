package server

import (
	"context"
	"sort"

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

// exclusionTarget names a policy in the reports: "global" or the source folder.
func exclusionTarget(si snapshot.SourceInfo) string {
	if si == policy.GlobalPolicySourceInfo {
		return "global"
	}

	return si.Path
}

// localSources lists the snapshot sources of this host and user that are known to the server or have a policy.
// A source retired from id (see isRetired) is excluded even though its policy is deliberately left in place --
// otherwise a retired source's drift would keep failing this check forever with no live source to fix it from.
func (s *Server) exclusionSources(ctx context.Context, id string, rep repo.Repository) ([]snapshot.SourceInfo, error) {
	opts := rep.ClientOptions()
	seen := map[snapshot.SourceInfo]bool{}

	add := func(si snapshot.SourceInfo) {
		if si.Path != "" && si.Host == opts.Hostname && si.UserName == opts.Username && !isRetired(s, id, si) {
			seen[si] = true
		}
	}

	for si := range s.snapshotAllSourceManagers(id) {
		add(si)
	}

	pols, err := policy.ListPolicies(ctx, rep)
	if err != nil {
		return nil, errors.Wrap(err, "unable to list policies")
	}

	for _, p := range pols {
		add(p.Target())
	}

	out := make([]snapshot.SourceInfo, 0, len(seen))
	for si := range seen {
		out = append(out, si)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })

	return out, nil
}

// definedIgnore returns the ignore list set on one policy itself (nil when it has none or no policy).
func definedIgnore(ctx context.Context, rep repo.Repository, si snapshot.SourceInfo) ([]string, error) {
	p, err := policy.GetDefinedPolicy(ctx, rep, si)
	if errors.Is(err, policy.ErrPolicyNotFound) {
		return nil, nil
	}

	if err != nil {
		return nil, errors.Wrap(err, "unable to read policy")
	}

	return p.FilesPolicy.IgnoreRules, nil
}

// effectiveIgnore returns the ignore list Kopia uses for a source.
func effectiveIgnore(ctx context.Context, rep repo.Repository, si snapshot.SourceInfo) ([]string, error) {
	p, _, _, err := policy.GetEffectivePolicy(ctx, rep, si)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read the effective policy")
	}

	return p.FilesPolicy.IgnoreRules, nil
}

// setDefinedIgnore sets the ignore list of one policy, leaving everything else in it as it is.
func setDefinedIgnore(ctx context.Context, rep repo.Repository, si snapshot.SourceInfo, patterns []string) error {
	return errors.Wrap(repo.WriteSession(ctx, rep, repo.WriteSessionOptions{Purpose: "ExclusionRules"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		pol, err := policy.GetDefinedPolicy(ctx, w, si)

		switch {
		case errors.Is(err, policy.ErrPolicyNotFound):
			if len(patterns) == 0 {
				return nil
			}

			pol = &policy.Policy{}
		case err != nil:
			return errors.Wrap(err, "unable to read policy")
		}

		if len(patterns) == 0 {
			pol.FilesPolicy.IgnoreRules = nil
		} else {
			pol.FilesPolicy.IgnoreRules = rules.Unique(patterns)
		}

		return errors.Wrap(policy.SetPolicy(ctx, w, si, pol), "unable to save policy")
	}), "unable to change the policy of "+exclusionTarget(si))
}

// ensureExclusionsImported sets the rules up from the ignore lists the policies have now, once.
func (s *Server) ensureExclusionsImported(ctx context.Context, id string, rep repo.Repository) error {
	store := s.rules
	if store == nil || store.Imported() {
		return nil
	}

	global, err := definedIgnore(ctx, rep, policy.GlobalPolicySourceInfo)
	if err != nil {
		return err
	}

	sources, err := s.exclusionSources(ctx, id, rep)
	if err != nil {
		return err
	}

	bySource := map[string][]string{}

	for _, si := range sources {
		ps, err := definedIgnore(ctx, rep, si)
		if err != nil {
			return err
		}

		if len(ps) > 0 {
			bySource[si.Path] = ps
		}
	}

	if _, err := store.Import(global, bySource); err != nil {
		return errors.Wrap(err, "unable to import the existing ignore rules")
	}

	// a source keeps following the list it had: its pair on this repo uses the Source template the list became
	for path := range bySource {
		ref := rules.TemplateRef{Level: rules.TemplateSource, Key: rules.NormalizeSource(path)}
		if err := s.rules.AddTemplate(ref, path, id); err != nil {
			return errors.Wrap(err, "unable to record the template a source uses")
		}
	}

	// the rules are the only copy now: a list left in a policy would hide them
	return s.clearIgnoreLists(ctx, id, rep)
}

// clearIgnoreLists removes the ignore list from every source's own policy on rep. Ignore lists are never written
// into policies any more -- the rules reach Kopia's merge as their own layer -- and one left behind would hide them.
func (s *Server) clearIgnoreLists(ctx context.Context, id string, rep repo.Repository) error {
	sources, err := s.exclusionSources(ctx, id, rep)
	if err != nil {
		return err
	}

	for _, si := range sources {
		if err := setDefinedIgnore(ctx, rep, si, nil); err != nil {
			return err
		}
	}

	return nil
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
