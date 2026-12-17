package server

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/rules"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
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

// noPathLevelFields names the Policy fields Kopia itself refuses to validate on a path-level policy (see
// e.g. ValidateUploadPolicy) -- every concrete source/target policy this engine writes is path-level by
// definition, so a template that sets one of these is never synced there; it stays expressible only at
// Global (which MergePolicies still lets it win), simply with nowhere further to flow down to.
var noPathLevelFields = map[string]bool{ //nolint:gochecknoglobals
	"upload.maxParallelSnapshots": true,
}

// policyTemplateLevel reads one tracked field's winner back out of a policyTemplateMarker. ok is false
// for a field none of our three templates set -- policy.MergePolicies' own final round quietly fills
// every still-unset field from Kopia's hardcoded defaults, attributed to the all-zero
// policy.GlobalPolicySourceInfo marker, which is why this checks UserName rather than treating "zero
// value" itself as "unset" -- and for a field noPathLevelFields excludes.
func policyTemplateLevel(path string, defined snapshot.SourceInfo) (level, key string, ok bool) {
	if noPathLevelFields[path] {
		return "", "", false
	}

	return policyTemplateLevelUnchecked(defined)
}

func policyTemplateLevelUnchecked(defined snapshot.SourceInfo) (level, key string, ok bool) {
	switch defined.UserName {
	case rules.TemplateGlobal, rules.TemplateSource, rules.TemplateTarget:
		return defined.UserName, defined.Path, true
	default:
		return "", "", false
	}
}

// policyTemplateField is one leaf field policy.Definition tracks: its dotted JSON path (matching the
// wire format Policy's own JSON already uses, e.g. "retention.keepDaily",
// "logging.directories.snapshotted") and which marker won it.
type policyTemplateField struct {
	path    string
	defined snapshot.SourceInfo
}

// walkPolicyDefinition walks def's struct tree and returns every field it tracks. def and policy.Policy
// are parallel struct trees (same nesting, same Go field names -- Definition's own doc comment says so),
// so a path built here from Definition's json tags names the exact same field on any *policy.Policy, via
// policyFieldByPath.
func walkPolicyDefinition(def *policy.Definition) []policyTemplateField {
	return walkPolicyDefinitionValue("", reflect.ValueOf(def).Elem())
}

func walkPolicyDefinitionValue(prefix string, v reflect.Value) []policyTemplateField {
	var out []policyTemplateField

	t := v.Type()

	for i := range t.NumField() {
		sf := t.Field(i)
		if sf.PkgPath != "" { // unexported
			continue
		}

		name, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}

		path := name
		if prefix != "" {
			path = prefix + "." + name
		}

		fv := v.Field(i)

		if fv.Type() == sourceInfoType {
			out = append(out, policyTemplateField{path: path, defined: fv.Interface().(snapshot.SourceInfo)}) //nolint:forcetypeassert

			continue
		}

		if fv.Kind() == reflect.Struct {
			out = append(out, walkPolicyDefinitionValue(path, fv)...)
		}
	}

	return out
}

// policyFieldByPath returns the addressable field path names on pol (see walkPolicyDefinition), for
// reading or overwriting in place. Returns the zero Value if path doesn't match pol's shape, which should
// never happen since every path comes from walking policy.Definition itself.
func policyFieldByPath(pol *policy.Policy, path string) reflect.Value {
	v := reflect.ValueOf(pol).Elem()

	for _, seg := range strings.Split(path, ".") {
		v = fieldByJSONName(v, seg)
		if !v.IsValid() {
			return reflect.Value{}
		}
	}

	return v
}

func fieldByJSONName(v reflect.Value, name string) reflect.Value {
	t := v.Type()

	for i := range t.NumField() {
		sf := t.Field(i)
		if jsonName, _, _ := strings.Cut(sf.Tag.Get("json"), ","); jsonName == name {
			return v.Field(i)
		}
	}

	return reflect.Value{}
}

// mergeSTPolicyTemplates merges Global, source's own Source template, and repoID's own Target template --
// most specific first, matching policy.MergePolicies' own doc comment -- marking each with
// policyTemplateMarker so the returned *policy.Definition says which one won each tracked field.
func mergeSTPolicyTemplates(global, source, target *policy.Policy, sourcePath, repoID string) (*policy.Policy, *policy.Definition) {
	target.Labels = policy.LabelsForSource(policyTemplateMarker(rules.TemplateTarget, repoID))
	source.Labels = policy.LabelsForSource(policyTemplateMarker(rules.TemplateSource, sourcePath))
	global.Labels = policy.LabelsForSource(policyTemplateMarker(rules.TemplateGlobal, ""))

	return policy.MergePolicies([]*policy.Policy{target, source, global}, snapshot.SourceInfo{Path: sourcePath})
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

// syncSTPolicyFields applies exactly the templates named in levels onto source/repoID's concrete native
// policy: for each (level, key) given, it collects every field already tagged with it in
// st_policy_field_source, computes a fresh 3-way merge of the current Global/Source/Target templates, and
// syncs the union of those old fields and whatever the fresh merge newly attributes to one of the given
// levels -- written from the merge's resolved value and retagged, or, if no template claims a field
// anymore, reverted to its zero value and untagged. Every other field -- including every manual one, and
// every field owned by a level not in levels -- is left completely alone.
//
// GenerateSTPolicy passes all three levels at once (seeding a brand-new assignment, or fully regenerating
// one); a single-level propagate passes just the one that changed.
func (s *Server) syncSTPolicyFields(ctx context.Context, rep repo.Repository, source, repoID string, levels [][2]string) ([]string, error) {
	db := s.options.LocalDB
	if db == nil {
		return nil, nil
	}

	global, err := loadPolicyTemplate(db, taskstore.PolicyTemplateGlobal, "")
	if err != nil {
		return nil, err
	}

	sourceTpl, err := loadPolicyTemplate(db, taskstore.PolicyTemplateSource, source)
	if err != nil {
		return nil, err
	}

	targetTpl, err := loadPolicyTemplate(db, taskstore.PolicyTemplateTarget, repoID)
	if err != nil {
		return nil, err
	}

	merged, def := mergeSTPolicyTemplates(global, sourceTpl, targetTpl, source, repoID)
	fields := walkPolicyDefinition(def)

	si := snapshot.SourceInfo{Host: rep.ClientOptions().Hostname, UserName: rep.ClientOptions().Username, Path: source}

	pol, err := policy.GetDefinedPolicy(ctx, rep, si)
	if errors.Is(err, policy.ErrPolicyNotFound) {
		pol = &policy.Policy{}
	} else if err != nil {
		return nil, errors.Wrap(err, "unable to read policy")
	}

	oldSources, err := db.PolicyFieldSources(repoID, source)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read policy field provenance")
	}

	affects := func(level, key string) bool {
		for _, l := range levels {
			if l[0] == level && l[1] == key {
				return true
			}
		}

		return false
	}

	affected := map[string]bool{}

	for _, os := range oldSources {
		if affects(string(os.TemplateLevel), os.TemplateKey) {
			affected[os.Field] = true
		}
	}

	byPath := map[string]policyTemplateField{}
	for _, f := range fields {
		byPath[f.path] = f

		if level, key, ok := policyTemplateLevel(f.path, f.defined); ok && affects(level, key) {
			affected[f.path] = true
		}
	}

	now := time.Now()

	var touched []string

	for path := range affected {
		concrete := policyFieldByPath(pol, path)
		if !concrete.IsValid() {
			continue
		}

		f := byPath[path]

		if level, key, ok := policyTemplateLevel(path, f.defined); ok {
			concrete.Set(policyFieldByPath(merged, path))

			if err := db.SetPolicyFieldSource(repoID, source, path, taskstore.PolicyTemplateLevel(level), key, now); err != nil {
				return nil, errors.Wrap(err, "unable to write policy field provenance")
			}
		} else {
			concrete.Set(reflect.Zero(concrete.Type()))

			if err := db.ClearPolicyFieldSource(repoID, source, path); err != nil {
				return nil, errors.Wrap(err, "unable to clear policy field provenance")
			}
		}

		touched = append(touched, path)
	}

	if len(touched) == 0 {
		return nil, nil
	}

	err = repo.WriteSession(ctx, rep, repo.WriteSessionOptions{Purpose: "PolicyTemplateSync"}, func(ctx context.Context, w repo.RepositoryWriter) error {
		return policy.SetPolicy(ctx, w, si, pol)
	})

	return touched, errors.Wrap(err, "unable to save policy")
}

// GenerateSTPolicy seeds (or fully regenerates) source/repoID's native policy from every applicable
// template -- Global, source's own Source template, and repoID's own Target template.
func (s *Server) GenerateSTPolicy(ctx context.Context, rep repo.Repository, source, repoID string) ([]string, error) {
	return s.syncSTPolicyFields(ctx, rep, source, repoID, [][2]string{
		{rules.TemplateGlobal, ""},
		{rules.TemplateSource, source},
		{rules.TemplateTarget, repoID},
	})
}

// PropagateSTPolicy re-applies one changed template onto a concrete (source, repoID) assignment's native
// policy. Only meaningful for an assignment GenerateSTPolicy already seeded at least once -- a field this
// level never touched, on an assignment that was never generated, is simply left alone (there is nothing
// to clear or retag).
func (s *Server) PropagateSTPolicy(ctx context.Context, rep repo.Repository, level, key, source, repoID string) ([]string, error) {
	return s.syncSTPolicyFields(ctx, rep, source, repoID, [][2]string{{level, key}})
}
