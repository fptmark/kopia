package taskstore

import (
	"database/sql"
	"time"

	"github.com/pkg/errors"
)

// PolicyTemplateLevel names which of the three template levels a PolicyTemplate belongs to. These mirror
// the Global/Source/Target buckets internal/rules already keeps for Backup Rules -- see schemaV18's doc
// comment in taskstore.go.
type PolicyTemplateLevel string

const (
	PolicyTemplateGlobal PolicyTemplateLevel = "global"
	PolicyTemplateSource PolicyTemplateLevel = "source"
	PolicyTemplateTarget PolicyTemplateLevel = "target"
)

// PolicyTemplate is one standalone policy template: the native Kopia policy fields this app templates
// independent of any one concrete source/target. Key is "" for Global, a source path for Source, or a
// repo id for Target. PolicyJSON mirrors the shape a concrete source/target's own native policy is
// already stored in (see snapshot/policy.Policy) -- a later generate/propagate step reads it directly,
// with no translation.
type PolicyTemplate struct {
	Level      PolicyTemplateLevel
	Key        string
	PolicyJSON []byte
	UpdatedAt  time.Time
}

func scanPolicyTemplate(row interface{ Scan(...any) error }) (PolicyTemplate, error) {
	var (
		t         PolicyTemplate
		updatedAt int64
	)

	if err := row.Scan(&t.Level, &t.Key, &t.PolicyJSON, &updatedAt); err != nil {
		return PolicyTemplate{}, errors.Wrap(err, "unable to read policy template")
	}

	t.UpdatedAt = time.Unix(0, updatedAt).UTC()

	return t, nil
}

// PolicyTemplates returns every stored template, ordered by level then key.
func (s *Store) PolicyTemplates() ([]PolicyTemplate, error) {
	rows, err := s.configDB.Query(`SELECT level, key, policy_json, updated_at FROM policy_templates ORDER BY level, key`)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read policy templates")
	}
	defer rows.Close() //nolint:errcheck

	out := []PolicyTemplate{}

	for rows.Next() {
		t, err := scanPolicyTemplate(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, t)
	}

	return out, errors.Wrap(rows.Err(), "unable to read policy templates")
}

// GetPolicyTemplate returns one template by (level, key), or ok=false if nothing is stored there yet.
func (s *Store) GetPolicyTemplate(level PolicyTemplateLevel, key string) (t PolicyTemplate, ok bool, err error) {
	row := s.configDB.QueryRow(`SELECT level, key, policy_json, updated_at FROM policy_templates WHERE level = ? AND key = ?`, level, key)

	t, err = scanPolicyTemplate(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PolicyTemplate{}, false, nil
	}

	if err != nil {
		return PolicyTemplate{}, false, err
	}

	return t, true, nil
}

// SetPolicyTemplate stores policyJSON under (level, key), replacing whatever was there before.
func (s *Store) SetPolicyTemplate(level PolicyTemplateLevel, key string, policyJSON []byte, at time.Time) error {
	_, err := s.configDB.Exec(
		`INSERT INTO policy_templates (level, key, policy_json, updated_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (level, key) DO UPDATE SET policy_json = excluded.policy_json, updated_at = excluded.updated_at`,
		level, key, policyJSON, at.UnixNano())

	return errors.Wrap(err, "unable to write policy template")
}

// RemovePolicyTemplate deletes one template by (level, key). A no-op (not an error) if nothing is stored
// there.
func (s *Store) RemovePolicyTemplate(level PolicyTemplateLevel, key string) error {
	_, err := s.configDB.Exec(`DELETE FROM policy_templates WHERE level = ? AND key = ?`, level, key)

	return errors.Wrap(err, "unable to remove policy template")
}

// PolicyFieldSource is one concrete (repo, source) policy field's provenance: which template last wrote
// it, if any. A field with no row here was never written by a template (manual, or never set).
type PolicyFieldSource struct {
	Field         string
	TemplateLevel PolicyTemplateLevel
	TemplateKey   string
	AppliedAt     time.Time
}

// PolicyFieldSources returns every field's provenance for one concrete (repo, source) policy.
func (s *Store) PolicyFieldSources(repoID, source string) ([]PolicyFieldSource, error) {
	rows, err := s.configDB.Query(
		`SELECT field, template_level, template_key, applied_at FROM st_policy_field_source WHERE repo_id = ? AND source = ? ORDER BY field`,
		repoID, source)
	if err != nil {
		return nil, errors.Wrap(err, "unable to read policy field provenance")
	}
	defer rows.Close() //nolint:errcheck

	out := []PolicyFieldSource{}

	for rows.Next() {
		var (
			f         PolicyFieldSource
			appliedAt int64
		)

		if err := rows.Scan(&f.Field, &f.TemplateLevel, &f.TemplateKey, &appliedAt); err != nil {
			return nil, errors.Wrap(err, "unable to read policy field provenance")
		}

		f.AppliedAt = time.Unix(0, appliedAt).UTC()

		out = append(out, f)
	}

	return out, errors.Wrap(rows.Err(), "unable to read policy field provenance")
}

// SetPolicyFieldSource records that field, on repoID+source's concrete policy, was last written by
// (templateLevel, templateKey) -- replacing whatever provenance was recorded for that field before.
func (s *Store) SetPolicyFieldSource(repoID, source, field string, templateLevel PolicyTemplateLevel, templateKey string, at time.Time) error {
	_, err := s.configDB.Exec(
		`INSERT INTO st_policy_field_source (repo_id, source, field, template_level, template_key, applied_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (repo_id, source, field) DO UPDATE SET template_level = excluded.template_level, template_key = excluded.template_key, applied_at = excluded.applied_at`,
		repoID, source, field, templateLevel, templateKey, at.UnixNano())

	return errors.Wrap(err, "unable to write policy field provenance")
}

// ClearPolicyFieldSource removes field's provenance on repoID+source -- e.g. once a propagate's reapply
// finishes, or the field is edited by hand and should no longer be treated as template-owned.
func (s *Store) ClearPolicyFieldSource(repoID, source, field string) error {
	_, err := s.configDB.Exec(`DELETE FROM st_policy_field_source WHERE repo_id = ? AND source = ? AND field = ?`, repoID, source, field)

	return errors.Wrap(err, "unable to remove policy field provenance")
}
