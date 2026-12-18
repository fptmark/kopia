package server

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/pkg/errors"
	"golang.org/x/sync/errgroup"

	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// maxRulesPushConcurrency bounds how many repos a single pushRulesToAssignedRepos call writes to at once,
// so one Global-level rule edit's latency doesn't scale with the whole deployment's repo count.
const maxRulesPushConcurrency = 4

// Kopia uses the ignore list of the most specific policy that has one and ignores the lists of the policies
// above it. The exclusion rules are two sets (global, and per source); this file writes them into Kopia's
// policies so that what Kopia does is what the sets say:
//
//   - the global policy's list is the global set;
//   - a source whose own set is empty has no list of its own, so it follows the global one;
//   - a source with its own rules gets a list of the global set plus its own;
//   - if a policy in between still hides the result, the source gets the full list.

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

	_, err = store.Import(global, bySource)

	return errors.Wrap(err, "unable to import the existing ignore rules")
}

// exclusionChange is what was written to one policy.
type exclusionChange struct {
	Target string   `json:"target"`
	Before []string `json:"before"`
	After  []string `json:"after"`
}

// resolveEffectiveRules returns the Exclude/Include rules that should actually apply to one (source,
// repoID) bucket: the upstream bucket's resolved rows (recursively: global, then source, then target),
// followed by this bucket's own rows -- own rows come LAST so they are the ones fs/ignorefs.go's
// sequential, last-match-wins evaluation actually honors. This is what makes a Source-level Include
// genuinely override a broader Global Exclude, and a Target override genuinely override its Source: the
// whole reason Include and Target levels exist. repoID=="" resolves the Source bucket (no target tier).
// No "empty bucket" special case: an explicitly respectUpstream=false bucket with zero rows of its own
// legitimately resolves to an EMPTY list, not to upstream's.
func (s *Server) resolveEffectiveRules(si snapshot.SourceInfo, repoID string) []rules.Rule {
	store := s.rules
	if store == nil {
		return nil
	}

	return resolveBucket(store, si.Path, repoID)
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

	var upstreamSource, upstreamRepoID string
	if repoID != "" {
		upstreamSource, upstreamRepoID = source, "" // Target -> Source
	} else {
		upstreamSource, upstreamRepoID = "", "" // Source -> Global
	}

	upstream := resolveBucket(store, upstreamSource, upstreamRepoID)

	return append(upstream, own...) //nolint:gocritic // own is a fresh BucketRules() slice, safe to append onto upstream's tail
}

// applyExclusions writes the rules into the policies of the given sources, and into the global policy when
// includeGlobal is set. A policy is only written when its list differs. repoID names which bucket's Target
// tier (if any) to resolve for each source -- the repo rep itself is being written to, so repoID should be
// that repo's own id (empty is fine too: no Target tier ever applies, same as before Target levels
// existed).
func (s *Server) applyExclusions(ctx context.Context, rep repo.Repository, repoID string, sources []snapshot.SourceInfo, includeGlobal bool) ([]exclusionChange, error) {
	store := s.rules
	changes := []exclusionChange{}

	// kopiaWant is already real Kopia syntax (ToKopiaLines did the house-syntax translation); have and the
	// policy itself are real Kopia syntax too (what fs/ignorefs.go actually parses), so no further
	// translation happens here -- see rules.ToKopiaSyntax's own doc comment on why it is not safe to call
	// twice on the same string.
	write := func(si snapshot.SourceInfo, kopiaWant []string) error {
		have, err := definedIgnore(ctx, rep, si)
		if err != nil {
			return err
		}

		if rules.SameSet(have, kopiaWant) {
			return nil
		}

		if err := setDefinedIgnore(ctx, rep, si, kopiaWant); err != nil {
			return err
		}

		changes = append(changes, exclusionChange{Target: exclusionTarget(si), Before: rules.Unique(have), After: rules.Unique(kopiaWant)})

		return nil
	}

	if includeGlobal {
		if err := write(policy.GlobalPolicySourceInfo, rules.ToKopiaLines(store.BucketRules("", "", rules.RuleExclude, rules.RuleInclude))); err != nil {
			return changes, err
		}
	}

	for _, si := range sources {
		net := rules.ToKopiaLines(s.resolveEffectiveRules(si, repoID))

		// hasOwnOverride is true when this (source, repoID) bucket, or the Source bucket it falls back to
		// (for a Target-scoped write), has rows of its own -- anything other than pure Global inheritance.
		// Checking only the exact (source, repoID) bucket would miss a Source-level override on a
		// Target-scoped write when that target has no override of its own: net would already include the
		// Source's own rows (resolveEffectiveRules walks the whole chain), but this gate would wrongly see
		// nothing and try to inherit, then immediately overwrite itself once the effective-policy check
		// below notices the mismatch -- two writes (and two exclusionChange entries) for one real change.
		hasOwnOverride := len(store.BucketRules(si.Path, "", rules.RuleExclude, rules.RuleInclude)) > 0 ||
			(repoID != "" && len(store.BucketRules(si.Path, repoID, rules.RuleExclude, rules.RuleInclude)) > 0)

		var want []string
		if hasOwnOverride {
			want = net
		}

		if err := write(si, want); err != nil {
			return changes, err
		}

		// a policy between this one and the global one can still hide the list: then the source says it all
		if want == nil {
			effPol, err := effectiveIgnore(ctx, rep, si)
			if err != nil {
				return changes, err
			}

			if !rules.SameSet(effPol, net) {
				if err := write(si, net); err != nil {
					return changes, err
				}
			}
		}
	}

	// from now on a policy that differs from the rules is a problem worth an alert
	if err := store.MarkReconciled(); err != nil {
		return changes, errors.Wrap(err, "unable to record that the rules were applied")
	}

	return changes, nil
}

// pushRulesToAssignedRepos resolves and writes one source's effective rules into every repo it is
// assigned to (per LocalDB's real assignment table, the same data GET /api/v1/sources-all reads), skipping
// a repo that is registered but not currently connected -- that repo's policy catches up the next time it
// connects (see the ConnectRepo hook below). Partial failure doesn't block the rest: the store is already
// saved regardless, so a repo that fails here just has a policy that doesn't match the rules yet, which
// the drift check surfaces, same as any other apply failure.
//
// Concurrency / lock order: multi-target-design.md requires serverMutex be held before taskScheduler.mu,
// never the reverse, and nothing holding taskScheduler.mu may touch s.repos/serverMutex. This snapshots the
// connected repos assigned to the source under a brief serverMutex.RLock, releases it, then does the
// (possibly slow, network-bound) per-repo repo.WriteSession calls with no server or store lock held, and
// with bounded concurrency across repos (errgroup, maxRulesPushConcurrency) rather than sequentially -- a
// Global-level edit can otherwise fan out to every source x every repo and make that one API call's
// latency scale with the whole deployment's size.
// generateSTRules builds source/repoID's full rule set from every applicable template (see
// rules.Store.Generate) and immediately pushes it live into rep's own native policy -- the same
// write-if-differs step any Add/Remove through the HTTP API already goes through (applyExclusions), so
// a brand-new source/target assignment ends up with exactly the policy a later propagate would also
// produce. rep must be repoID's own already-connected repository.Repository; Generate only ever writes
// into this one (source, repoID) bucket, so there is nothing to fan out to any other repo the source may
// also be assigned to.
func (s *Server) generateSTRules(ctx context.Context, rep repo.Repository, source, repoID string) ([]exclusionChange, error) {
	if _, err := s.rules.Generate(source, repoID); err != nil {
		return nil, errors.Wrap(err, "unable to generate rules")
	}

	opts := rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: source}

	return s.applyExclusions(ctx, rep, repoID, []snapshot.SourceInfo{si}, false)
}

// propagateSTRules re-applies one changed template (see rules.Store.ApplyTemplate) onto a concrete
// (source, repoID) assignment and pushes the result live, the same way generateSTRules does. Only valid
// for an assignment that was already generated at least once (see ApplyTemplate's own doc comment on
// RespectsUpstream) -- the caller (a future propagate endpoint, Stage 3) is responsible for only offering
// this on assignments that are.
func (s *Server) propagateSTRules(ctx context.Context, rep repo.Repository, level, key, source, repoID string) ([]exclusionChange, error) {
	if _, err := s.rules.ApplyTemplate(level, key, source, repoID); err != nil {
		return nil, errors.Wrap(err, "unable to propagate template")
	}

	opts := rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: source}

	return s.applyExclusions(ctx, rep, repoID, []snapshot.SourceInfo{si}, false)
}

func (s *Server) pushRulesToAssignedRepos(ctx context.Context, si snapshot.SourceInfo) ([]exclusionChange, error) {
	if s.options.LocalDB == nil {
		return nil, nil
	}

	assignments, err := s.options.LocalDB.AllAssignments()
	if err != nil {
		return nil, errors.Wrap(err, "unable to read source assignments")
	}

	type repoWrite struct {
		id  string
		rep repo.Repository
	}

	var targets []repoWrite

	s.serverMutex.RLock()

	for _, a := range assignments {
		if a.Source != si {
			continue
		}

		if cr := s.repos[a.RepoID]; cr != nil {
			targets = append(targets, repoWrite{id: a.RepoID, rep: cr.rep})
		}
	}

	s.serverMutex.RUnlock()

	if len(targets) == 0 {
		return nil, nil
	}

	var (
		mu      sync.Mutex
		changes []exclusionChange
	)

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(maxRulesPushConcurrency)

	for _, t := range targets {
		t := t

		g.Go(func() error {
			cs, err := s.applyExclusions(gctx, t.rep, t.id, []snapshot.SourceInfo{si}, false)
			if err != nil {
				userLog(ctx).Errorf("unable to apply backup rules to %s on repo %s: %v", si.Path, t.id, err)
				return nil //nolint:nilerr // partial failure doesn't block the other repos; drift check surfaces it
			}

			mu.Lock()
			changes = append(changes, cs...)
			mu.Unlock()

			return nil
		})
	}

	_ = g.Wait() // every Go() above already swallows its own error

	return changes, nil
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
// whether that repo is connected right now -- the same authoritative data pushRulesToAssignedRepos reads).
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

// exclusionDrift says where what Kopia will do differs from the rules.
type exclusionDrift struct {
	Target   string   `json:"target"`
	Expected []string `json:"expected"`
	Actual   []string `json:"actual"`
	Missing  []string `json:"missing"`
	Extra    []string `json:"extra"`
}

// exclusionDriftReport compares, for the global policy and every source, the list Kopia uses with the rules.
func (s *Server) exclusionDriftReport(ctx context.Context, id string, rep repo.Repository) ([]exclusionDrift, error) {
	store := s.rules
	out := []exclusionDrift{}

	// checkKopia compares an expected list already in real Kopia syntax (Include's "!" prefix included)
	// against the policy's actual list.
	checkKopia := func(si snapshot.SourceInfo, expected, actual []string) {
		if rules.SameSet(expected, actual) {
			return
		}

		out = append(out, exclusionDrift{
			Target:   exclusionTarget(si),
			Expected: rules.Unique(expected),
			Actual:   rules.Unique(actual),
			Missing:  rules.Difference(expected, actual),
			Extra:    rules.Difference(actual, expected),
		})
	}

	// check takes expected in house syntax (no "!" for Include) and translates anchoring only -- kept for
	// the global check below, which has no Target tier and no Include/"!" concern historically.
	check := func(si snapshot.SourceInfo, houseExpected, actual []string) {
		checkKopia(si, rules.ToKopiaSyntaxAll(houseExpected), actual)
	}

	global, err := definedIgnore(ctx, rep, policy.GlobalPolicySourceInfo)
	if err != nil {
		return nil, err
	}

	check(policy.GlobalPolicySourceInfo, store.GlobalPatterns(), global)

	sources, err := s.exclusionSources(ctx, id, rep)
	if err != nil {
		return nil, err
	}

	for _, si := range sources {
		eff, err := effectiveIgnore(ctx, rep, si)
		if err != nil {
			return nil, err
		}

		// store.NetPatterns is Source+Global only, by design (it never looks at RepoID) -- it would flag
		// any correctly-applied Target-level rule as permanent drift, since id's own repo can have its own
		// Target bucket on top. resolveEffectiveRules(si, id) is the same repo-aware resolution
		// pushRulesToAssignedRepos actually writes with, so it's what "no drift" has to mean here.
		expected := rules.ToKopiaLines(s.resolveEffectiveRules(si, id))
		checkKopia(si, expected, eff)
	}

	return out, nil
}

// exclusionDriftHeadline describes drift in plain language for the health check's one-line summary --
// no counts and no pattern names here, since those only make sense with the Details dialog's structured
// per-target breakdown (ExclusionDrift) to back them up; see exclusionDriftDetails.
func exclusionDriftHeadline(d []exclusionDrift) string {
	if len(d) == 1 {
		return exclusionDriftOneLine(d[0].Target)
	}

	return fmt.Sprintf("%d policies don't match their Ignores rules", len(d))
}

func exclusionDriftOneLine(target string) string {
	if target == "global" {
		return "the global policy doesn't match the Ignores rules"
	}

	return fmt.Sprintf("%s's backup policy doesn't match its Ignores rules", target)
}

// exclusionCheck is the health check that Kopia's policies still say what the rules say. It reports nothing
// (ok is false) when the rules are not set up or not imported yet, since there is nothing to compare with, and
// it only fails once the rules have been applied: before that the policies are expected to differ.
func (s *Server) exclusionCheck(ctx context.Context, id string, rep repo.Repository) (verifyCheck, bool) {
	if s.rules == nil || !s.rules.Imported() {
		return verifyCheck{}, false
	}

	drift, err := s.exclusionDriftReport(ctx, id, rep)
	if err != nil {
		return failed(checkExclusions, "unable to compare: "+err.Error()), true
	}

	if len(drift) == 0 {
		return passed(checkExclusions, fmt.Sprintf("%d rules, all in force", len(s.rules.Rules()))), true
	}

	details := exclusionDriftDetails(drift)

	// the rules have never been applied: the difference is expected and is shown on the Ignores page
	if !s.rules.Reconciled() {
		c := passed(checkExclusions, "not applied to the policies yet -- "+exclusionDriftHeadline(drift))
		c.ExclusionDrift = details

		return c, true
	}

	c := failed(checkExclusions, exclusionDriftHeadline(drift))
	c.ExclusionDrift = details

	return c, true
}

// exclusionDriftDetails converts drift's internal shape to the wire shape the GUI's Details dialog reads
// -- the actual missing/extra pattern strings, not just exclusionDriftSummary's bare counts.
func exclusionDriftDetails(d []exclusionDrift) []serverapi.ExclusionDriftDetail {
	out := make([]serverapi.ExclusionDriftDetail, 0, len(d))

	for _, x := range d {
		out = append(out, serverapi.ExclusionDriftDetail{Target: x.Target, Missing: x.Missing, Extra: x.Extra})
	}

	return out
}
