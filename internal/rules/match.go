package rules

import (
	"strings"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/wcmatch"
)

// Matcher says whether a path of a snapshot source is left out by a pattern, the way Kopia decides it
// while taking a snapshot (a pattern is relative to the source folder; matching is case sensitive).
type Matcher struct {
	m wcmatch.WildcardMatcher
}

// ToKopiaSyntax rewrites a house-syntax pattern into the real gitignore syntax Kopia's own wcmatch engine
// uses, before it is matched or written into a Kopia policy. The house rule is simpler than Kopia's own: a
// leading '/' anchors a pattern to the source root, anything else matches at any depth -- full stop,
// regardless of an internal slash, which wcmatch would otherwise silently root on its own ("an unrooted
// pattern that contains a slash in the middle should be considered rooted", internal/wcmatch/wcmatch.go).
// Only that one case is rewritten (an explicit **/ prefix forces Kopia to honor "any depth"); every other
// pattern passes through unchanged, since Kopia's own rule already agrees with the house one for it. Call
// this exactly once on a house-syntax pattern -- it is not safe to call again on its own output. Never
// prefixes "!" -- that is Type==RuleInclude's job, done by ToKopiaLines, not by the pattern text itself.
func ToKopiaSyntax(pattern string) string {
	body := strings.TrimSuffix(pattern, "/")
	if strings.HasPrefix(body, "/") || !strings.Contains(body, "/") {
		return pattern
	}

	return "**/" + pattern
}

// ToKopiaSyntaxAll applies ToKopiaSyntax to every pattern. For an UNORDERED comparison only (e.g. "does the
// policy already have this pattern text", drift reporting) -- never to build what gets WRITTEN to a
// policy, which is order- and type-sensitive; see ToKopiaLines for that.
func ToKopiaSyntaxAll(patterns []string) []string {
	out := make([]string, len(patterns))
	for i, p := range patterns {
		out[i] = ToKopiaSyntax(p)
	}

	return out
}

// ToKopiaLines translates an ORDER-SORTED list of Exclude/Include rules into real Kopia gitignore lines, in
// the same order, prefixing "!" for RuleInclude after the anchoring rewrite above. No sorting, no deduping
// here -- order is load-bearing: fs/ignorefs.go evaluates a source's IgnoreRules sequentially, and a later
// rule can flip an earlier one's effect only when its negation polarity matches the running state. A
// RuleIgnore row is skipped (never written to policy) rather than erroring, since callers that build this
// from a whole bucket (mixed types, by the unified list's own design) shouldn't have to pre-filter.
func ToKopiaLines(rs []Rule) []string {
	out := make([]string, 0, len(rs))

	for _, r := range rs {
		switch r.EffectiveType() {
		case RuleExclude:
			out = append(out, ToKopiaSyntax(r.Pattern))
		case RuleInclude:
			out = append(out, "!"+ToKopiaSyntax(r.Pattern))
		case RuleIgnore:
			// never reaches Kopia policy
		}
	}

	return out
}

// NewMatcher compiles a house-syntax pattern, translating it to real Kopia syntax first (see ToKopiaSyntax)
// so every caller -- GUI-facing match checks here, and the policy write path in the server package -- agrees
// on what a pattern matches. Matching itself has no notion of Include/Exclude; that is a property of where
// the pattern sits in a resolved list (see ToKopiaLines/fs/ignorefs.go), not of the matcher.
func NewMatcher(pattern string) (*Matcher, error) {
	p, err := ValidatePattern(pattern)
	if err != nil {
		return nil, err
	}

	m, err := wcmatch.NewWildcardMatcher(ToKopiaSyntax(p), wcmatch.IgnoreCase(false), wcmatch.BaseDir(""))
	if err != nil {
		return nil, errors.Wrap(err, "the pattern is not valid")
	}

	return &Matcher{m: *m}, nil
}

// Match reports whether the path, relative to the source folder, is excluded. Kopia hands its matchers
// paths that start with a slash ("/Projects/a/build"), so that is what is matched here too.
func (m *Matcher) Match(path string, isDir bool) bool {
	return m.m.Match("/"+strings.TrimPrefix(path, "/"), isDir)
}

// Reaches reports whether the matcher excludes rel (relative to a source, no leading slash) or an ancestor
// of it -- the same way Kopia stops descending once a folder matches, so a pattern matching an ancestor
// folder is understood to reach every path under it too. leafIsDir says whether rel's own last segment is a
// directory.
func (m *Matcher) Reaches(rel string, leafIsDir bool) bool {
	parts := strings.Split(rel, "/")

	for i := range parts {
		p := strings.Join(parts[:i+1], "/")

		if i < len(parts)-1 {
			if m.Match(p, true) {
				return true
			}

			continue
		}

		if m.Match(p, leafIsDir) {
			return true
		}
	}

	return false
}

// EscapeLiteral backslash-escapes wcmatch's wildcard characters (\, *, ?, [) in s, so a pattern built from a
// real file or folder name always matches that literal name -- never a wildcard a name like "[Gmail].mbox"
// or "a*b" would otherwise spell by accident (internal/wcmatch/wcmatch.go: '\' followed by any character is
// that character, literally). / is left alone: a real path's own separators should still separate.
func EscapeLiteral(s string) string {
	if !strings.ContainsAny(s, `\*?[`) {
		return s
	}

	var b strings.Builder

	for _, r := range s {
		switch r {
		case '\\', '*', '?', '[':
			b.WriteByte('\\')
		}

		b.WriteRune(r)
	}

	return b.String()
}

// HasWildcard reports whether a pattern uses glob syntax -- an unescaped *, ? or [ -- so it can never be an
// exact, anchored match for one specific object. An escaped one (see EscapeLiteral) doesn't count: it's
// already how an exact pattern spells a name that happens to contain that character literally.
func HasWildcard(pattern string) bool {
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++ // skip the escaped character, whatever it is
		case '*', '?', '[':
			return true
		}
	}

	return false
}

// exactPattern is the literal, anchored house-syntax pattern naming exactly this one object, the form the
// GUI's handling control writes when it excludes or ignores a single clicked file or folder.
func exactPattern(path string, isDir bool) string {
	p := "/" + EscapeLiteral(strings.Trim(path, "/"))
	if isDir {
		p += "/"
	}

	return p
}

// OverlapCandidate is one existing pattern to compare a candidate pattern against. Overlap reasons about
// pattern text only -- it has no notion of which mechanism (Exclude vs Ignore errors) either side belongs
// to; the caller classifies what a reach means for its own pair of mechanisms.
type OverlapCandidate struct {
	ID      string
	Pattern string
}

// literalObject reports the relative path and directory-ness a pattern names, when it names exactly one
// object rather than a family of them: no wildcard characters (HasWildcard), and not empty once trimmed of
// its anchor and folders-only slashes (so "*" and "/" alone are not objects). A literal pattern can still be
// unanchored ("Lib/Apps", matching that name at any depth, same as every other house pattern) -- ok says
// only that it is wildcard-free, not that it is anchored.
func literalObject(p string) (rel string, isDir bool, ok bool) {
	if HasWildcard(p) {
		return "", false, false
	}

	isDir = strings.HasSuffix(p, "/")
	rel = strings.Trim(p, "/")

	return rel, isDir, rel != ""
}

// reaches reports whether covering, compiled as a matcher, reaches the one object literalPattern names. It
// is false whenever literalPattern does not name a single literal object (see literalObject) or covering is
// not a valid pattern -- callers always have validated patterns already, so this is a defensive false, not a
// reported error.
func reaches(covering, literalPattern string) bool {
	rel, isDir, ok := literalObject(literalPattern)
	if !ok {
		return false
	}

	m, err := NewMatcher(covering)
	if err != nil {
		return false
	}

	return m.Reaches(rel, isDir)
}

// Overlap reports, among others, which already reach pattern as the one literal object it names (hiddenBy
// -- pattern can never match anything one of these doesn't already), and which others pattern itself would
// reach as the one literal object they each name (hides -- if pattern were in force, those rules would
// never see anything only they covered). A pattern with wildcards names no single object, so it can appear
// as the covering side of a comparison but never as the covered side; an exact duplicate of pattern is
// skipped, since each store already dedups that itself on Add.
func Overlap(pattern string, others []OverlapCandidate) (hiddenBy, hides []OverlapCandidate) {
	for _, o := range others {
		if o.Pattern == pattern {
			continue
		}

		if reaches(o.Pattern, pattern) {
			hiddenBy = append(hiddenBy, o)
		}

		if reaches(pattern, o.Pattern) {
			hides = append(hides, o)
		}
	}

	return hiddenBy, hides
}

// Covering reports the first net Exclude/Include rule of source that matches path (an absolute path under
// source, walking down its segments the way Kopia excludes a folder and everything under it), the
// pattern(s) behind it, and whether that pattern is an exact, anchored match for this one object rather
// than a broader rule that also covers others. isDir says whether path itself is a directory; ok is false
// when path isn't under source or nothing covers it. Global ∪ that source's own bucket only -- never a
// Target override (see the package doc); the server package's resolveEffectiveRules is the target-aware
// equivalent used for the actual Kopia write.
func (s *Store) Covering(source, path string, isDir bool) (pattern string, ruleIDs []string, exact bool, ok bool) {
	rel, ok := RelativeToSource(source, path)
	if !ok {
		return "", nil, false, false
	}

	matchers := s.netMatchers(source)
	parts := strings.Split(rel, "/")

	n, found := firstCoveringNetRule(parts, isDir, func(seg string, dir bool) (NetRule, bool) {
		for _, c := range matchers {
			if c.m.Match(seg, dir) {
				return c.n, true
			}
		}

		return NetRule{}, false
	})
	if !found {
		return "", nil, false, false
	}

	exact = !HasWildcard(n.Pattern) && n.Pattern == exactPattern(rel, isDir)

	return n.Pattern, n.RuleIDs, exact, true
}

// CoveringEither is Covering for a path whose directory-ness isn't known (an already-recorded failure
// carries no such flag) -- it tries both and reports the first match either way.
func (s *Store) CoveringEither(source, path string) (pattern string, ruleIDs []string, exact bool, ok bool) {
	if p, ids, ex, ok := s.Covering(source, path, false); ok {
		return p, ids, ex, true
	}

	return s.Covering(source, path, true)
}

// RelativeToSource reports path's position relative to source (no leading or trailing slash), when path is
// source itself or under it -- the one place that strips the source prefix off an absolute path, shared by
// Store.Covering here and by the server package's combined status endpoint for Ignore rules, whose own
// Rule.Matches/CoveringIgnore take a path already relative to source.
func RelativeToSource(source, path string) (string, bool) {
	source = strings.TrimSuffix(source, "/")
	if path == source {
		return "", true
	}

	prefix := source + "/"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}

	return strings.TrimSuffix(strings.TrimPrefix(path, prefix), "/"), true
}

type compiledNetRule struct {
	n NetRule
	m *Matcher
}

func (s *Store) netMatchers(source string) []compiledNetRule {
	var out []compiledNetRule

	for _, n := range s.Net(source) {
		if m, err := NewMatcher(n.Pattern); err == nil {
			out = append(out, compiledNetRule{n, m})
		}
	}

	return out
}

// firstCoveringNetRule walks down the path from the source folder and returns the first match. A folder
// that is left out takes everything below it; leafIsDir says whether the path's own last segment is a
// directory.
func firstCoveringNetRule(parts []string, leafIsDir bool, match func(rel string, isDir bool) (NetRule, bool)) (NetRule, bool) {
	for i := range parts {
		rel := strings.Join(parts[:i+1], "/")

		if i < len(parts)-1 {
			if n, ok := match(rel, true); ok {
				return n, true
			}

			continue
		}

		if n, ok := match(rel, leafIsDir); ok {
			return n, true
		}
	}

	return NetRule{}, false
}
