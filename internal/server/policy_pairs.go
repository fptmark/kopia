package server

import (
	"context"
	"sort"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
)

// pairSyncResult is what changing a pair's templates did: the rules rewritten and the native policy
// fields set or cleared.
type pairSyncResult struct {
	RuleChanges  []exclusionChange `json:"ruleChanges"`
	PolicyFields []string          `json:"policyFields"`
}

// templateExists reports whether a template has been created: Global always has; a Source or Target
// template has once it is stored, has rules of its own, or a pair uses it.
func (s *Server) templateExists(ref rules.TemplateRef) (bool, error) {
	if ref.Level == rules.TemplateGlobal {
		return true, nil
	}

	if db := s.options.LocalDB; db != nil {
		_, ok, err := db.GetPolicyTemplate(taskstore.PolicyTemplateLevel(ref.Level), ref.Key)
		if err != nil {
			return false, errors.Wrap(err, "unable to read policy template")
		}

		if ok {
			return true, nil
		}
	}

	if s.rules.TemplateHasRules(ref) {
		return true, nil
	}

	for _, p := range s.rules.AppliedPairs() {
		for _, t := range p.Templates {
			if t == ref {
				return true, nil
			}
		}
	}

	return false, nil
}

// pairCandidates are the only templates a pair may use: Global, its source's Source template and its
// target's Target template.
func pairCandidates(source, repoID string) []rules.TemplateRef {
	return []rules.TemplateRef{
		{Level: rules.TemplateGlobal},
		{Level: rules.TemplateSource, Key: source},
		{Level: rules.TemplateTarget, Key: repoID},
	}
}

func containsRef(refs []rules.TemplateRef, ref rules.TemplateRef) bool {
	for _, r := range refs {
		if r == ref {
			return true
		}
	}

	return false
}

// setPairTemplates makes (source, repoID) use exactly want: it adds the templates it did not use, detaches
// the ones it no longer should -- taking back the rules and native fields each had written, leaving
// anything typed by hand -- and pushes the result into the repository's policy.
func (s *Server) setPairTemplates(ctx context.Context, rep repo.Repository, source, repoID string, want []rules.TemplateRef) (*pairSyncResult, error) {
	source = rules.NormalizeSource(source)
	candidates := pairCandidates(source, repoID)

	for _, w := range want {
		if !containsRef(candidates, w) {
			return nil, errors.Errorf("%s/%s is not a template this source on this target can use", w.Level, w.Key)
		}
	}

	have := s.rules.AppliedTemplates(source, repoID)

	var changed [][2]string

	for _, h := range have {
		if !containsRef(want, h) {
			changed = append(changed, [2]string{h.Level, h.Key})
		}
	}

	for _, w := range want {
		if containsRef(have, w) {
			continue
		}

		ok, err := s.templateExists(w)
		if err != nil {
			return nil, err
		}

		if !ok {
			return nil, errors.Errorf("the %s template does not exist", w.Level)
		}

		changed = append(changed, [2]string{w.Level, w.Key})
	}

	for _, h := range have {
		if !containsRef(want, h) {
			if _, err := s.rules.DetachTemplate(h, source, repoID); err != nil {
				return nil, errors.Wrap(err, "unable to detach template")
			}
		}
	}

	for _, w := range want {
		if !containsRef(have, w) {
			if _, err := s.rules.AddTemplate(w, source, repoID); err != nil {
				return nil, errors.Wrap(err, "unable to apply template")
			}
		}
	}

	return s.pushPair(ctx, rep, source, repoID, changed, s.rules.AppliedTemplates(source, repoID))
}

// reapplyPairTemplates writes the current content of the given templates (all it uses when none are
// named) into one pair, and nothing else.
func (s *Server) reapplyPairTemplates(ctx context.Context, rep repo.Repository, source, repoID string, refs []rules.TemplateRef) (*pairSyncResult, error) {
	source = rules.NormalizeSource(source)
	have := s.rules.AppliedTemplates(source, repoID)

	if len(refs) == 0 {
		refs = have
	}

	var changed [][2]string

	for _, r := range refs {
		if !containsRef(have, r) {
			return nil, errors.Errorf("this source on this target does not use the %s template", r.Level)
		}

		if _, err := s.rules.ReapplyTemplate(r, source, repoID); err != nil {
			return nil, errors.Wrap(err, "unable to re-apply template")
		}

		changed = append(changed, [2]string{r.Level, r.Key})
	}

	return s.pushPair(ctx, rep, source, repoID, changed, have)
}

func (s *Server) pushPair(ctx context.Context, rep repo.Repository, source, repoID string, changed [][2]string, applied []rules.TemplateRef) (*pairSyncResult, error) {
	opts := rep.ClientOptions()
	si := snapshot.SourceInfo{Host: opts.Hostname, UserName: opts.Username, Path: source}

	changes, err := s.applyExclusions(ctx, rep, repoID, []snapshot.SourceInfo{si}, false)
	if err != nil {
		return nil, err
	}

	fields, err := s.syncSTPolicyFields(ctx, rep, source, repoID, changed, applied)
	if err != nil {
		return nil, err
	}

	if fields == nil {
		fields = []string{}
	}

	return &pairSyncResult{RuleChanges: changes, PolicyFields: fields}, nil
}

// removeTemplate deletes a Source or Target template: every pair using it stops, taking back what it wrote,
// then the template's own rules and settings go. Global cannot be removed. Refuses, changing nothing, if a
// pair that uses it sits on a target that is not connected.
func (s *Server) removeTemplate(ctx context.Context, ref rules.TemplateRef) (int, error) {
	if ref.Level == rules.TemplateGlobal {
		return 0, errors.New("the Global template cannot be removed")
	}

	pairs, err := s.propagationTargets(ref.Level, ref.Key)
	if err != nil {
		return 0, err
	}

	for _, p := range pairs {
		s.serverMutex.RLock()
		cr := s.repos[p.RepoID]
		s.serverMutex.RUnlock()

		if cr == nil {
			return 0, errors.Errorf("%s on %s is not connected, so it cannot be taken off the template", p.Source.Path, p.RepoID)
		}
	}

	for _, p := range pairs {
		s.serverMutex.RLock()
		cr := s.repos[p.RepoID]
		s.serverMutex.RUnlock()

		var want []rules.TemplateRef

		for _, t := range s.rules.AppliedTemplates(p.Source.Path, p.RepoID) {
			if t != ref {
				want = append(want, t)
			}
		}

		if _, err := s.setPairTemplates(ctx, cr.rep, p.Source.Path, p.RepoID, want); err != nil {
			return 0, errors.Wrapf(err, "unable to take %s on %s off the template", p.Source.Path, p.RepoID)
		}
	}

	// a pair recorded as using it that is no longer assigned anywhere: just forget the link
	for _, p := range s.rules.AppliedPairs() {
		if containsRef(p.Templates, ref) {
			if _, err := s.rules.DetachTemplate(ref, p.Source, p.RepoID); err != nil {
				return 0, err
			}
		}
	}

	if err := s.rules.RemoveTemplateRules(ref); err != nil {
		return 0, errors.Wrap(err, "unable to remove the template's rules")
	}

	if db := s.options.LocalDB; db != nil {
		if err := db.RemovePolicyTemplate(taskstore.PolicyTemplateLevel(ref.Level), ref.Key); err != nil {
			return 0, errors.Wrap(err, "unable to remove the template")
		}
	}

	return len(pairs), nil
}

type templateSummary struct {
	Level string           `json:"level"`
	Key   string           `json:"key"`
	Pairs []templatePairID `json:"pairs"`
}

// listTemplates returns every template that exists: Global, and each Source and Target template that has
// been created, has rules, or is used by a pair.
func (s *Server) listTemplates() ([]templateSummary, error) {
	seen := map[rules.TemplateRef]bool{{Level: rules.TemplateGlobal}: true}

	if db := s.options.LocalDB; db != nil {
		stored, err := db.PolicyTemplates()
		if err != nil {
			return nil, errors.Wrap(err, "unable to read policy templates")
		}

		for _, t := range stored {
			seen[rules.TemplateRef{Level: string(t.Level), Key: t.Key}] = true
		}
	}

	for _, r := range s.rules.Rules() {
		switch {
		case r.Source != "" && r.RepoID == "":
			seen[rules.TemplateRef{Level: rules.TemplateSource, Key: r.Source}] = true
		case r.Source == "" && r.RepoID != "":
			seen[rules.TemplateRef{Level: rules.TemplateTarget, Key: r.RepoID}] = true
		}
	}

	users := map[rules.TemplateRef][]templatePairID{}

	for _, p := range s.rules.AppliedPairs() {
		for _, t := range p.Templates {
			seen[t] = true
			users[t] = append(users[t], templatePairID{Source: p.Source, RepoID: p.RepoID})
		}
	}

	out := make([]templateSummary, 0, len(seen))

	for ref := range seen {
		pairs := users[ref]
		if pairs == nil {
			pairs = []templatePairID{}
		}

		out = append(out, templateSummary{Level: ref.Level, Key: ref.Key, Pairs: pairs})
	}

	sort.Slice(out, func(i, j int) bool {
		if a, b := templateRank(out[i].Level), templateRank(out[j].Level); a != b {
			return a < b
		}

		return out[i].Key < out[j].Key
	})

	return out, nil
}

func templateRank(level string) int {
	switch level {
	case rules.TemplateGlobal:
		return 0
	case rules.TemplateSource:
		return 1
	default:
		return 2
	}
}
