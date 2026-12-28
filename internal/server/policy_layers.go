package server

import (
	"context"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

// rulesLayerMarker labels the layer that carries a source's resolved Backup Rules in a merged policy.
const rulesLayerMarker = "rules"

// templateProvider reads the Global, Source and Target templates the merge layers are built from. It is the
// one place that knows where templates live (this machine's local database today), so the merge itself
// never changes if they move.
type templateProvider interface {
	// Template returns the stored settings of one template, or a blank policy if it was never edited.
	Template(ref rules.TemplateRef) (*policy.Policy, error)
	// Uses lists the Source and Target templates the pair named by source and repoID uses.
	Uses(source, repoID string) []rules.TemplateRef
	// RuleLines returns the Kopia ignore lines for the pair, or for Global when source is empty.
	RuleLines(si snapshot.SourceInfo, repoID string) []string
}

// localTemplates is the templateProvider backed by the local database and the rules store.
type localTemplates struct {
	s *Server
}

func (l localTemplates) Template(ref rules.TemplateRef) (*policy.Policy, error) {
	if l.s.options.LocalDB == nil {
		return &policy.Policy{}, nil
	}

	pol, err := loadPolicyTemplate(l.s.options.LocalDB, taskstore.PolicyTemplateLevel(ref.Level), ref.Key)
	if err != nil {
		return nil, err
	}

	// ignore rules are Backup Rules, and reach the merge through the rules layer
	pol.FilesPolicy.IgnoreRules = nil

	return pol, nil
}

func (l localTemplates) Uses(source, repoID string) []rules.TemplateRef {
	if l.s.rules == nil {
		return nil
	}

	var out []rules.TemplateRef

	for _, ref := range l.s.rules.AppliedTemplates(source, repoID) {
		if ref.Level != rules.TemplateGlobal {
			out = append(out, ref)
		}
	}

	return out
}

func (l localTemplates) RuleLines(si snapshot.SourceInfo, repoID string) []string {
	if l.s.rules == nil {
		return nil
	}

	if si.Path == "" {
		return rules.ToKopiaLines(l.s.rules.BucketRules("", "", rules.RuleExclude, rules.RuleInclude))
	}

	return rules.ToKopiaLines(l.s.resolveEffectiveRules(si, repoID))
}

// templateLayers builds the policy layers that take the place of a repository's own user@host, host and global
// policies: the source's Backup Rules, then its Target and Source templates, then the Global template. Global
// always applies; the others only when the pair uses them. A source that belongs to another user or host keeps
// the repository's policies, since the templates are about this machine's own sources.
func templateLayers(p templateProvider, repoID, host, user string) policy.HierarchyExtender {
	return func(_ context.Context, si snapshot.SourceInfo) ([]*policy.Policy, bool, error) {
		if (si.Host != "" && si.Host != host) || (si.UserName != "" && si.UserName != user) {
			return nil, false, nil
		}

		var layers []*policy.Policy

		if lines := p.RuleLines(si, repoID); len(lines) > 0 {
			rl := &policy.Policy{Labels: policy.LabelsForSource(policyTemplateMarker(rulesLayerMarker, ""))}
			rl.FilesPolicy.IgnoreRules = lines
			layers = append(layers, rl)
		}

		// most specific first: Target, then Source, then Global
		var refs []rules.TemplateRef

		if si.Path != "" {
			uses := p.Uses(rules.NormalizeSource(si.Path), repoID)

			for _, level := range []string{rules.TemplateTarget, rules.TemplateSource} {
				for _, u := range uses {
					if u.Level == level {
						refs = append(refs, u)
					}
				}
			}
		}

		refs = append(refs, rules.TemplateRef{Level: rules.TemplateGlobal})

		for _, ref := range refs {
			pol, err := p.Template(ref)
			if err != nil {
				return nil, false, errors.Wrapf(err, "unable to read the %s template", ref.Level)
			}

			pol.Labels = policy.LabelsForSource(policyTemplateMarker(ref.Level, ref.Key))
			layers = append(layers, pol)
		}

		return layers, true, nil
	}
}

// registerTemplateLayers makes every policy read on rep merge the templates and rules in. It does nothing without
// a rules store, or for a repository that has no unique id (one reached through another server).
func (s *Server) registerTemplateLayers(id string, rep repo.Repository) {
	direct, ok := rep.(repo.DirectRepository)
	if !ok || s.rules == nil {
		return
	}

	opts := rep.ClientOptions()
	policy.SetHierarchyExtender(direct.UniqueID(), templateLayers(localTemplates{s}, id, opts.Hostname, opts.Username))
}

func unregisterTemplateLayers(rep repo.Repository) {
	if direct, ok := rep.(repo.DirectRepository); ok {
		policy.SetHierarchyExtender(direct.UniqueID(), nil)
	}
}
