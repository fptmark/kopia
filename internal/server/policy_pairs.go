package server

import (
	"sort"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
)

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

// setPairTemplates makes (source, repoID) use exactly want. Nothing is copied: the merge reads each template
// when it is needed, so a template edited later reaches the pair right away. Global always applies, whether
// or not want names it.
func (s *Server) setPairTemplates(source, repoID string, want []rules.TemplateRef) error {
	source = rules.NormalizeSource(source)
	candidates := pairCandidates(source, repoID)

	for _, w := range want {
		if !containsRef(candidates, w) {
			return errors.Errorf("%s/%s is not a template this source on this target can use", w.Level, w.Key)
		}
	}

	if !containsRef(want, rules.TemplateRef{Level: rules.TemplateGlobal}) {
		want = append([]rules.TemplateRef{{Level: rules.TemplateGlobal}}, want...)
	}

	have := s.rules.AppliedTemplates(source, repoID)

	for _, w := range want {
		if containsRef(have, w) {
			continue
		}

		ok, err := s.templateExists(w)
		if err != nil {
			return err
		}

		if !ok {
			return errors.Errorf("the %s template does not exist", w.Level)
		}
	}

	return errors.Wrap(s.rules.SetApplied(source, repoID, want), "unable to record the templates")
}

// removeTemplate deletes a Source or Target template: every pair using it stops using it, then the
// template's own rules and settings go. Global cannot be removed.
func (s *Server) removeTemplate(ref rules.TemplateRef) (int, error) {
	if ref.Level == rules.TemplateGlobal {
		return 0, errors.New("the Global template cannot be removed")
	}

	n := 0

	for _, p := range s.rules.AppliedPairs() {
		if containsRef(p.Templates, ref) {
			if err := s.rules.DetachTemplate(ref, p.Source, p.RepoID); err != nil {
				return 0, errors.Wrap(err, "unable to take a pair off the template")
			}

			n++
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

	return n, nil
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
