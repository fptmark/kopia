package server

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
)

const (
	maxExclusionRulesPerRequest = 500
	exclusionPreviewTimeout     = 90 * time.Second
	exclusionPreviewTop         = 10
	maxExclusionCoveredPaths    = 2000
)

func exclusionServer(rc requestContext) (*Server, *apiError) {
	if srv, ok := rc.srv.(*Server); ok && srv.rules != nil {
		return srv, nil
	}

	return nil, requestError(serverapi.ErrorNotConnected, "exclusion rules are not set up")
}

type exclusionSourceRow struct {
	Path     string `json:"path"`
	Host     string `json:"host"`
	UserName string `json:"userName"`
	Own      int    `json:"ownRules"`
	Net      int    `json:"netRules"`
	InSync   bool   `json:"inSync"`
}

type exclusionsResponse struct {
	Rules    []rules.Rule         `json:"rules"`
	Removed  []rules.RemovedRule  `json:"removed"`
	Sources  []exclusionSourceRow `json:"sources"`
	Drift    []exclusionDrift     `json:"drift"`
	Imported bool                 `json:"imported"`
}

func handleExclusionsList(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	if err := srv.ensureExclusionsImported(ctx, rc.repoID, rc.rep); err != nil {
		return nil, internalServerError(err)
	}

	sources, err := srv.exclusionSources(ctx, rc.repoID, rc.rep)
	if err != nil {
		return nil, internalServerError(err)
	}

	drift, err := srv.exclusionDriftReport(ctx, rc.repoID, rc.rep)
	if err != nil {
		return nil, internalServerError(err)
	}

	bad := map[string]bool{}
	for _, d := range drift {
		bad[d.Target] = true
	}

	store := srv.rules

	out := &exclusionsResponse{
		Rules:    store.Rules(),
		Removed:  store.Removed(),
		Sources:  []exclusionSourceRow{},
		Drift:    drift,
		Imported: store.Imported(),
	}

	for _, si := range sources {
		out.Sources = append(out.Sources, exclusionSourceRow{
			Path:     si.Path,
			Host:     si.Host,
			UserName: si.UserName,
			Own:      len(store.SourcePatterns(si.Path)),
			Net:      len(store.NetPatterns(si.Path)),
			InSync:   !bad[si.Path],
		})
	}

	return out, nil
}

type exclusionRuleRequest struct {
	// Level is "global", "source", "repo" or "target"; empty defaults to "source" (today's implicit
	// behavior, unchanged for a caller that never sends it). "global" forces Source empty server-side
	// (and rejects a non-empty body Source); "source" requires a non-empty Source; "repo" is the Target
	// *template* (rejects a non-empty body Source, same as global); "target" is a concrete source/target
	// override and requires a non-empty Source. "repo" and "target" both always take their RepoID from
	// the URL's {repoID} alias (rc.repoID) -- never from the body, so there is nothing to validate a body
	// value against.
	Level   string `json:"level"`
	Source  string `json:"source"`
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
	// Type is "exclude" or "include"; empty defaults to "exclude" (today's only type on this endpoint).
	Type string `json:"type"`
}

type exclusionAddRequest struct {
	Rules   []exclusionRuleRequest `json:"rules"`
	AddedBy string                 `json:"addedBy"`
}

// resolveLevel applies one rule request's Level/Source/Type to a Rule, deriving RepoID from rc.repoID for
// "target" (never from the request body -- see exclusionRuleRequest's own doc comment).
func resolveLevel(rc requestContext, r exclusionRuleRequest) (source, repoID string, ruleType rules.RuleType, _ error) {
	switch t := r.Type; t {
	case "", "exclude":
		ruleType = rules.RuleExclude
	case "include":
		ruleType = rules.RuleInclude
	default:
		return "", "", "", errors.New("type must be exclude or include")
	}

	level := r.Level
	if level == "" {
		// no Level sent at all: infer it the way this endpoint always has, from whether Source is empty,
		// rather than defaulting to "source" outright -- that would reject the existing, still-supported
		// way to add a global rule (omit source entirely).
		if r.Source == "" {
			level = "global"
		} else {
			level = "source"
		}
	}

	switch level {
	case "source":
		if r.Source == "" {
			return "", "", "", errors.New("source is required")
		}

		return rules.NormalizeSource(r.Source), "", ruleType, nil
	case "global":
		if r.Source != "" {
			return "", "", "", errors.New("a global rule has no source")
		}

		return "", "", ruleType, nil
	case "target":
		if r.Source == "" {
			return "", "", "", errors.New("source is required")
		}

		return rules.NormalizeSource(r.Source), rc.repoID, ruleType, nil
	case "repo":
		if r.Source != "" {
			return "", "", "", errors.New("a target-template rule has no source")
		}

		return "", rc.repoID, ruleType, nil
	default:
		return "", "", "", errors.New("level must be global, source, repo or target")
	}
}

type exclusionAddResponse struct {
	Added     []rules.Rule      `json:"added"`
	Existing  []rules.Rule      `json:"existing"`
	Changes   []exclusionChange `json:"changes"`
	ApplyFail string            `json:"applyError,omitempty"`
}

// sourcesAffectedBy returns the sources a change to these rules touches, and whether the global policy is.
func (s *Server) sourcesAffectedBy(ctx context.Context, id string, rep repo.Repository, rs []rules.Rule) (srcs []snapshot.SourceInfo, global bool, _ error) {
	all, err := s.exclusionSources(ctx, id, rep)
	if err != nil {
		return nil, false, err
	}

	paths := map[string]bool{}

	for _, r := range rs {
		if r.Global() {
			global = true
		} else {
			paths[r.Source] = true
		}
	}

	for _, si := range all {
		if global || paths[si.Path] {
			srcs = append(srcs, si)
		}
	}

	return srcs, global, nil
}

func handleExclusionsAdd(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionAddRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	if len(req.Rules) == 0 || len(req.Rules) > maxExclusionRulesPerRequest {
		return nil, requestError(serverapi.ErrorMalformedRequest, "send between 1 and 500 rules")
	}

	switch req.AddedBy {
	case "", rules.AddedManual, rules.AddedCompare, rules.AddedFailed:
	default:
		return nil, requestError(serverapi.ErrorMalformedRequest, "unknown addedBy")
	}

	// check every pattern before adding any
	for _, r := range req.Rules {
		if _, err := rules.NewMatcher(r.Pattern); err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, r.Pattern+": "+err.Error())
		}
	}

	if err := srv.ensureExclusionsImported(ctx, rc.repoID, rc.rep); err != nil {
		return nil, internalServerError(err)
	}

	out := &exclusionAddResponse{Added: []rules.Rule{}, Existing: []rules.Rule{}, Changes: []exclusionChange{}}

	var touched []rules.Rule

	for _, r := range req.Rules {
		source, repoID, ruleType, err := resolveLevel(rc, r)
		if err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
		}

		rule, created, err := srv.rules.Add(rules.Rule{Source: source, RepoID: repoID, Type: ruleType, Pattern: r.Pattern, Note: r.Note, AddedBy: req.AddedBy})
		if err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
		}

		if created {
			out.Added = append(out.Added, rule)
			touched = append(touched, rule)
		} else {
			out.Existing = append(out.Existing, rule)
		}
	}

	if len(touched) == 0 {
		return out, nil
	}

	changes, applyErr := srv.applyTouchedRules(ctx, rc, touched)
	out.Changes = changes

	if applyErr != nil {
		// the rules are saved; the drift check shows that Kopia does not follow them yet
		out.ApplyFail = applyErr.Error()
	}

	return out, nil
}

// applyTouchedRules writes the policies affected by a batch of just-added/edited/removed/moved/restored
// rules. A Global- or Source-scoped rule (RepoID == "") is applied synchronously to the request's own
// rc.rep right away -- so a caller that never deals with other repos still sees its change take effect,
// same as before Target levels and fan-out existed -- then fanned out to every other repo it's actually
// assigned to, via pushRulesToAssignedRepos.
//
// A Target-scoped rule (RepoID set) is NEVER applied through rc.rep: unlike Add (where resolveLevel always
// derives RepoID from the request's own {repoID} alias, so rc.rep is guaranteed to be that same repo),
// Edit/Remove/Move/Restore operate on an existing rule found by id, whose RepoID can be a different repo
// than whatever alias the HTTP request happened to come in through -- rc.rep would then be the wrong repo
// entirely. pushRulesToAssignedRepos looks the repo up by the rule's own RepoID instead, so it is correct
// regardless of which alias the request used.
func (s *Server) applyTouchedRules(ctx context.Context, rc requestContext, touched []rules.Rule) ([]exclusionChange, error) {
	opts := rc.rep.ClientOptions()

	var globalOrSource []rules.Rule

	targetSources := map[snapshot.SourceInfo]bool{}

	for _, r := range touched {
		if r.EffectiveType() == rules.RuleIgnore {
			continue // never touches Kopia policy
		}

		if r.RepoID == "" {
			globalOrSource = append(globalOrSource, r)
			continue
		}

		targetSources[snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: r.Source}] = true
	}

	var (
		changes  []exclusionChange
		applyErr error
	)

	if len(globalOrSource) > 0 {
		srcs, global, err := s.sourcesAffectedBy(ctx, rc.repoID, rc.rep, globalOrSource)
		if err != nil {
			return nil, err
		}

		changes, applyErr = s.applyExclusions(ctx, rc.rep, rc.repoID, srcs, global)

		for _, si := range srcs {
			if cs, err := s.pushRulesToAssignedRepos(ctx, si); err != nil {
				userLog(ctx).Errorf("unable to fan out backup rules for %s: %v", si.Path, err)
			} else {
				changes = append(changes, cs...)
			}
		}
	}

	for si := range targetSources {
		cs, err := s.pushRulesToAssignedRepos(ctx, si)
		if err != nil {
			userLog(ctx).Errorf("unable to apply backup rules for %s: %v", si.Path, err)

			if applyErr == nil {
				applyErr = err
			}

			continue
		}

		changes = append(changes, cs...)
	}

	return changes, applyErr
}

type exclusionRemoveResponse struct {
	Removed   rules.Rule        `json:"removed"`
	Changes   []exclusionChange `json:"changes"`
	ApplyFail string            `json:"applyError,omitempty"`
}

func handleExclusionsRemove(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	rule, ok, err := srv.rules.Remove(rc.muxVar("id"))
	if err != nil {
		return nil, internalServerError(err)
	}

	if !ok {
		return nil, notFoundError("rule not found")
	}

	out := &exclusionRemoveResponse{Removed: rule, Changes: []exclusionChange{}}

	changes, applyErr := srv.applyTouchedRules(ctx, rc, []rules.Rule{rule})
	out.Changes = changes

	if applyErr != nil {
		out.ApplyFail = applyErr.Error()
	}

	return out, nil
}

type exclusionEditRequest struct {
	Pattern string `json:"pattern"`
	// Type is "exclude" or "include"; empty keeps the rule's current type (so a plain pattern-only edit,
	// as every caller sent before Include existed, can't silently flip an Include row back to Exclude).
	Type string `json:"type"`
}

type exclusionEditResponse struct {
	Rule      rules.Rule        `json:"rule"`
	Changes   []exclusionChange `json:"changes"`
	ApplyFail string            `json:"applyError,omitempty"`
}

// handleExclusionsEdit rewrites a rule's pattern (and optionally its Exclude/Include type) in place and
// re-applies the sources it affects, the same way adding or removing a rule does -- the rule keeps its
// id, so the GUI's table row doesn't jump. Kind/Expires are never touched here: they're Ignore-errors-only
// fields, handled by api_ignored_errors.go's own edit handler instead.
func handleExclusionsEdit(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionEditRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	id := rc.muxVar("id")

	ruleType := rules.RuleExclude

	for _, r := range srv.rules.Rules() {
		if r.ID == id {
			ruleType = r.EffectiveType()
		}
	}

	switch req.Type {
	case "":
	case "exclude":
		ruleType = rules.RuleExclude
	case "include":
		ruleType = rules.RuleInclude
	default:
		return nil, requestError(serverapi.ErrorMalformedRequest, "type must be exclude or include")
	}

	rule, ok, err := srv.rules.Edit(id, req.Pattern, ruleType, "", 0)
	if err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, err.Error())
	}

	if !ok {
		return nil, notFoundError("rule not found")
	}

	out := &exclusionEditResponse{Rule: rule, Changes: []exclusionChange{}}

	changes, applyErr := srv.applyTouchedRules(ctx, rc, []rules.Rule{rule})
	out.Changes = changes

	if applyErr != nil {
		out.ApplyFail = applyErr.Error()
	}

	return out, nil
}

type exclusionNetResponse struct {
	Source    string          `json:"source"`
	Rules     []rules.NetRule `json:"rules"`
	Effective []string        `json:"effective"`
	Missing   []string        `json:"missing"`
	Extra     []string        `json:"extra"`
	InSync    bool            `json:"inSync"`
}

func handleExclusionsNet(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	src := rules.NormalizeSource(rc.queryParam("source"))
	if src == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required")
	}

	opts := rc.rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: src}

	eff, err := effectiveIgnore(ctx, rc.rep, si)
	if err != nil {
		return nil, internalServerError(err)
	}

	// net arrives in house syntax; eff is read straight from the policy, in real Kopia syntax -- translate
	// before comparing (see rules.ToKopiaSyntax).
	net := rules.ToKopiaSyntaxAll(srv.rules.NetPatterns(src))

	return &exclusionNetResponse{
		Source:    src,
		Rules:     srv.rules.Net(src),
		Effective: rules.Unique(eff),
		Missing:   rules.Difference(net, eff),
		Extra:     rules.Difference(eff, net),
		InSync:    rules.SameSet(net, eff),
	}, nil
}

type exclusionReconcileRequest struct {
	// Sources limits the sources; empty means all, and the global policy.
	Sources []string `json:"sources"`
}

func handleExclusionsReconcile(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionReconcileRequest
	if len(rc.body) > 0 {
		if err := json.Unmarshal(rc.body, &req); err != nil {
			return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
		}
	}

	all, err := srv.exclusionSources(ctx, rc.repoID, rc.rep)
	if err != nil {
		return nil, internalServerError(err)
	}

	srcs := all

	if len(req.Sources) > 0 {
		want := map[string]bool{}
		for _, p := range req.Sources {
			want[rules.NormalizeSource(p)] = true
		}

		srcs = nil

		for _, si := range all {
			if want[si.Path] {
				srcs = append(srcs, si)
			}
		}
	}

	changes, err := srv.applyExclusions(ctx, rc.rep, rc.repoID, srcs, len(req.Sources) == 0)
	if err != nil {
		return nil, internalServerError(err)
	}

	return map[string]any{"changes": changes}, nil
}

type exclusionPreviewRequest struct {
	Source   string   `json:"source"`
	Patterns []string `json:"patterns"`
}

type exclusionMatch struct {
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
	Files int64  `json:"files"`
}

type exclusionPreviewResult struct {
	Pattern string           `json:"pattern"`
	Error   string           `json:"error,omitempty"`
	Matches int              `json:"matches"`
	Files   int64            `json:"files"`
	Bytes   int64            `json:"bytes"`
	Top     []exclusionMatch `json:"top"`
}

type exclusionPreviewResponse struct {
	Snapshot *serverapi.Snapshot      `json:"snapshot"`
	Results  []exclusionPreviewResult `json:"results"`
	// Partial is set when the walk was stopped by the time limit; the counts are then lower bounds.
	Partial bool `json:"partial"`
}

// handleExclusionsPreview says what patterns would leave out of the newest snapshot of a source.
func handleExclusionsPreview(ctx context.Context, rc requestContext) (any, *apiError) {
	var req exclusionPreviewRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	src := rules.NormalizeSource(req.Source)
	if src == "" || len(req.Patterns) == 0 || len(req.Patterns) > maxExclusionRulesPerRequest {
		return nil, requestError(serverapi.ErrorMalformedRequest, "a source and between 1 and 500 patterns are required")
	}

	opts := rc.rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: src}

	ids, err := snapshot.ListSnapshotManifests(ctx, rc.rep, &si, nil)
	if err != nil {
		return nil, internalServerError(err)
	}

	manifests, err := snapshot.LoadSnapshots(ctx, rc.rep, ids)
	if err != nil {
		return nil, internalServerError(err)
	}

	manifests = snapshot.SortByTime(manifests, true)

	var newest *snapshot.Manifest

	for _, m := range manifests {
		if m.IncompleteReason == "" && m.RootEntry != nil {
			newest = m

			break
		}
	}

	if newest == nil {
		return nil, requestError(serverapi.ErrorNotFound, "this source has no snapshot to look at")
	}

	root, err := snapshotRootDir(rc.rep, newest)
	if err != nil {
		return nil, internalServerError(err)
	}

	results := make([]exclusionPreviewResult, len(req.Patterns))
	matchers := make([]*rules.Matcher, len(req.Patterns))

	for i, p := range req.Patterns {
		results[i] = exclusionPreviewResult{Pattern: p, Top: []exclusionMatch{}}

		m, err := rules.NewMatcher(p)
		if err != nil {
			results[i].Error = err.Error()

			continue
		}

		matchers[i] = m
	}

	walkCtx, cancel := context.WithTimeout(ctx, exclusionPreviewTimeout)
	defer cancel()

	w := &previewWalker{matchers: matchers, results: results}
	walkErr := w.walk(walkCtx, root, "")

	for i := range results {
		sort.SliceStable(results[i].Top, func(a, b int) bool { return results[i].Top[a].Size > results[i].Top[b].Size })

		if len(results[i].Top) > exclusionPreviewTop {
			results[i].Top = results[i].Top[:exclusionPreviewTop]
		}
	}

	partial := false

	if walkErr != nil {
		if !errors.Is(walkErr, context.DeadlineExceeded) {
			return nil, internalServerError(walkErr)
		}

		partial = true
	}

	return &exclusionPreviewResponse{Snapshot: convertSnapshotManifest(newest), Results: results, Partial: partial}, nil
}

type previewWalker struct {
	matchers []*rules.Matcher
	results  []exclusionPreviewResult
}

// walk visits a directory the way a snapshot would: an entry that any pattern leaves out is counted and not
// entered.
func (w *previewWalker) walk(ctx context.Context, dir fs.Directory, rel string) error {
	if err := ctx.Err(); err != nil {
		return errors.Wrap(err, "stopped")
	}

	entries, err := fs.GetAllEntries(ctx, dir)
	if err != nil {
		return errors.Wrapf(err, "unable to read %q", rel)
	}

	for _, e := range entries {
		p := e.Name()
		if rel != "" {
			p = rel + "/" + e.Name()
		}

		matched := false

		for i, m := range w.matchers {
			if m == nil || !m.Match(p, e.IsDir()) {
				continue
			}

			matched = true
			size, files := totals(ctx, e)
			r := &w.results[i]
			r.Matches++
			r.Files += files
			r.Bytes += size
			r.Top = append(r.Top, exclusionMatch{Path: p, IsDir: e.IsDir(), Size: size, Files: dirFiles(e, files)})

			// keep the list short while walking: only the biggest ones are ever shown
			if len(r.Top) > 4*exclusionPreviewTop {
				sort.SliceStable(r.Top, func(a, b int) bool { return r.Top[a].Size > r.Top[b].Size })
				r.Top = r.Top[:exclusionPreviewTop]
			}
		}

		if matched {
			continue
		}

		if d, ok := e.(fs.Directory); ok {
			if err := w.walk(ctx, d, p); err != nil {
				return err
			}
		}
	}

	return nil
}

type exclusionCoveredRequest struct {
	Source string   `json:"source"`
	Paths  []string `json:"paths"`
}

type exclusionCoveredEntry struct {
	Path    string `json:"path"`
	Pattern string `json:"pattern"`
}

type exclusionCoveredResponse struct {
	Covered []exclusionCoveredEntry `json:"covered"`
}

// handleExclusionsCovered says which of the given absolute paths a source's rules already leave out, and
// by which pattern, so a list of failed files can show that nothing is left to do for them.
func handleExclusionsCovered(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionCoveredRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	src := rules.NormalizeSource(req.Source)
	if src == "" || len(req.Paths) > maxExclusionCoveredPaths {
		return nil, requestError(serverapi.ErrorMalformedRequest, "a source and up to 2000 paths are required")
	}

	if err := srv.ensureExclusionsImported(ctx, rc.repoID, rc.rep); err != nil {
		return nil, internalServerError(err)
	}

	out := &exclusionCoveredResponse{Covered: []exclusionCoveredEntry{}}

	for _, path := range req.Paths {
		if pattern, _, _, ok := srv.rules.CoveringEither(src, path); ok {
			out.Covered = append(out.Covered, exclusionCoveredEntry{Path: path, Pattern: pattern})
		}
	}

	return out, nil
}

type exclusionMoveRequest struct {
	Direction string `json:"direction"`
}

// handleExclusionsMove moves a rule up or down within its own bucket (Global/Source/Target) and re-applies
// the sources it affects -- order is load-bearing (see rules.ToKopiaLines), so this can change the written
// policy even though no rule's pattern changed.
func handleExclusionsMove(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionMoveRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	var dir int

	switch req.Direction {
	case "up":
		dir = -1
	case "down":
		dir = 1
	default:
		return nil, requestError(serverapi.ErrorMalformedRequest, "direction must be up or down")
	}

	id := rc.muxVar("id")

	var moved rules.Rule

	for _, r := range srv.rules.Rules() {
		if r.ID == id {
			moved = r
		}
	}

	ok, err := srv.rules.Move(id, dir)
	if err != nil {
		return nil, internalServerError(err)
	}

	if !ok {
		return nil, notFoundError("rule not found, or already at that end of its bucket")
	}

	changes, applyErr := srv.applyTouchedRules(ctx, rc, []rules.Rule{moved})

	out := map[string]any{"changes": changes}
	if applyErr != nil {
		out["applyError"] = applyErr.Error()
	}

	return out, nil
}

// handleExclusionsRestore restores a removed rule via the Server-level restoreRule wrapper (which falls
// back a level when the rule's original scope -- a retired source, or a target whose repo assignment was
// removed -- no longer applies), then re-applies if the restored row affects a policy.
func handleExclusionsRestore(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	rule, ok, err := srv.restoreRule(rc.muxVar("id"))
	if err != nil {
		return nil, internalServerError(err)
	}

	if !ok {
		return nil, notFoundError("removed rule not found")
	}

	changes, applyErr := srv.applyTouchedRules(ctx, rc, []rules.Rule{rule})

	out := map[string]any{"rule": rule, "changes": changes}
	if applyErr != nil {
		out["applyError"] = applyErr.Error()
	}

	return out, nil
}

// handleExclusionsRespectUpstreamGet reports whether a bucket (?source=&repoID=, both optional -- neither
// set means Global, which has no upstream and always reports true) appends its upstream's resolved rows.
func handleExclusionsRespectUpstreamGet(_ context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	src := rules.NormalizeSource(rc.queryParam("source"))

	return map[string]any{"respectsUpstream": srv.rules.RespectsUpstream(src, rc.queryParam("repoId"))}, nil
}

type exclusionRespectUpstreamSetRequest struct {
	Source           string `json:"source"`
	RepoID           string `json:"repoId"`
	RespectsUpstream bool   `json:"respectsUpstream"`
}

// handleExclusionsRespectUpstreamSet changes whether a bucket appends its upstream's resolved rows, then
// re-applies -- this changes the effective list with no Rule of its own changing.
func handleExclusionsRespectUpstreamSet(ctx context.Context, rc requestContext) (any, *apiError) {
	srv, apiErr := exclusionServer(rc)
	if apiErr != nil {
		return nil, apiErr
	}

	var req exclusionRespectUpstreamSetRequest
	if err := json.Unmarshal(rc.body, &req); err != nil {
		return nil, requestError(serverapi.ErrorMalformedRequest, "malformed request body")
	}

	src := rules.NormalizeSource(req.Source)
	if src == "" {
		return nil, requestError(serverapi.ErrorMalformedRequest, "source is required (the global bucket has no upstream to toggle)")
	}

	if err := srv.rules.SetRespectsUpstream(src, req.RepoID, req.RespectsUpstream); err != nil {
		return nil, internalServerError(err)
	}

	var changes []exclusionChange

	var applyErr error

	if req.RepoID != "" {
		changes, applyErr = srv.applyExclusions(ctx, rc.rep, req.RepoID, []snapshot.SourceInfo{{
			Host: rc.rep.ClientOptions().Hostname, UserName: rc.rep.ClientOptions().Username, Path: src,
		}}, false)
	} else if cs, err := srv.pushRulesToAssignedRepos(ctx, snapshot.SourceInfo{
		Host: rc.rep.ClientOptions().Hostname, UserName: rc.rep.ClientOptions().Username, Path: src,
	}); err != nil {
		applyErr = err
	} else {
		changes = cs
	}

	out := map[string]any{"respectsUpstream": req.RespectsUpstream, "changes": changes}
	if applyErr != nil {
		out["applyError"] = applyErr.Error()
	}

	return out, nil
}
