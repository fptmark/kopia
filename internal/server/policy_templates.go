package server

import (
	"encoding/json"
	"reflect"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

var sourceInfoType = reflect.TypeOf(snapshot.SourceInfo{}) //nolint:gochecknoglobals

// policyTemplateMarker is a synthetic, never-persisted snapshot.SourceInfo used only as one input to a
// single policy.MergePolicies call: UserName carries the template level ("global", "source" or "target"),
// Path carries its key (a source path for a Source template, a repo id for a Target template, "" for
// Global) -- so the *policy.Definition that call returns tells us exactly which (level, key) won each
// tracked field, via policyTemplateLevel below.
func policyTemplateMarker(level, key string) snapshot.SourceInfo {
	return snapshot.SourceInfo{UserName: level, Path: key}
}

// loadPolicyTemplate reads one stored template, or a blank *policy.Policy (not an error) if nothing is
// stored there yet -- a template that was never edited contributes nothing, the same as an empty one would.
func loadPolicyTemplate(db *taskstore.Store, level taskstore.PolicyTemplateLevel, key string) (*policy.Policy, error) {
	t, ok, err := db.GetPolicyTemplate(level, key)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read policy template")
	}

	if !ok {
		return &policy.Policy{}, nil
	}

	var pol policy.Policy
	if err := json.Unmarshal(t.PolicyJSON, &pol); err != nil {
		return nil, errors.Wrap(err, "unable to parse policy template")
	}

	return &pol, nil
}

// propagationTargets returns the (source, repoID) assignments that use the (level, key) template: every one
// for Global, one source's for Source, one repo's for Target.
func (s *Server) propagationTargets(level, key string) ([]taskstore.SourceAssignment, error) {
	db := s.options.LocalDB
	if db == nil {
		return nil, nil
	}

	all, err := db.AllAssignments()
	if err != nil {
		return nil, errors.Wrap(err, "unable to read source assignments")
	}

	var out []taskstore.SourceAssignment

	for _, a := range all {
		if level == rules.TemplateSource && a.Source.Path != rules.NormalizeSource(key) {
			continue
		}

		if level == rules.TemplateTarget && a.RepoID != key {
			continue
		}

		// another machine's source in a shared repo can have the same path; templates never apply to it
		if s.isForeignSource(a.Source, a.RepoID) || !s.rules.UsesTemplate(a.Source.Path, a.RepoID, rules.TemplateRef{Level: level, Key: key}) {
			continue
		}

		out = append(out, a)
	}

	return out, nil
}

// isForeignSource reports whether src belongs to another user or host than the connected repo writes as.
// Unknown (not connected) is not foreign.
func (s *Server) isForeignSource(src snapshot.SourceInfo, repoID string) bool {
	s.serverMutex.RLock()
	defer s.serverMutex.RUnlock()

	cr := s.repos[repoID]
	if cr == nil {
		return false
	}

	opts := cr.rep.ClientOptions()

	return src.Host != opts.Hostname || src.UserName != opts.Username
}

// forgetGenerated takes one assignment out of every later propagate.
func (s *Server) forgetGenerated(src snapshot.SourceInfo, repoID string) error {
	if s.rules == nil || src.Path == "" || s.isForeignSource(src, repoID) {
		return nil
	}

	return errors.Wrap(s.rules.ForgetGenerated(src.Path, repoID), "unable to update the backup rules")
}
