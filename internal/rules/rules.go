// Package rules keeps the Backup Rules: what gets left out of a backup (Exclude), what is kept in despite
// a broader Exclude above it (Include), and which read errors are not worth reporting (Ignore errors). The
// first two are written into Kopia's policies (see the server's exclusions code); Ignore errors never
// touches a policy -- it only hides matching errors from failure counts and notifications, the error stays
// in the snapshot record and nothing about what gets backed up changes. All three share one store, one id
// space and one ordering model, because the GUI shows them as one reusable ordered list at every level.
//
// A rule lives in exactly one bucket: Global (Source=="" , RepoID==""), a Source template (Source==path,
// RepoID==""), a Target template (Source=="", RepoID==repo id -- a template shared by every source backed
// up to that repo, independent of which one), or a concrete source/target override (Source==path,
// RepoID==repo id, both set -- what the rest of this codebase still calls "Target" in places, predating
// the Target-template level). Order is scoped to its own bucket -- it is the position the GUI's
// move-up/down acts on, not a file-wide ordering, and Exclude/Include/Ignore rows interleave freely within
// one bucket's list exactly as the GUI shows them. Resolving what actually applies to one (source, repo)
// pair -- the recursive composition of whichever of these buckets apply, each level optionally
// "respecting" (inheriting) the one above -- is the server package's job (exclusions.go:
// resolveEffectiveRules), not this package's: this package only stores rules and says what a pattern
// matches, exactly as it did before Target levels and Ignore errors existed.
package rules

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/atomicfile"
)

// RuleType says what a rule does.
type RuleType string

const (
	RuleExclude RuleType = "exclude" // leaves a file out of the backup
	RuleInclude RuleType = "include" // keeps a file in despite a broader Exclude above it
	RuleIgnore  RuleType = "ignore"  // hides a matching read error from failure counts; never touches policy
)

// ErrorKind classifies which read error an Ignore rule suppresses. Empty matches every kind. Irrelevant
// (always empty) for Exclude/Include rows.
type ErrorKind string

const (
	ErrorPermission ErrorKind = "permission" // operation not permitted, permission denied
	ErrorMissing    ErrorKind = "missing"    // the file went away while it was being read
	ErrorBusy       ErrorKind = "busy"       // resource busy, locked
	ErrorOther      ErrorKind = "other"
)

// Kinds lists the kinds an Ignore rule may name.
var Kinds = []ErrorKind{ErrorPermission, ErrorMissing, ErrorBusy, ErrorOther} //nolint:gochecknoglobals

// KindOf classifies an error message.
func KindOf(msg string) ErrorKind {
	m := strings.ToLower(msg)

	switch {
	case strings.Contains(m, "operation not permitted"), strings.Contains(m, "permission denied"):
		return ErrorPermission
	case strings.Contains(m, "no such file"), strings.Contains(m, "not found"):
		return ErrorMissing
	case strings.Contains(m, "resource busy"), strings.Contains(m, "text file busy"), strings.Contains(m, "locked"):
		return ErrorBusy
	default:
		return ErrorOther
	}
}

func validKind(k ErrorKind) bool {
	if k == "" {
		return true
	}

	for _, v := range Kinds {
		if v == k {
			return true
		}
	}

	return false
}

// Where a rule came from.
const (
	AddedManual   = "manual"   // typed on the Backup Rules page
	AddedCompare  = "compare"  // from the snapshot compare page
	AddedFailed   = "failed"   // from the failed-files dialog
	AddedImport   = "import"   // read from the policies (or the pre-unification files) when first set up
	AddedTemplate = "template" // copied from a policy/rules template by Generate or ApplyTemplate
)

// TemplateLevel names which of the three template levels a propagated Rule came from -- matching
// taskstore.PolicyTemplateLevel's own string values, so Rules and native Policy fields describe
// provenance the same way.
const (
	TemplateGlobal = "global"
	TemplateSource = "source"
	TemplateTarget = "target"
)

// Rule is one entry in the ordered list of one bucket. Source is the folder of the snapshot source it
// belongs to; empty means Global. RepoID is empty for Global and Source rows; set, it names a Target
// override -- a Source-level row restricted to, and overriding for, one repo. Pattern is gitignore-style,
// in the house syntax internal/rules uses (never a literal leading '!': Type says Include, not the text).
type Rule struct {
	ID      string   `json:"id"`
	Source  string   `json:"source"`
	RepoID  string   `json:"repoId,omitempty"`
	Type    RuleType `json:"type"` // zero value reads as RuleExclude -- rows written before this field existed are exclude rules
	Pattern string   `json:"pattern"`

	// Order is this rule's position within its own bucket (Source, RepoID) -- see EffectiveType and the
	// package doc. Add assigns max(Order in bucket)+1; Move swaps Order with the row adjacent in the
	// bucket's Order-sorted sequence. Nothing relies on storage/slice position.
	Order int `json:"order"`

	// Ignore-errors-only; zero value for Exclude/Include.
	Kind    ErrorKind  `json:"kind,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`

	AddedAt *time.Time `json:"addedAt,omitempty"`
	AddedBy string     `json:"addedBy,omitempty"`
	Note    string     `json:"note,omitempty"`

	// TemplateLevel/TemplateKey record which template (Global, a Source, or a Target) a propagate last
	// wrote this row from -- meaningful only on a concrete source/target row (both Source and RepoID set);
	// a template's own rows (Global/Source/Target-template buckets) never set these, since they are the
	// template, not something propagated from one. Empty TemplateLevel means this row is manual: typed
	// directly on this target, or added some other way with no template attribution. A later propagate
	// from the same (TemplateLevel, TemplateKey) removes exactly the rows that carry it and writes fresh
	// ones from the template's current content, leaving every other row -- including a manual edit -- untouched.
	TemplateLevel string `json:"templateLevel,omitempty"`
	TemplateKey   string `json:"templateKey,omitempty"`
}

// EffectiveType returns Type, reading the zero value as RuleExclude.
func (r Rule) EffectiveType() RuleType {
	if r.Type == "" {
		return RuleExclude
	}

	return r.Type
}

// Global reports whether the rule is in the true Global bucket (no Source, no RepoID). A Target-template
// row also has no Source, but has a RepoID -- see TargetTemplate.
func (r Rule) Global() bool { return r.Source == "" && r.RepoID == "" }

// TargetTemplate reports whether the rule is in a Target-template bucket: shared by every source backed
// up to RepoID, not scoped to any one source.
func (r Rule) TargetTemplate() bool { return r.Source == "" && r.RepoID != "" }

// Expired reports whether an Ignore rule has stopped applying. Always false for Exclude/Include, which
// have no Expires.
func (r Rule) Expired(now time.Time) bool {
	return r.Expires != nil && !now.Before(*r.Expires)
}

// Matches reports whether an Ignore rule hides an error of the given source folder, relative path and
// message. Kind still gates this, since it only means anything once a real error with that kind has
// happened.
func (r Rule) Matches(source, relPath, msg string, now time.Time) bool {
	if r.EffectiveType() != RuleIgnore || r.Expired(now) {
		return false
	}

	if r.Source != "" && strings.TrimRight(source, "/") != r.Source {
		return false
	}

	if r.Kind != "" && KindOf(msg) != r.Kind {
		return false
	}

	m, err := NewMatcher(r.Pattern)
	if err != nil {
		return false
	}

	return m.Reaches(strings.Trim(relPath, "/"), false) || m.Reaches(strings.Trim(relPath, "/"), true)
}

// RemovedRule is a rule that was taken away, kept so that the history can be seen and it can be restored.
type RemovedRule struct {
	Rule

	RemovedAt time.Time `json:"removedAt"`
}

type fileContent struct {
	Version    int        `json:"version"`
	ImportedAt *time.Time `json:"importedAt,omitempty"`
	// ReconciledAt is when the rules were last written into the policies. Until then the policies are
	// expected to differ from the rules (nothing has been applied), which is not a problem to alert about.
	ReconciledAt *time.Time    `json:"reconciledAt,omitempty"`
	Rules        []Rule        `json:"rules"`
	Removed      []RemovedRule `json:"removed,omitempty"`
	// RespectUpstream holds, per bucket (scopeKey), whether that bucket appends its upstream's resolved
	// rows after its own. Absent means true -- a bucket that never touches this setting behaves exactly as
	// it always did (always inherits).
	RespectUpstream map[string]bool `json:"respectUpstream,omitempty"`

	// STOrderSettled records that every source-on-target bucket was put in priority order once (see Settle).
	STOrderSettled bool `json:"stOrderSettled,omitempty"`
	// Generated marks the concrete (source, target) buckets seeded from the templates -- the only ones a
	// propagate may write to. Explicit, since a bucket whose templates were all empty carries no tagged row.
	Generated map[string]bool `json:"generated,omitempty"`
	// Applied records, per concrete (source, target) pair, which templates it uses. A pair in Generated
	// with no entry here (written before this existed) uses all three.
	Applied map[string]AppliedPair `json:"applied,omitempty"`
}

// TemplateRef names one template: its level and key (see TemplateGlobal and friends; the key is "" for
// Global, a source path for a Source template, a repo id for a Target template).
type TemplateRef struct {
	Level string `json:"level"`
	Key   string `json:"key"`
}

// AppliedPair is one concrete (source, target) pair and the templates it uses.
type AppliedPair struct {
	Source    string        `json:"source"`
	RepoID    string        `json:"repoId"`
	Templates []TemplateRef `json:"templates"`
}

func templateOrder(level string) int {
	switch level {
	case TemplateGlobal:
		return 0
	case TemplateSource:
		return 1
	default:
		return 2
	}
}

// ValidateTemplateRef checks that (level, key) names a template.
func ValidateTemplateRef(ref TemplateRef) error {
	switch ref.Level {
	case TemplateGlobal:
		if ref.Key != "" {
			return errors.New("the Global template has no key")
		}
	case TemplateSource, TemplateTarget:
		if ref.Key == "" {
			return errors.Errorf("a %s template needs a key", ref.Level)
		}
	default:
		return errors.Errorf("unknown template level %q", ref.Level)
	}

	return nil
}

// templateBucket is the (source, repoID) bucket holding a template's own rules.
func templateBucket(ref TemplateRef) (source, repoID string) {
	switch ref.Level {
	case TemplateSource:
		return NormalizeSource(ref.Key), ""
	case TemplateTarget:
		return "", ref.Key
	default:
		return "", ""
	}
}

// Store keeps the rules in a file.
type Store struct {
	file string
	now  func() time.Time

	mu       sync.RWMutex
	content  fileContent
	existing bool
}

const fileVersion = 1

// fileName is the unified rules file, next to the other small per-server JSON files under LocalStateDir.
const fileName = "rules.json"

// Open reads the unified rules file from dir. If it doesn't exist yet but either of the two files this
// package replaces does (exclusion-rules.json, ignored-errors.json), it migrates them into the unified
// file once -- this machine is the only deployment, so this is a direct one-shot rewrite, not an ongoing
// dual-format reader: the old files are deleted once the migration is written.
func Open(dir string, now func() time.Time) (*Store, error) {
	if dir == "" {
		return &Store{now: now, content: fileContent{Version: fileVersion}}, nil
	}

	file := filepath.Join(dir, fileName)
	s := &Store{file: file, now: now, content: fileContent{Version: fileVersion}}

	b, err := os.ReadFile(file) //nolint:gosec
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.content); err != nil {
			return nil, errors.Wrap(err, "unable to parse the rules file")
		}

		s.existing = true

		if !s.content.STOrderSettled {
			s.settleAllLocked()
			s.content.STOrderSettled = true

			if err := s.save(); err != nil {
				return nil, err
			}
		}

		return s, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, errors.Wrap(err, "unable to read the rules file")
	}

	if err := s.migrateOldFiles(dir); err != nil {
		return nil, err
	}

	return s, nil
}

func (s *Store) save() error {
	if s.content.Version == 0 {
		s.content.Version = fileVersion
	}

	b, err := json.MarshalIndent(s.content, "", "  ")
	if err != nil {
		return errors.Wrap(err, "unable to encode the rules")
	}

	s.existing = true

	return errors.Wrap(atomicfile.Write(s.file, bytes.NewReader(append(b, '\n'))), "unable to write the rules")
}

// Imported reports whether the rules have been set up from the existing policies.
func (s *Store) Imported() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.content.ImportedAt != nil
}

// Reconciled reports whether the rules have ever been written into the policies.
func (s *Store) Reconciled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.content.ReconciledAt != nil
}

// MarkReconciled records that the rules were written into the policies now.
func (s *Store) MarkReconciled() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	old := s.content.ReconciledAt
	s.content.ReconciledAt = &now

	if err := s.save(); err != nil {
		s.content.ReconciledAt = old
		return err
	}

	return nil
}

// ValidatePattern checks a pattern and returns it trimmed.
func ValidatePattern(p string) (string, error) {
	p = strings.TrimSpace(p)

	switch {
	case p == "":
		return "", errors.New("the pattern is empty")
	case strings.ContainsAny(p, "\r\n"):
		return "", errors.New("a pattern is one line")
	case strings.HasPrefix(p, "#"):
		return "", errors.New("a pattern cannot start with # (that is a comment); write \\# to match a file that does")
	case strings.HasPrefix(p, "!"):
		return "", errors.New("a pattern cannot start with ! (use the Include type instead of writing negation)")
	}

	return p, nil
}

// NormalizeSource trims a source folder.
func NormalizeSource(src string) string {
	src = strings.TrimSpace(src)
	if len(src) > 1 {
		src = strings.TrimRight(src, "/")
	}

	return src
}

// scopeKey is the RespectUpstream map key for a bucket: "" for Global, "source:<p>" for a Source template,
// "repo:<id>" for a Target template, and "target:<p>:<id>" for a concrete source/target override.
func scopeKey(source, repoID string) string {
	switch {
	case source == "" && repoID == "":
		return ""
	case repoID == "":
		return "source:" + source
	case source == "":
		return "repo:" + repoID
	default:
		return "target:" + source + ":" + repoID
	}
}

func newID() (string, error) {
	id := make([]byte, 6)
	if _, err := rand.Read(id); err != nil {
		return "", errors.Wrap(err, "unable to create a rule id")
	}

	return hex.EncodeToString(id), nil
}

func sortRules(rs []Rule) {
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].Global() != rs[j].Global() {
			return rs[i].Global()
		}

		if rs[i].Source != rs[j].Source {
			return rs[i].Source < rs[j].Source
		}

		if rs[i].RepoID != rs[j].RepoID {
			return rs[i].RepoID < rs[j].RepoID
		}

		return rs[i].Order < rs[j].Order
	})
}

// Rules returns every rule, grouped by bucket (Global first, then by Source, then by RepoID), each bucket
// in its own Order.
func (s *Store) Rules() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := append([]Rule{}, s.content.Rules...)
	sortRules(out)

	return out
}

// Removed returns the rules that were taken away, newest first.
func (s *Store) Removed() []RemovedRule {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := append([]RemovedRule{}, s.content.Removed...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].RemovedAt.After(out[j].RemovedAt) })

	return out
}

// BucketRules returns one bucket's rules, in Order, optionally filtered to the given types (no types =
// every type).
func (s *Store) BucketRules(source, repoID string, types ...RuleType) []Rule {
	source = NormalizeSource(source)

	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.bucketRulesLocked(source, repoID, types...)
}

func (s *Store) bucketRulesLocked(source, repoID string, types ...RuleType) []Rule {
	keep := func(RuleType) bool { return true }
	if len(types) > 0 {
		want := map[RuleType]bool{}
		for _, t := range types {
			want[t] = true
		}

		keep = func(t RuleType) bool { return want[t] }
	}

	var out []Rule

	for _, r := range s.content.Rules {
		if r.Source == source && r.RepoID == repoID && keep(r.EffectiveType()) {
			out = append(out, r)
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })

	return out
}

func (s *Store) nextOrderLocked(source, repoID string) int {
	max := -1

	for _, r := range s.content.Rules {
		if r.Source == source && r.RepoID == repoID && r.Order > max {
			max = r.Order
		}
	}

	return max + 1
}

// dedupKey is what Add/Edit/Restore treat as "the same rule" within one bucket -- type-aware, so an
// Exclude and an Include with identical pattern text are different rows, and (for Ignore) also kind- and
// not-expired-aware, matching the pre-unification ignoreerr semantics.
func dedupKey(r Rule, now time.Time) (key string, ok bool) {
	if r.EffectiveType() == RuleIgnore && r.Expired(now) {
		return "", false
	}

	return string(r.EffectiveType()) + "\x00" + string(r.Kind) + "\x00" + r.Pattern, true
}

// Add stores a rule, assigning it the next Order in its bucket. Adding one that already exists in that
// bucket (same type, same pattern, and for Ignore the same kind and not expired) returns the existing rule.
func (s *Store) Add(r Rule) (Rule, bool, error) {
	p, err := ValidatePattern(r.Pattern)
	if err != nil {
		return Rule{}, false, err
	}

	r.Pattern = p
	r.Source = NormalizeSource(r.Source)
	r.Type = r.EffectiveType()

	if r.Type == RuleIgnore {
		if r.RepoID != "" {
			return Rule{}, false, errors.New("ignore-errors rules cannot be target-specific")
		}

		if !validKind(r.Kind) {
			return Rule{}, false, errors.Errorf("unknown error kind %q", r.Kind)
		}
	} else {
		r.Kind, r.Expires = "", nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	wantKey, _ := dedupKey(r, now)

	for _, o := range s.content.Rules {
		if o.Source != r.Source || o.RepoID != r.RepoID {
			continue
		}

		if k, ok := dedupKey(o, now); ok && k == wantKey {
			return o, false, nil
		}
	}

	if r.ID, err = newID(); err != nil {
		return Rule{}, false, err
	}

	r.Order = s.nextOrderLocked(r.Source, r.RepoID)

	if r.AddedBy == "" {
		r.AddedBy = AddedManual
	}

	if r.AddedBy != AddedImport {
		t := now
		r.AddedAt = &t
	}

	s.content.Rules = append(s.content.Rules, r)

	if err := s.save(); err != nil {
		s.content.Rules = s.content.Rules[:len(s.content.Rules)-1]
		return Rule{}, false, err
	}

	return r, true, nil
}

// Edit sets an existing rule's Pattern/Type/Kind/Expires to exactly the given values (ID, Source, RepoID,
// AddedAt and AddedBy are untouched) and returns it; ok is false when no rule has id. Source/RepoID are not
// editable here -- re-homing a rule to a different level/target is remove-then-add, not a correction.
// expiresDays<=0 clears Expires (Ignore only); >0 sets it that many days from now. Refuses a result that
// would collide with a different rule already at the same dedup key.
func (s *Store) Edit(id, pattern string, t RuleType, kind ErrorKind, expiresDays int) (Rule, bool, error) {
	p, err := ValidatePattern(pattern)
	if err != nil {
		return Rule{}, false, err
	}

	if t == "" {
		t = RuleExclude
	}

	if t == RuleIgnore && !validKind(kind) {
		return Rule{}, false, errors.Errorf("unknown error kind %q", kind)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1

	for i, r := range s.content.Rules {
		if r.ID == id {
			idx = i
		}
	}

	if idx == -1 {
		return Rule{}, false, nil
	}

	if t == RuleIgnore && s.content.Rules[idx].RepoID != "" {
		return Rule{}, false, errors.New("ignore-errors rules cannot be target-specific")
	}

	now := s.now()
	candidate := s.content.Rules[idx]
	candidate.Pattern, candidate.Type, candidate.Kind = p, t, ""

	if t == RuleIgnore {
		candidate.Kind = kind

		if expiresDays > 0 {
			exp := now.Add(time.Duration(expiresDays) * 24 * time.Hour) //nolint:mnd
			candidate.Expires = &exp
		} else {
			candidate.Expires = nil
		}
	} else {
		candidate.Expires = nil
	}

	wantKey, _ := dedupKey(candidate, now)

	for i, r := range s.content.Rules {
		if i == idx || r.Source != candidate.Source || r.RepoID != candidate.RepoID {
			continue
		}

		if k, ok := dedupKey(r, now); ok && k == wantKey {
			return Rule{}, false, errors.Errorf("%q is already a rule for this bucket", p)
		}
	}

	old := s.content.Rules[idx]
	s.content.Rules[idx] = candidate

	if err := s.save(); err != nil {
		s.content.Rules[idx] = old
		return Rule{}, false, err
	}

	return s.content.Rules[idx], true, nil
}

// Remove takes a rule away, keeping a record of it so it can be seen and restored.
func (s *Store) Remove(id string) (Rule, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i, r := range s.content.Rules {
		if r.ID != id {
			continue
		}

		oldRules, oldRemoved := s.content.Rules, s.content.Removed

		s.content.Rules = append(append([]Rule{}, oldRules[:i]...), oldRules[i+1:]...)
		s.content.Removed = append(append([]RemovedRule{}, oldRemoved...), RemovedRule{Rule: r, RemovedAt: s.now()})

		if err := s.save(); err != nil {
			s.content.Rules, s.content.Removed = oldRules, oldRemoved
			return Rule{}, false, err
		}

		return r, true, nil
	}

	return Rule{}, false, nil
}

// Restore re-adds a removed rule's id into the given bucket (which the caller has already decided is still
// valid -- this package has no idea whether a source or repo assignment still exists, see the server
// package's restoreRule), at the end of that bucket's Order. A rule already present there (same dedup key)
// is left as-is and returned instead of creating a duplicate.
func (s *Store) Restore(id, source, repoID string) (Rule, bool, error) {
	source = NormalizeSource(source)

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1

	for i, r := range s.content.Removed {
		if r.ID == id {
			idx = i
		}
	}

	if idx == -1 {
		return Rule{}, false, nil
	}

	removed := s.content.Removed[idx]
	r := removed.Rule
	r.Source, r.RepoID = source, repoID

	now := s.now()
	wantKey, _ := dedupKey(r, now)

	for _, o := range s.content.Rules {
		if o.Source == r.Source && o.RepoID == r.RepoID {
			if k, ok := dedupKey(o, now); ok && k == wantKey {
				oldRemoved := s.content.Removed
				s.content.Removed = append(append([]RemovedRule{}, oldRemoved[:idx]...), oldRemoved[idx+1:]...)

				if err := s.save(); err != nil {
					s.content.Removed = oldRemoved
					return Rule{}, false, err
				}

				return o, true, nil
			}
		}
	}

	r.Order = s.nextOrderLocked(r.Source, r.RepoID)

	oldRules, oldRemoved := s.content.Rules, s.content.Removed
	s.content.Rules = append(append([]Rule{}, oldRules...), r)
	s.content.Removed = append(append([]RemovedRule{}, oldRemoved[:idx]...), oldRemoved[idx+1:]...)

	if err := s.save(); err != nil {
		s.content.Rules, s.content.Removed = oldRules, oldRemoved
		return Rule{}, false, err
	}

	return r, true, nil
}

// Move swaps a rule's Order with the row adjacent to it in its own bucket's Order-sorted sequence (not
// adjacent raw Order values, which can have gaps after a Restore). dir<0 moves it up (earlier), dir>0 moves
// it down (later). ok is false when the rule doesn't exist or is already at that end of its bucket.
func (s *Store) Move(id string, dir int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *Rule

	for i := range s.content.Rules {
		if s.content.Rules[i].ID == id {
			target = &s.content.Rules[i]
		}
	}

	if target == nil {
		return false, nil
	}

	bucket := s.bucketRulesLocked(target.Source, target.RepoID)

	pos := -1

	for i, r := range bucket {
		if r.ID == id {
			pos = i
		}
	}

	neighborPos := pos
	if dir < 0 {
		neighborPos--
	} else {
		neighborPos++
	}

	if neighborPos < 0 || neighborPos >= len(bucket) {
		return false, nil
	}

	neighborID := bucket[neighborPos].ID

	var neighbor *Rule

	for i := range s.content.Rules {
		if s.content.Rules[i].ID == neighborID {
			neighbor = &s.content.Rules[i]
		}
	}

	oldTargetOrder, oldNeighborOrder := target.Order, neighbor.Order
	target.Order, neighbor.Order = oldNeighborOrder, oldTargetOrder

	if err := s.save(); err != nil {
		target.Order, neighbor.Order = oldTargetOrder, oldNeighborOrder
		return false, err
	}

	return true, nil
}

// RespectsUpstream reports whether a bucket appends its upstream's resolved rows after its own. Default
// true.
func (s *Store) RespectsUpstream(source, repoID string) bool {
	source = NormalizeSource(source)

	s.mu.RLock()
	defer s.mu.RUnlock()

	v, ok := s.content.RespectUpstream[scopeKey(source, repoID)]
	if !ok {
		return true
	}

	return v
}

// SetRespectsUpstream records whether a bucket appends its upstream's resolved rows after its own.
func (s *Store) SetRespectsUpstream(source, repoID string, v bool) error {
	source = NormalizeSource(source)
	key := scopeKey(source, repoID)

	s.mu.Lock()
	defer s.mu.Unlock()

	old, had := s.content.RespectUpstream[key]

	if s.content.RespectUpstream == nil {
		s.content.RespectUpstream = map[string]bool{}
	}

	s.content.RespectUpstream[key] = v

	if err := s.save(); err != nil {
		if had {
			s.content.RespectUpstream[key] = old
		} else {
			delete(s.content.RespectUpstream, key)
		}

		return err
	}

	return nil
}

// ApplyTemplate copies level's current Exclude/Include rules into the concrete (source, repoID) bucket,
// tagging each copy with (level, key) as its TemplateLevel/TemplateKey -- the single-template primitive
// Generate and a later propagate both share. key is "" for Global, a source path for a Source template,
// or a repo id for a Target template.
//
// It first removes (soft, via Remove -- same as any other removal: visible in the Removed list and
// restorable) every row already in the (source, repoID) bucket tagged with this exact (level, key), so
// calling it again -- a propagate, after the template's own content changed -- replaces exactly what it
// previously wrote there, leaving a manual row (or a different template's rows) untouched. A pattern the
// bucket already has from some other row (including a manual one) dedupes against that row instead of
// adding a second copy, and keeps its existing tag.
//
// It also sets RespectsUpstream(source, repoID) to false: the point of a template is that levels combine
// once, here, not by a live upstream walk at resolve time (see resolveBucket in the server package) -- so
// applying any template at all retires that walk for this bucket for good. A caller offering a one-level
// propagate (rather than Generate's all-three-levels call) must only ever do so for a (source, repoID)
// that was already generated at least once; propagating in isolation onto a bucket still relying on the
// live walk would silently drop whatever upstream level was never physically copied in.
func (s *Store) ApplyTemplate(level, key, source, repoID string) ([]Rule, error) {
	if source == "" || repoID == "" {
		return nil, errors.New("ApplyTemplate needs a concrete source and repo id to apply the template to")
	}

	source = NormalizeSource(source)

	var tplSource, tplRepoID string

	switch level {
	case TemplateGlobal:
		tplSource, tplRepoID = "", ""
	case TemplateSource:
		if key == "" {
			return nil, errors.New("a Source template needs a source")
		}

		tplSource, tplRepoID = NormalizeSource(key), ""
	case TemplateTarget:
		if key == "" {
			return nil, errors.New("a Target template needs a repo id")
		}

		tplSource, tplRepoID = "", key
	default:
		return nil, errors.Errorf("unknown template level %q", level)
	}

	for _, r := range s.BucketRules(source, repoID) {
		if r.TemplateLevel != level || r.TemplateKey != key {
			continue
		}

		if _, _, err := s.Remove(r.ID); err != nil {
			return nil, err
		}
	}

	var out []Rule

	for _, r := range s.BucketRules(tplSource, tplRepoID, RuleExclude, RuleInclude) {
		added, _, err := s.Add(Rule{
			Source:        source,
			RepoID:        repoID,
			Type:          r.Type,
			Pattern:       r.Pattern,
			Note:          r.Note,
			AddedBy:       AddedTemplate,
			TemplateLevel: level,
			TemplateKey:   key,
		})
		if err != nil {
			return nil, err
		}

		out = append(out, added)
	}

	if err := s.SetRespectsUpstream(source, repoID, false); err != nil {
		return nil, err
	}

	if err := s.Settle(source, repoID); err != nil {
		return nil, err
	}

	return out, nil
}

// priorityTier ranks where a row of a source-on-target bucket belongs, weakest first: rows copied from the
// Global template, then the Source template, then the Target template, then the rows typed on the pair
// itself. The last row that matches wins, so the later the tier, the higher the priority.
func priorityTier(r Rule) int {
	switch r.TemplateLevel {
	case TemplateGlobal:
		return 0
	case TemplateSource:
		return 1
	case TemplateTarget:
		return 2
	default:
		return 3
	}
}

// settleLocked puts one source-on-target bucket's rows in priority order: by tier (see priorityTier), and
// within a tier as they already were. It reports whether any row moved. Callers hold s.mu.
func (s *Store) settleLocked(source, repoID string) bool {
	var at []int

	for i, r := range s.content.Rules {
		if r.Source == source && r.RepoID == repoID {
			at = append(at, i)
		}
	}

	sorted := append([]int(nil), at...)

	sort.SliceStable(sorted, func(a, b int) bool {
		ra, rb := s.content.Rules[sorted[a]], s.content.Rules[sorted[b]]
		if ta, tb := priorityTier(ra), priorityTier(rb); ta != tb {
			return ta < tb
		}

		return ra.Order < rb.Order
	})

	changed := false

	for order, i := range sorted {
		if s.content.Rules[i].Order != order {
			s.content.Rules[i].Order = order
			changed = true
		}
	}

	return changed
}

// settleAllLocked settles every source-on-target bucket. Callers hold s.mu (or own the store alone).
func (s *Store) settleAllLocked() bool {
	type key struct{ source, repoID string }

	seen := map[key]bool{}
	changed := false

	for _, r := range s.content.Rules {
		k := key{r.Source, r.RepoID}
		if r.Source == "" || r.RepoID == "" || seen[k] {
			continue
		}

		seen[k] = true

		if s.settleLocked(r.Source, r.RepoID) {
			changed = true
		}
	}

	return changed
}

// Settle puts a source-on-target bucket's rows in priority order, so what a template copied in never outranks
// what was typed on the pair itself. Applying a template does this by itself.
func (s *Store) Settle(source, repoID string) error {
	if source == "" || repoID == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.settleLocked(NormalizeSource(source), repoID) {
		return nil
	}

	return s.save()
}


// Generate builds source/repoID's full rule set from every applicable template -- Global, source's own
// Source template, and repoID's own Target template, in that order -- by calling ApplyTemplate once per
// level, and records all three as the templates the pair uses. Used to seed a brand-new source/target
// assignment and, called again later, to fully regenerate one. A caller that only wants to propagate
// chosen templates uses ReapplyTemplate; adding or removing one is AddTemplate and DetachTemplate.
func (s *Store) Generate(source, repoID string) ([]Rule, error) {
	if source == "" || repoID == "" {
		return nil, errors.New("Generate needs a concrete source and repo id")
	}

	source = NormalizeSource(source)

	refs := []TemplateRef{{TemplateGlobal, ""}, {TemplateSource, source}, {TemplateTarget, repoID}}

	var out []Rule

	for _, ref := range refs {
		added, err := s.ApplyTemplate(ref.Level, ref.Key, source, repoID)
		if err != nil {
			return nil, err
		}

		out = append(out, added...)
	}

	return out, s.SetApplied(source, repoID, refs)
}

func sortRefs(refs []TemplateRef) []TemplateRef {
	seen := map[TemplateRef]bool{}
	out := []TemplateRef{}

	for _, r := range refs {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return templateOrder(out[i].Level) < templateOrder(out[j].Level) })

	return out
}

// AppliedTemplates returns the templates source/repoID uses, Global first.
func (s *Store) AppliedTemplates(source, repoID string) []TemplateRef {
	source = NormalizeSource(source)

	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.appliedLocked(source, repoID)
}

func (s *Store) appliedLocked(source, repoID string) []TemplateRef {
	k := scopeKey(source, repoID)

	if p, ok := s.content.Applied[k]; ok {
		return append([]TemplateRef{}, p.Templates...)
	}

	if s.content.Generated[k] {
		return []TemplateRef{{TemplateGlobal, ""}, {TemplateSource, source}, {TemplateTarget, repoID}}
	}

	return []TemplateRef{}
}

// UsesTemplate reports whether source/repoID uses the template.
func (s *Store) UsesTemplate(source, repoID string, ref TemplateRef) bool {
	for _, r := range s.AppliedTemplates(source, repoID) {
		if r == ref {
			return true
		}
	}

	return false
}

// SetApplied records the templates source/repoID uses; none at all takes the pair out of every propagate.
func (s *Store) SetApplied(source, repoID string, refs []TemplateRef) error {
	source = NormalizeSource(source)
	refs = sortRefs(refs)

	for _, r := range refs {
		if err := ValidateTemplateRef(r); err != nil {
			return err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	k := scopeKey(source, repoID)

	delete(s.content.Generated, k)

	if len(refs) == 0 {
		delete(s.content.Applied, k)
	} else {
		if s.content.Applied == nil {
			s.content.Applied = map[string]AppliedPair{}
		}

		s.content.Applied[k] = AppliedPair{Source: source, RepoID: repoID, Templates: refs}
	}

	return s.save()
}

// AppliedPairs lists every pair that uses at least one template.
func (s *Store) AppliedPairs() []AppliedPair {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := []AppliedPair{}

	for _, p := range s.content.Applied {
		out = append(out, p)
	}

	for k := range s.content.Generated {
		if _, ok := s.content.Applied[k]; ok {
			continue
		}

		rest, ok := strings.CutPrefix(k, "target:")
		if !ok {
			continue
		}

		i := strings.LastIndex(rest, ":")
		if i < 0 {
			continue
		}

		src, repoID := rest[:i], rest[i+1:]
		out = append(out, AppliedPair{Source: src, RepoID: repoID, Templates: s.appliedLocked(src, repoID)})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}

		return out[i].RepoID < out[j].RepoID
	})

	return out
}

// AddTemplate makes source/repoID use the template: its rules are written into the pair and recorded.
func (s *Store) AddTemplate(ref TemplateRef, source, repoID string) ([]Rule, error) {
	source = NormalizeSource(source)

	added, err := s.ApplyTemplate(ref.Level, ref.Key, source, repoID)
	if err != nil {
		return nil, err
	}

	return added, s.SetApplied(source, repoID, append(s.AppliedTemplates(source, repoID), ref))
}

// ReapplyTemplate writes the template's current rules into a pair that already uses it.
func (s *Store) ReapplyTemplate(ref TemplateRef, source, repoID string) ([]Rule, error) {
	if !s.UsesTemplate(source, repoID, ref) {
		return nil, errors.Errorf("%s does not use the %s template", source, ref.Level)
	}

	return s.ApplyTemplate(ref.Level, ref.Key, NormalizeSource(source), repoID)
}

// DetachTemplate stops source/repoID using the template and removes the rules it had written there. A rule
// typed on the pair by hand stays.
func (s *Store) DetachTemplate(ref TemplateRef, source, repoID string) ([]Rule, error) {
	source = NormalizeSource(source)

	var removed []Rule

	for _, r := range s.BucketRules(source, repoID) {
		if r.TemplateLevel != ref.Level || r.TemplateKey != ref.Key {
			continue
		}

		gone, _, err := s.Remove(r.ID)
		if err != nil {
			return nil, err
		}

		removed = append(removed, gone)
	}

	var keep []TemplateRef

	for _, r := range s.AppliedTemplates(source, repoID) {
		if r != ref {
			keep = append(keep, r)
		}
	}

	return removed, s.SetApplied(source, repoID, keep)
}

// TemplateHasRules reports whether the template has rules of its own.
func (s *Store) TemplateHasRules(ref TemplateRef) bool {
	src, repoID := templateBucket(ref)

	return len(s.BucketRules(src, repoID)) > 0
}

// CopyTemplateRules copies the Exclude and Include rules of template from into template to, in their order,
// skipping any that to already has. It returns how many were added.
func (s *Store) CopyTemplateRules(from, to TemplateRef) (int, error) {
	fromSrc, fromRepo := templateBucket(from)
	toSrc, toRepo := templateBucket(to)
	added := 0

	for _, r := range s.BucketRules(fromSrc, fromRepo, RuleExclude, RuleInclude) {
		_, isNew, err := s.Add(Rule{Source: toSrc, RepoID: toRepo, Type: r.EffectiveType(), Pattern: r.Pattern, Note: r.Note})
		if err != nil {
			return added, err
		}

		if isNew {
			added++
		}
	}

	return added, nil
}

// RemoveTemplateRules removes every rule of the template itself (they can be restored from Removed).
func (s *Store) RemoveTemplateRules(ref TemplateRef) error {
	src, repoID := templateBucket(ref)

	for _, r := range s.BucketRules(src, repoID) {
		if _, _, err := s.Remove(r.ID); err != nil {
			return err
		}
	}

	return nil
}

// IsGenerated reports whether source/repoID uses any template.
func (s *Store) IsGenerated(source, repoID string) bool {
	return len(s.AppliedTemplates(source, repoID)) > 0
}

// ForgetGenerated takes source/repoID out of every later propagate -- it was unassigned, or its policy was
// cleared back to the default on purpose.
func (s *Store) ForgetGenerated(source, repoID string) error {
	return s.SetApplied(source, repoID, nil)
}

// Import sets up Exclude rules from patterns that already exist in policies: global patterns, and per
// source. Only does anything once; the date of these rules is unknown. Unrelated to migrateOldFiles, which
// runs once on first Open and only when this package's own predecessor files exist.
func (s *Store) Import(global []string, bySource map[string][]string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.content.ImportedAt != nil {
		return 0, nil
	}

	have := map[string]bool{}
	for _, r := range s.content.Rules {
		have[r.Source+"\x00"+r.Pattern] = true
	}

	oldRules := s.content.Rules
	added := 0

	add := func(source, pattern string) error {
		p, err := ValidatePattern(pattern)
		if err != nil || have[source+"\x00"+p] {
			return nil //nolint:nilerr // a pattern that cannot be a rule is left in the policy, where it is
		}

		id, err := newID()
		if err != nil {
			return err
		}

		have[source+"\x00"+p] = true
		order := s.nextOrderLocked(source, "")
		added++
		s.content.Rules = append(s.content.Rules, Rule{ID: id, Source: source, Type: RuleExclude, Pattern: p, Order: order, AddedBy: AddedImport})

		return nil
	}

	for _, p := range global {
		if err := add("", p); err != nil {
			s.content.Rules = oldRules
			return 0, err
		}
	}

	globalSet := toSet(global)

	for src, ps := range bySource {
		for _, p := range ps {
			// a source pattern the global set already has is the same rule
			if globalSet[p] {
				continue
			}

			if err := add(NormalizeSource(src), p); err != nil {
				s.content.Rules = oldRules
				return 0, err
			}
		}
	}

	now := s.now()
	s.content.ImportedAt = &now

	if err := s.save(); err != nil {
		s.content.Rules, s.content.ImportedAt = oldRules, nil
		return 0, err
	}

	return added, nil
}

func toSet(ps []string) map[string]bool {
	m := make(map[string]bool, len(ps))
	for _, p := range ps {
		m[p] = true
	}

	return m
}

// GlobalPatterns returns the Exclude/Include patterns of the Global bucket, sorted.
func (s *Store) GlobalPatterns() []string {
	return s.patterns(func(r Rule) bool { return r.Global() && r.EffectiveType() != RuleIgnore })
}

// SourcePatterns returns the Exclude/Include patterns that belong to one source's own bucket only, sorted.
func (s *Store) SourcePatterns(source string) []string {
	source = NormalizeSource(source)

	return s.patterns(func(r Rule) bool {
		return !r.Global() && r.RepoID == "" && r.Source == source && r.EffectiveType() != RuleIgnore
	})
}

func (s *Store) patterns(keep func(Rule) bool) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []string

	for _, r := range s.content.Rules {
		if keep(r) {
			out = append(out, r.Pattern)
		}
	}

	return Unique(out)
}

// NetRule is an Exclude/Include pattern that applies to a source (Global ∪ that source's own bucket, never
// a Target override), and where it comes from. Pre-dates Target levels; kept for the existing "Net rules"
// GUI view and its API, which this slice doesn't change the shape of.
type NetRule struct {
	Pattern string   `json:"pattern"`
	Type    RuleType `json:"type"`
	// From is "global", "source", or "both" when the same (pattern, type) is in both.
	From    string     `json:"from"`
	RuleIDs []string   `json:"ruleIds"`
	AddedAt *time.Time `json:"addedAt,omitempty"`
	AddedBy string     `json:"addedBy"`
}

// Net returns the Exclude/Include rules that apply to a source: the global rules and the source's own, one
// row per (pattern, type).
func (s *Store) Net(source string) []NetRule {
	source = NormalizeSource(source)

	s.mu.RLock()
	defer s.mu.RUnlock()

	byKey := map[string]*NetRule{}

	for _, r := range s.content.Rules {
		t := r.EffectiveType()
		if t == RuleIgnore || r.RepoID != "" || (!r.Global() && r.Source != source) {
			continue
		}

		from := "source"
		if r.Global() {
			from = "global"
		}

		key := string(t) + "\x00" + r.Pattern

		n := byKey[key]
		if n == nil {
			n = &NetRule{Pattern: r.Pattern, Type: t, From: from, AddedAt: r.AddedAt, AddedBy: r.AddedBy}
			byKey[key] = n
		} else if n.From != from {
			n.From = "both"
		}

		n.RuleIDs = append(n.RuleIDs, r.ID)
	}

	out := make([]NetRule, 0, len(byKey))
	for _, n := range byKey {
		out = append(out, *n)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Pattern != out[j].Pattern {
			return out[i].Pattern < out[j].Pattern
		}

		return out[i].Type < out[j].Type
	})

	return out
}

// NetPatterns returns the Exclude/Include patterns that apply to a source, sorted (Include patterns as
// plain text -- ToKopiaLines, not this, is what adds the "!" for Kopia).
func (s *Store) NetPatterns(source string) []string {
	var out []string
	for _, n := range s.Net(source) {
		out = append(out, n.Pattern)
	}

	return out
}

// Unique returns the patterns once each, sorted.
func Unique(ps []string) []string {
	seen := map[string]bool{}
	out := []string{}

	for _, p := range ps {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}

	sort.Strings(out)

	return out
}

// SameSet reports whether two lists hold the same patterns, ignoring order and repeats. Only meaningful for
// an unordered comparison (e.g. "has this pattern text been added at all") -- never use this to compare
// what should be WRITTEN to a policy, since that is order-sensitive (see ToKopiaLines).
func SameSet(a, b []string) bool {
	x, y := Unique(a), Unique(b)
	if len(x) != len(y) {
		return false
	}

	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}

	return true
}

// Difference returns what is in a and not in b, sorted.
func Difference(a, b []string) []string {
	in := toSet(b)
	out := []string{}

	for _, p := range Unique(a) {
		if !in[p] {
			out = append(out, p)
		}
	}

	return out
}

// Failure is one error of a snapshot.
type Failure struct {
	Path  string
	Error string
}

// Ignored reports whether an active Ignore rule hides the error.
func (s *Store) Ignored(source, p, msg string) bool {
	if s == nil {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.now()

	for _, r := range s.content.Rules {
		if r.Matches(source, p, msg, now) {
			return true
		}
	}

	return false
}

// Covered says, for each failure, whether an Ignore rule hides it, and how many are hidden. The one place
// that decides what counts as ignored, for every view and check that reports failed files.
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

// CoveringIgnore reports every active Ignore rule covering path (by reach, regardless of Kind), for a
// status lookup on an object that hasn't necessarily failed. exact is true when at least one of them is an
// exact, anchored match for this one object.
func (s *Store) CoveringIgnore(source, path string, isDir bool) (ruleIDs []string, exact bool, ok bool) {
	if s == nil {
		return nil, false, false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := s.now()

	for _, r := range s.content.Rules {
		if r.EffectiveType() != RuleIgnore || r.Expired(now) {
			continue
		}

		if r.Source != "" && strings.TrimRight(source, "/") != r.Source {
			continue
		}

		m, err := NewMatcher(r.Pattern)
		if err != nil {
			continue
		}

		rel := strings.Trim(path, "/")
		if !m.Reaches(rel, isDir) {
			continue
		}

		literal := "/" + EscapeLiteral(rel)
		if isDir {
			literal += "/"
		}

		ex := !HasWildcard(r.Pattern) && r.Pattern == literal

		ruleIDs = append(ruleIDs, r.ID)
		exact = exact || ex
	}

	return ruleIDs, exact, len(ruleIDs) > 0
}

// migrateOldFiles is the one-shot rewrite from this package's two predecessors (exclusion-rules.json,
// ignored-errors.json) into the unified file. Safe with either, both, or neither present. Deletes the old
// files once the new one is written -- no dual-read code path is kept afterward.
func (s *Store) migrateOldFiles(dir string) error {
	oldExclusions := filepath.Join(dir, "exclusion-rules.json")
	oldIgnored := filepath.Join(dir, "ignored-errors.json")

	var haveExclusions, haveIgnored bool

	if b, err := os.ReadFile(oldExclusions); err == nil { //nolint:gosec
		var c struct {
			Version      int                      `json:"version"`
			ImportedAt   *time.Time               `json:"importedAt,omitempty"`
			ReconciledAt *time.Time               `json:"reconciledAt,omitempty"`
			Rules        []legacyExclusionRule    `json:"rules"`
			Removed      []legacyExclusionRemoved `json:"removed,omitempty"`
		}

		if err := json.Unmarshal(b, &c); err != nil {
			return errors.Wrap(err, "unable to parse exclusion-rules.json for migration")
		}

		s.content.ImportedAt, s.content.ReconciledAt = c.ImportedAt, c.ReconciledAt

		orders := map[string]int{}

		for _, lr := range c.Rules {
			pattern := lr.Pattern

			// exclusion-rules.json's own one-time anchoring migration (its fileVersion 2) rewrote a
			// pattern that relied on Kopia's "a slash in the middle also roots it" rule into the same
			// meaning spelled out with an explicit leading '/', so the house rule ("only a leading slash
			// anchors") doesn't silently reinterpret it. A file whose migration never ran (Version < 2)
			// still needs that rewrite now, since this is the last time anything reads its raw patterns.
			if c.Version < 2 && ToKopiaSyntax(pattern) != pattern {
				pattern = "/" + pattern
			}

			key := lr.Source
			r := Rule{ID: lr.ID, Source: lr.Source, Type: RuleExclude, Pattern: pattern, Order: orders[key], AddedAt: lr.AddedAt, AddedBy: lr.AddedBy, Note: lr.Note}
			orders[key]++
			s.content.Rules = append(s.content.Rules, r)
		}

		for _, lr := range c.Removed {
			s.content.Removed = append(s.content.Removed, RemovedRule{
				Rule:      Rule{ID: lr.ID, Source: lr.Source, Type: RuleExclude, Pattern: lr.Pattern, AddedAt: lr.AddedAt, AddedBy: lr.AddedBy, Note: lr.Note},
				RemovedAt: lr.RemovedAt,
			})
		}

		haveExclusions = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.Wrap(err, "unable to read exclusion-rules.json for migration")
	}

	if b, err := os.ReadFile(oldIgnored); err == nil { //nolint:gosec
		var c struct {
			Rules []legacyIgnoreRule `json:"rules"`
		}

		if err := json.Unmarshal(b, &c); err != nil {
			return errors.Wrap(err, "unable to parse ignored-errors.json for migration")
		}

		orders := map[string]int{}

		for _, lr := range c.Rules {
			pattern := lr.Pattern
			if pattern == "" {
				// pre-Pattern shape: a folder/file Scope + relative Path, migrated the same way
				// ignoreerr.Open used to, once, before this package existed.
				switch lr.Scope {
				case "folder":
					if lr.Path == "" {
						pattern = "*"
					} else {
						pattern = "/" + lr.Path + "/"
					}
				default:
					pattern = "/" + lr.Path
				}
			}

			key := lr.Source
			created := lr.Created
			r := Rule{ID: lr.ID, Source: lr.Source, Type: RuleIgnore, Pattern: pattern, Kind: ErrorKind(lr.Kind), Expires: lr.Expires, Order: orders[key], AddedAt: &created, AddedBy: AddedImport}
			orders[key]++
			s.content.Rules = append(s.content.Rules, r)
		}

		haveIgnored = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.Wrap(err, "unable to read ignored-errors.json for migration")
	}

	if !haveExclusions && !haveIgnored {
		return nil
	}

	if err := s.save(); err != nil {
		return errors.Wrap(err, "unable to write the migrated rules file")
	}

	if haveExclusions {
		_ = os.Remove(oldExclusions)
	}

	if haveIgnored {
		_ = os.Remove(oldIgnored)
	}

	return nil
}

type legacyExclusionRule struct {
	ID      string     `json:"id"`
	Source  string     `json:"source"`
	Pattern string     `json:"pattern"`
	AddedAt *time.Time `json:"addedAt,omitempty"`
	AddedBy string     `json:"addedBy"`
	Note    string     `json:"note,omitempty"`
}

type legacyExclusionRemoved struct {
	legacyExclusionRule

	RemovedAt time.Time `json:"removedAt"`
}

type legacyIgnoreRule struct {
	ID      string     `json:"id"`
	Source  string     `json:"source"`
	Pattern string     `json:"pattern"`
	Kind    string     `json:"kind,omitempty"`
	Created time.Time  `json:"created"`
	Expires *time.Time `json:"expires,omitempty"`
	Path    string     `json:"path"`
	Scope   string     `json:"scope"`
}
