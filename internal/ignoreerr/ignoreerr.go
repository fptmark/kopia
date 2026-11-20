// Package ignoreerr keeps the rules for errors that are not worth reporting: a file that can never be read
// is not a failed backup. A rule hides an error from failure counts and notifications only; the error stays
// in the snapshot record, and nothing about what gets backed up changes. Rules use the same gitignore-style
// pattern syntax as internal/exclusion -- see Rule.Pattern -- so the two mechanisms read and write the same
// kind of text, with a matching error Kind as the one addition Exclude has no equivalent for.
package ignoreerr

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/atomicfile"
	"github.com/kopia/kopia/internal/exclusion"
)

// Kinds of error, so that a rule can cover one cause only.
const (
	KindPermission = "permission" // operation not permitted, permission denied
	KindMissing    = "missing"    // the file went away while it was being read
	KindBusy       = "busy"       // resource busy, locked
	KindOther      = "other"
)

// Kinds lists the kinds a rule may name.
var Kinds = []string{KindPermission, KindMissing, KindBusy, KindOther} //nolint:gochecknoglobals

// KindOf classifies an error message.
func KindOf(msg string) string {
	m := strings.ToLower(msg)

	switch {
	case strings.Contains(m, "operation not permitted"), strings.Contains(m, "permission denied"):
		return KindPermission
	case strings.Contains(m, "no such file"), strings.Contains(m, "not found"):
		return KindMissing
	case strings.Contains(m, "resource busy"), strings.Contains(m, "text file busy"), strings.Contains(m, "locked"):
		return KindBusy
	default:
		return KindOther
	}
}

// Rule hides matching errors. Source is the folder of the snapshot source (empty matches any source) and
// Pattern is a gitignore-style pattern relative to it, in the same house syntax internal/exclusion uses
// (exclusion.ToKopiaSyntax, exclusion.ValidatePattern). An empty Kind matches every kind of error.
type Rule struct {
	ID      string     `json:"id"`
	Source  string     `json:"source"`
	Pattern string     `json:"pattern"`
	Kind    string     `json:"kind,omitempty"`
	Created time.Time  `json:"created"`
	Expires *time.Time `json:"expires,omitempty"`
}

// Expired reports whether the rule has stopped applying.
func (r Rule) Expired(now time.Time) bool {
	return r.Expires != nil && !now.Before(*r.Expires)
}

// Validate checks the rule and fills in its normal form.
func (r *Rule) Validate() error {
	p, err := exclusion.ValidatePattern(r.Pattern)
	if err != nil {
		return err
	}

	r.Pattern = p
	r.Source = strings.TrimRight(strings.TrimSpace(r.Source), "/")

	if r.Kind != "" {
		ok := false

		for _, k := range Kinds {
			ok = ok || k == r.Kind
		}

		if !ok {
			return errors.Errorf("unknown error kind %q", r.Kind)
		}
	}

	return nil
}

// Matches reports whether the rule hides an error of the given source folder, path and message. Kind still
// gates this one, since it only means anything once a real error with that kind has happened; a failure
// carries no directory flag, so both are tried at the path's own last segment.
func (r Rule) Matches(source, p, msg string, now time.Time) bool {
	if r.Expired(now) {
		return false
	}

	if r.Source != "" && strings.TrimRight(source, "/") != r.Source {
		return false
	}

	if r.Kind != "" && KindOf(msg) != r.Kind {
		return false
	}

	m, err := exclusion.NewMatcher(r.Pattern)
	if err != nil {
		return false
	}

	rel := strings.Trim(p, "/")

	return m.Reaches(rel, false) || m.Reaches(rel, true)
}

// Covers reports whether the rule's pattern reaches path at all, regardless of Kind, for a status lookup
// that has no observed error to test Kind against (a rule that only ever hides one Kind of error still
// "covers" the object it names -- it just won't hide anything until that kind of error actually happens).
// exact is true when the pattern is an anchored literal equal to path itself, false when it's a broader
// pattern that also covers other objects.
func (r Rule) Covers(source, path string, now time.Time, isDir bool) (exact, ok bool) {
	if r.Expired(now) {
		return false, false
	}

	if r.Source != "" && strings.TrimRight(source, "/") != r.Source {
		return false, false
	}

	m, err := exclusion.NewMatcher(r.Pattern)
	if err != nil {
		return false, false
	}

	rel := strings.Trim(path, "/")
	if !m.Reaches(rel, isDir) {
		return false, false
	}

	literal := "/" + exclusion.EscapeLiteral(rel)
	if isDir {
		literal += "/"
	}

	exact = !exclusion.HasWildcard(r.Pattern) && r.Pattern == literal

	return exact, true
}

// Failure is one error of a snapshot.
type Failure struct {
	Path  string
	Error string
}

// Store keeps the rules in a file. A nil store has no rules.
type Store struct {
	file string
	now  func() time.Time

	mu    sync.RWMutex
	rules []Rule
}

type fileContent struct {
	Rules []Rule `json:"rules"`
}

// legacyRule reads a rule in its pre-Pattern shape (file/folder Scope and a relative Path), so Open can
// convert it once. A rule saved under the current shape always has a non-empty Pattern; one that doesn't is
// from before this change.
type legacyRule struct {
	Rule

	Path  string `json:"path"`
	Scope string `json:"scope"`
}

// Open reads the rules in the file; a missing file means no rules.
func Open(file string, now func() time.Time) (*Store, error) {
	s := &Store{file: file, now: now}

	b, err := os.ReadFile(file) //nolint:gosec
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}

	if err != nil {
		return nil, errors.Wrap(err, "unable to read ignored errors")
	}

	var c struct {
		Rules []legacyRule `json:"rules"`
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, errors.Wrap(err, "unable to parse ignored errors")
	}

	migrated := false
	s.rules = make([]Rule, len(c.Rules))

	for i, lr := range c.Rules {
		r := lr.Rule

		if r.Pattern == "" {
			switch lr.Scope {
			case "folder":
				if lr.Path == "" {
					r.Pattern = "*" // the whole source, by kind -- matches everything, every depth
				} else {
					r.Pattern = "/" + lr.Path + "/"
				}
			default: // "file", or an unrecognized scope: treat as a single file, the safe default
				r.Pattern = "/" + lr.Path
			}

			migrated = true
		}

		s.rules[i] = r
	}

	if migrated {
		if err := s.save(); err != nil {
			return nil, errors.Wrap(err, "unable to save the migrated ignored errors")
		}
	}

	return s, nil
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(fileContent{Rules: s.rules}, "", "  ")
	if err != nil {
		return errors.Wrap(err, "unable to encode ignored errors")
	}

	return errors.Wrap(atomicfile.Write(s.file, bytes.NewReader(append(b, '\n'))), "unable to write ignored errors")
}

// Rules returns every rule, expired ones included, so they can be shown and removed.
func (s *Store) Rules() []Rule {
	if s == nil {
		return nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return append([]Rule{}, s.rules...)
}

// Add stores a new rule. Adding the same rule twice keeps one.
func (s *Store) Add(r Rule) (Rule, error) {
	if err := r.Validate(); err != nil {
		return Rule{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, o := range s.rules {
		if o.Source == r.Source && o.Pattern == r.Pattern && o.Kind == r.Kind && !o.Expired(s.now()) {
			return o, nil
		}
	}

	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return Rule{}, errors.Wrap(err, "unable to create a rule id")
	}

	r.ID = hex.EncodeToString(id)
	r.Created = s.now()

	s.rules = append(s.rules, r)

	if err := s.save(); err != nil {
		s.rules = s.rules[:len(s.rules)-1]

		return Rule{}, err
	}

	return r, nil
}

// Edit rewrites an existing rule's Pattern, Kind and Expires in place (ID, Source and Created are
// untouched) and returns the updated rule; ok is false when no rule has id. Source is not editable here --
// re-homing a rule is a remove-then-add, not a correction. Edit refuses a pattern+kind that would collide
// with a different rule already at the same (Source, Pattern, Kind), the same dedup Add already enforces.
func (s *Store) Edit(id, pattern, kind string, expiresDays int) (Rule, bool, error) {
	r := Rule{Pattern: pattern, Kind: kind}
	if err := r.Validate(); err != nil {
		return Rule{}, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1

	for i, o := range s.rules {
		if o.ID == id {
			idx = i
		}
	}

	if idx == -1 {
		return Rule{}, false, nil
	}

	source := s.rules[idx].Source
	now := s.now()

	for i, o := range s.rules {
		if i != idx && o.Source == source && o.Pattern == r.Pattern && o.Kind == r.Kind && !o.Expired(now) {
			return Rule{}, false, errors.Errorf("a rule for %q already exists for this source and kind", r.Pattern)
		}
	}

	old := s.rules[idx]
	s.rules[idx].Pattern = r.Pattern
	s.rules[idx].Kind = r.Kind
	s.rules[idx].Expires = nil

	if expiresDays > 0 {
		t := now.Add(time.Duration(expiresDays) * 24 * time.Hour)
		s.rules[idx].Expires = &t
	}

	if err := s.save(); err != nil {
		s.rules[idx] = old

		return Rule{}, false, err
	}

	return s.rules[idx], true, nil
}

// Remove deletes a rule and reports whether there was one.
func (s *Store) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, r := range s.rules {
		if r.ID != id {
			continue
		}

		old := s.rules
		s.rules = append(append([]Rule{}, old[:i]...), old[i+1:]...)

		if err := s.save(); err != nil {
			s.rules = old

			return false, err
		}

		return true, nil
	}

	return false, nil
}

// Ignored reports whether an active rule hides the error.
func (s *Store) Ignored(source, p, msg string) bool {
	if s == nil {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.now()

	for _, r := range s.rules {
		if r.Matches(source, p, msg, now) {
			return true
		}
	}

	return false
}

// Covered says, for each failure, whether a rule hides it, and how many are hidden. It is the one place that
// decides what counts as ignored, for every view and check that reports failed files.
func (s *Store) Covered(source string, fs []Failure) ([]bool, int) {
	out := make([]bool, len(fs))
	n := 0

	for i, f := range fs {
		if s.Ignored(source, f.Path, f.Error) {
			out[i] = true
			n++
		}
	}

	return out, n
}

// CountIgnored says how many of the failures are hidden.
func (s *Store) CountIgnored(source string, fs []Failure) int {
	_, n := s.Covered(source, fs)

	return n
}

// Covering reports every active rule covering path (by Covers), for a status lookup on an object that
// hasn't necessarily failed. exact is true when at least one of them is an exact, anchored match for this
// one object, so a per-object control knows it can cleanly remove that rule rather than only a broader one.
func (s *Store) Covering(source, path string, isDir bool) (ruleIDs []string, exact bool, ok bool) {
	if s == nil {
		return nil, false, false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.now()

	for _, r := range s.rules {
		if ex, ok := r.Covers(source, path, now, isDir); ok {
			ruleIDs = append(ruleIDs, r.ID)
			exact = exact || ex
		}
	}

	return ruleIDs, exact, len(ruleIDs) > 0
}
