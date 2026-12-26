package rules_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/rules"
)

func open(t *testing.T) (*rules.Store, string) {
	t.Helper()

	dir := t.TempDir()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

	s, err := rules.Open(dir, func() time.Time { return now })
	require.NoError(t, err)

	return s, dir
}

// TestRuleJSONUsesLowerCamelCaseKeys guards a real regression: Rule originally had no json tags at all,
// so every field serialized under its capitalized Go name (ID, Source, RepoID, ...) instead of the
// lowerCamelCase the GUI and every other API response use (id, source, repoId, ...) -- the GUI would have
// read every field as undefined. Covers Rule, RemovedRule and NetRule, the three wire-facing shapes in
// this package.
func TestRuleJSONUsesLowerCamelCaseKeys(t *testing.T) {
	b, err := json.Marshal(rules.Rule{ID: "x", Source: "/s", RepoID: "r1", Type: rules.RuleInclude, Pattern: "*.tmp", Order: 2})
	require.NoError(t, err)

	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))

	for _, key := range []string{"id", "source", "repoId", "type", "pattern", "order"} {
		require.Contains(t, m, key, "Rule JSON should have a %q key", key)
	}
	for _, key := range []string{"ID", "Source", "RepoID", "Type", "Pattern", "Order"} {
		require.NotContains(t, m, key, "Rule JSON should not leak the Go field name %q", key)
	}

	removedB, err := json.Marshal(rules.RemovedRule{Rule: rules.Rule{ID: "x"}, RemovedAt: time.Unix(0, 0)})
	require.NoError(t, err)

	var removedM map[string]any
	require.NoError(t, json.Unmarshal(removedB, &removedM))
	require.Contains(t, removedM, "removedAt")

	netB, err := json.Marshal(rules.NetRule{Pattern: "*.tmp", Type: rules.RuleExclude, From: "global", RuleIDs: []string{"x"}})
	require.NoError(t, err)

	var netM map[string]any
	require.NoError(t, json.Unmarshal(netB, &netM))

	for _, key := range []string{"pattern", "type", "from", "ruleIds"} {
		require.Contains(t, netM, key, "NetRule JSON should have a %q key", key)
	}
}

func TestAddValidatesDedupesAndDates(t *testing.T) {
	s, _ := open(t)

	r, added, err := s.Add(rules.Rule{Pattern: "  node_modules/ "})
	require.NoError(t, err)
	require.True(t, added)
	require.Equal(t, "node_modules/", r.Pattern)
	require.Equal(t, rules.AddedManual, r.AddedBy)
	require.NotNil(t, r.AddedAt)
	require.True(t, r.Global())
	require.Equal(t, rules.RuleExclude, r.EffectiveType())
	require.Len(t, r.ID, 12)

	again, added, err := s.Add(rules.Rule{Pattern: "node_modules/"})
	require.NoError(t, err)
	require.False(t, added)
	require.Equal(t, r.ID, again.ID)

	// the same pattern for a source is a different rule
	_, added, err = s.Add(rules.Rule{Source: "/Users/me/", Pattern: "node_modules/"})
	require.NoError(t, err)
	require.True(t, added)
	require.Len(t, s.Rules(), 2)

	// the same pattern text with a different Type is a different rule too, in the same bucket
	_, added, err = s.Add(rules.Rule{Source: "/Users/me/", Pattern: "node_modules/", Type: rules.RuleInclude})
	require.NoError(t, err)
	require.True(t, added)
	require.Len(t, s.BucketRules("/Users/me", ""), 2)

	for _, bad := range []string{"", "   ", "a\nb", "# comment", "!keep"} {
		_, _, err := s.Add(rules.Rule{Pattern: bad})
		require.Error(t, err, bad)
	}

	// an Ignore rule can never be target-specific
	_, _, err = s.Add(rules.Rule{Source: "/Users/me", RepoID: "repo1", Type: rules.RuleIgnore, Pattern: "/x"})
	require.Error(t, err)
}

func TestRulesSurviveReopeningAndRemovalIsKept(t *testing.T) {
	s, dir := open(t)

	r, _, err := s.Add(rules.Rule{Pattern: ".Trash/", AddedBy: rules.AddedCompare})
	require.NoError(t, err)

	reopened, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.Equal(t, []string{".Trash/"}, reopened.GlobalPatterns())

	got, ok, err := reopened.Remove(r.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, r.ID, got.ID)
	require.Empty(t, reopened.Rules())
	require.Len(t, reopened.Removed(), 1)
	require.Equal(t, ".Trash/", reopened.Removed()[0].Pattern)

	_, ok, err = reopened.Remove("nope")
	require.NoError(t, err)
	require.False(t, ok)

	again, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.Len(t, again.Removed(), 1)
}

func TestBucketOrderIsScopedAndMoveOnlySwapsWithinABucket(t *testing.T) {
	s, _ := open(t)

	g1, _, err := s.Add(rules.Rule{Pattern: "g1"})
	require.NoError(t, err)
	g2, _, err := s.Add(rules.Rule{Pattern: "g2"})
	require.NoError(t, err)

	src1, _, err := s.Add(rules.Rule{Source: "/Users/me", Pattern: "s1"})
	require.NoError(t, err)

	require.Equal(t, []rules.Rule{g1, g2}, s.BucketRules("", ""))
	require.Equal(t, []rules.Rule{src1}, s.BucketRules("/Users/me", ""))

	// g1 is first in its bucket: moving it up is a no-op (false, not an error)
	ok, err := s.Move(g1.ID, -1)
	require.NoError(t, err)
	require.False(t, ok)

	// src1 is alone in its own bucket: it can't swap with g2, even though Order values might collide
	ok, err = s.Move(src1.ID, -1)
	require.NoError(t, err)
	require.False(t, ok)

	ok, err = s.Move(g1.ID, 1)
	require.NoError(t, err)
	require.True(t, ok)

	bucket := s.BucketRules("", "")
	require.Equal(t, g2.ID, bucket[0].ID)
	require.Equal(t, g1.ID, bucket[1].ID)
}

// TestTargetTemplateIsDistinctFromGlobal guards the real bug Global() used to have: a row with no Source
// (Source=="") but a RepoID set -- a Target template, shared by every source backed up to that repo -- used
// to read as Global() too, since Global() only ever checked Source. That meant a Target-template row would
// have collided with Global in scopeKey (same RespectUpstream entry) and been miscounted by GlobalPatterns.
func TestTargetTemplateIsDistinctFromGlobal(t *testing.T) {
	s, _ := open(t)

	g, _, err := s.Add(rules.Rule{Pattern: "g1"})
	require.NoError(t, err)
	require.True(t, g.Global())
	require.False(t, g.TargetTemplate())

	tt, _, err := s.Add(rules.Rule{RepoID: "s3", Pattern: "*.zip"})
	require.NoError(t, err)
	require.False(t, tt.Global())
	require.True(t, tt.TargetTemplate())

	// distinct buckets: adding the target-template row must not have landed in Global's bucket, and vice versa
	require.Equal(t, []rules.Rule{g}, s.BucketRules("", ""))
	require.Equal(t, []rules.Rule{tt}, s.BucketRules("", "s3"))
	require.Equal(t, []string{"g1"}, s.GlobalPatterns(), "a Target-template row must not count as Global")

	// distinct RespectUpstream entries -- setting one must not affect the other
	require.NoError(t, s.SetRespectsUpstream("", "s3", false))
	require.False(t, s.RespectsUpstream("", "s3"))
	require.True(t, s.RespectsUpstream("", ""), "Global's own respects-upstream flag is independent of a Target template's")
}

// TestGenerateCombinesAllThreeLevelsAndTagsEachRow guards the main Stage 2 contract: Generate copies
// Global, the source's own Source template, and the repo's own Target template into one concrete
// (source, repoID) bucket, tags each copy with where it came from, and retires the live upstream walk
// (RespectsUpstream) for that bucket since everything now lives there explicitly.
func TestGenerateCombinesAllThreeLevelsAndTagsEachRow(t *testing.T) {
	s, _ := open(t)

	_, _, err := s.Add(rules.Rule{Pattern: "*.tmp"}) // Global
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{Source: "/home", Pattern: "Downloads/"}) // Source template for /home
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{RepoID: "s3", Pattern: "*.zip"}) // Target template for s3
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{Source: "/other", Pattern: "ignored-elsewhere/"}) // a different source's template
	require.NoError(t, err)

	generated, err := s.Generate("/home", "s3")
	require.NoError(t, err)
	require.Len(t, generated, 3)

	bucket := s.BucketRules("/home", "s3")
	require.Len(t, bucket, 3)

	byPattern := map[string]rules.Rule{}
	for _, r := range bucket {
		byPattern[r.Pattern] = r
	}

	require.Equal(t, rules.TemplateGlobal, byPattern["*.tmp"].TemplateLevel)
	require.Empty(t, byPattern["*.tmp"].TemplateKey)
	require.Equal(t, rules.TemplateSource, byPattern["Downloads/"].TemplateLevel)
	require.Equal(t, "/home", byPattern["Downloads/"].TemplateKey)
	require.Equal(t, rules.TemplateTarget, byPattern["*.zip"].TemplateLevel)
	require.Equal(t, "s3", byPattern["*.zip"].TemplateKey)
	require.Equal(t, rules.AddedTemplate, byPattern["*.zip"].AddedBy)

	require.False(t, s.RespectsUpstream("/home", "s3"), "Generate retires the live upstream walk for this bucket")
}

// TestApplyTemplateReplacesOnlyItsOwnRowsAndLeavesManualAlone guards propagate's core promise: a second
// ApplyTemplate call for the same (level, key) removes exactly the rows it previously wrote (even after
// the template's own content changed) and leaves a manual row, and a different template's rows, alone.
func TestApplyTemplateReplacesOnlyItsOwnRowsAndLeavesManualAlone(t *testing.T) {
	s, _ := open(t)

	_, _, err := s.Add(rules.Rule{RepoID: "s3", Pattern: "*.zip"}) // Target template for s3
	require.NoError(t, err)

	_, err = s.ApplyTemplate(rules.TemplateTarget, "s3", "/home", "s3")
	require.NoError(t, err)

	// a manual row, and a row from a different level, both already in the bucket
	_, _, err = s.Add(rules.Rule{Source: "/home", RepoID: "s3", Pattern: "my-own-rule/"})
	require.NoError(t, err)
	_, err = s.ApplyTemplate(rules.TemplateGlobal, "", "/home", "s3")
	require.NoError(t, err)

	require.Len(t, s.BucketRules("/home", "s3"), 2) // *.zip (target) + my-own-rule/ (manual); no global rules exist yet

	// the Target template's own content changes
	_, _, err = s.Remove(s.BucketRules("", "s3")[0].ID)
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{RepoID: "s3", Pattern: "*.bak"})
	require.NoError(t, err)

	applied, err := s.ApplyTemplate(rules.TemplateTarget, "s3", "/home", "s3")
	require.NoError(t, err)
	require.Len(t, applied, 1)
	require.Equal(t, "*.bak", applied[0].Pattern)

	bucket := s.BucketRules("/home", "s3")
	var patterns []string
	for _, r := range bucket {
		patterns = append(patterns, r.Pattern)
	}
	require.ElementsMatch(t, []string{"*.bak", "my-own-rule/"}, patterns, "*.zip is gone, my-own-rule/ untouched")
}

// TestApplyTemplateDedupesAgainstAnExistingRowInsteadOfStealingItsTag guards a subtler case: if the
// bucket already has a pattern (e.g. a manual one) that a template also wants, ApplyTemplate must not
// create a second row or re-tag the existing one -- so propagate later won't think it owns, and remove, a
// row the user typed by hand.
func TestApplyTemplateDedupesAgainstAnExistingRowInsteadOfStealingItsTag(t *testing.T) {
	s, _ := open(t)

	manual, _, err := s.Add(rules.Rule{Source: "/home", RepoID: "s3", Pattern: "*.zip"})
	require.NoError(t, err)

	_, _, err = s.Add(rules.Rule{RepoID: "s3", Pattern: "*.zip"}) // same pattern, as a Target template

	require.NoError(t, err)

	applied, err := s.ApplyTemplate(rules.TemplateTarget, "s3", "/home", "s3")
	require.NoError(t, err)
	require.Len(t, applied, 1)
	require.Equal(t, manual.ID, applied[0].ID, "dedup returns the existing row, not a new one")
	require.Empty(t, applied[0].TemplateLevel, "the existing manual row keeps its own (lack of) tag")

	require.Len(t, s.BucketRules("/home", "s3"), 1)

	// a later propagate must not think it owns this row and remove it
	_, err = s.ApplyTemplate(rules.TemplateTarget, "s3", "/home", "s3")
	require.NoError(t, err)
	require.Len(t, s.BucketRules("/home", "s3"), 1)
}

func TestGenerateRejectsAnIncompleteTarget(t *testing.T) {
	s, _ := open(t)

	_, err := s.Generate("/home", "")
	require.Error(t, err)

	_, err = s.Generate("", "s3")
	require.Error(t, err)
}

func TestGeneratedMarkerIsPersistedAndForgettable(t *testing.T) {
	s, dir := open(t)

	_, err := s.Generate("/home", "s3") // every template empty: the marker is the only trace
	require.NoError(t, err)

	reopened, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.True(t, reopened.IsGenerated("/home/", "s3"))
	require.False(t, reopened.IsGenerated("/home", "local"))

	require.NoError(t, reopened.ForgetGenerated("/home", "s3"))
	require.False(t, reopened.IsGenerated("/home", "s3"))
}

func TestRespectsUpstreamDefaultsTrue(t *testing.T) {
	s, dir := open(t)

	require.True(t, s.RespectsUpstream("/Users/me", ""))
	require.True(t, s.RespectsUpstream("/Users/me", "repo1"))

	require.NoError(t, s.SetRespectsUpstream("/Users/me", "", false))
	require.False(t, s.RespectsUpstream("/Users/me", ""))
	require.True(t, s.RespectsUpstream("/Users/me", "repo1"), "a Target bucket's own flag is independent of its Source's")

	reopened, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.False(t, reopened.RespectsUpstream("/Users/me", ""))
}

func TestRestoreFallsBackToTheCallersChosenBucketOrReturnsTheExistingRow(t *testing.T) {
	s, _ := open(t)

	r, _, err := s.Add(rules.Rule{Source: "/Users/me", RepoID: "repo1", Pattern: "/x"})
	require.NoError(t, err)

	_, ok, err := s.Remove(r.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, s.Rules())

	// the caller (the server package's restoreRule) decides the bucket; Store.Restore is mechanical --
	// here it's told to fall back to the Source bucket (repoID "") since the target no longer applies.
	restored, ok, err := s.Restore(r.ID, "/Users/me", "")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/Users/me", restored.Source)
	require.Empty(t, restored.RepoID)
	require.Empty(t, s.Removed())

	// restoring into a bucket that already has the same rule doesn't duplicate it
	other, _, err := s.Add(rules.Rule{Source: "/Users/me", Pattern: "/y"})
	require.NoError(t, err)
	_, ok, err = s.Remove(other.ID)
	require.NoError(t, err)
	require.True(t, ok)

	_, _, err = s.Add(rules.Rule{Source: "/Users/me", Pattern: "/y"})
	require.NoError(t, err)

	again, ok, err := s.Restore(other.ID, "/Users/me", "")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, s.BucketRules("/Users/me", ""), 2) // restored one, the pattern it collided with
	require.Equal(t, "/y", again.Pattern)
}

func TestNetRulesCombineBothSetsByPatternAndType(t *testing.T) {
	s, _ := open(t)

	for _, r := range []rules.Rule{
		{Pattern: "node_modules/"},
		{Pattern: ".Trash/"},
		{Source: "/Users/me", Pattern: "/Library/Caches"},
		{Source: "/Users/me", Pattern: "node_modules/"},
		{Source: "/Applications", Pattern: "/Foo.app"},
		// an Include with the same pattern text as an Exclude elsewhere must not collide with it
		{Source: "/Users/me", Pattern: ".Trash/", Type: rules.RuleInclude},
	} {
		_, _, err := s.Add(r)
		require.NoError(t, err)
	}

	net := s.Net("/Users/me/")
	require.Len(t, net, 4)

	from := map[string]string{}
	for _, n := range net {
		from[n.Pattern+"\x00"+string(n.Type)] = n.From
	}

	require.Equal(t, map[string]string{
		".Trash/\x00exclude":         "global",
		".Trash/\x00include":         "source",
		"/Library/Caches\x00exclude": "source",
		"node_modules/\x00exclude":   "both",
	}, from)

	require.Equal(t, []string{".Trash/", "/Foo.app", "node_modules/"}, s.NetPatterns("/Applications"))
	require.Equal(t, []string{".Trash/", "node_modules/"}, s.NetPatterns("/somewhere/else"))
	require.Equal(t, []string{".Trash/", "/Library/Caches", "node_modules/"}, s.SourcePatterns("/Users/me"))
}

func TestImportRunsOnceAndKeepsDatesUnknown(t *testing.T) {
	s, dir := open(t)
	require.False(t, s.Imported())

	n, err := s.Import([]string{"node_modules/", ".Trash/"}, map[string][]string{
		"/Users/me": {"/milo.db-wal", "node_modules/", "Library/Containers/com.docker.docker/Data/vms"},
	})
	require.NoError(t, err)
	require.Equal(t, 4, n) // node_modules/ in the source is the global rule
	require.True(t, s.Imported())

	for _, r := range s.Rules() {
		require.Equal(t, rules.AddedImport, r.AddedBy)
		require.Nil(t, r.AddedAt)
	}

	n, err = s.Import([]string{"more/"}, nil)
	require.NoError(t, err)
	require.Zero(t, n)

	reopened, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.True(t, reopened.Imported())
	require.Len(t, reopened.Rules(), 4)
}

func TestOpenReportsAFileThatCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), []byte("{not json"), 0o600))

	_, err := rules.Open(dir, time.Now)
	require.Error(t, err)
}

func TestSetHelpers(t *testing.T) {
	require.True(t, rules.SameSet([]string{"a", "b", "a"}, []string{"b", "a"}))
	require.False(t, rules.SameSet([]string{"a"}, []string{"a", "b"}))
	require.Equal(t, []string{"c"}, rules.Difference([]string{"a", "c", "b"}, []string{"a", "b", "d"}))
	require.Equal(t, []string{"a", "b"}, rules.Unique([]string{"b", "a", "b"}))
}

func TestMatcherFollowsHouseRules(t *testing.T) {
	type c struct {
		path  string
		isDir bool
		want  bool
	}

	for pattern, cases := range map[string][]c{
		"node_modules/": {
			{"node_modules", true, true},
			{"Projects/a/node_modules", true, true},
			{"node_modules", false, false}, // a file with that name
			{"Projects/node_modules.txt", false, false},
		},
		"Projects/**/build/": {
			{"Projects/a/build", true, true},
			{"Projects/a/b/build", true, true},
			{"Projects/build", true, true},
			{"Library/build", true, false},
			{"Other/Projects/a/build", true, true},
			{"Projects/a/rebuild", true, false},
			{"Projects/a/build", false, false},
		},
		"/Library/Caches": {
			{"Library/Caches", true, true},
			{"Other/Library/Caches", true, false},
		},
		"*.tmp": {
			{"a.tmp", false, true},
			{"x/y/b.tmp", false, true},
			{"a.tmp.bak", false, false},
		},
	} {
		m, err := rules.NewMatcher(pattern)
		require.NoError(t, err, pattern)

		for _, tc := range cases {
			require.Equal(t, tc.want, m.Match(tc.path, tc.isDir), "%s on %s (dir=%v)", pattern, tc.path, tc.isDir)
		}
	}

	_, err := rules.NewMatcher("")
	require.Error(t, err)
}

func TestToKopiaSyntax(t *testing.T) {
	for pattern, want := range map[string]string{
		"/Library/Caches/":   "/Library/Caches/",
		"node_modules/":      "node_modules/",
		"*.tmp":              "*.tmp",
		"Library/Caches/":    "**/Library/Caches/",
		"Projects/a/build":   "**/Projects/a/build",
		"Projects/**/build/": "**/Projects/**/build/",
	} {
		require.Equal(t, want, rules.ToKopiaSyntax(pattern), pattern)
	}

	require.Equal(t,
		[]string{"/Library/Caches/", "**/Library/FileProvider/"},
		rules.ToKopiaSyntaxAll([]string{"/Library/Caches/", "Library/FileProvider/"}),
	)
}

func TestToKopiaLinesPreservesOrderAndPrefixesIncludeNeverIgnore(t *testing.T) {
	lines := rules.ToKopiaLines([]rules.Rule{
		{Pattern: "node_modules/", Type: rules.RuleExclude},
		{Pattern: "Projects/a/keep", Type: rules.RuleInclude},
		{Pattern: "/should/not/appear", Type: rules.RuleIgnore},
		{Pattern: "/Library/Caches/", Type: rules.RuleExclude},
	})

	require.Equal(t, []string{"node_modules/", "!**/Projects/a/keep", "/Library/Caches/"}, lines)
}

func TestEscapeLiteralAndHasWildcard(t *testing.T) {
	name := "[Gmail].mbox"
	escaped := rules.EscapeLiteral(name)
	require.Equal(t, `\[Gmail].mbox`, escaped)
	require.False(t, rules.HasWildcard(escaped), "an escaped character isn't a wildcard")

	m, err := rules.NewMatcher("/" + escaped)
	require.NoError(t, err)
	require.True(t, m.Match(name, true), "the escaped pattern matches the literal name")
	require.False(t, m.Match("Xmail.mbox", true), "and nothing else, unlike the unescaped [Gmail] class would")

	require.True(t, rules.HasWildcard("*.tmp"))
	require.True(t, rules.HasWildcard(`a\[b]*c`), "the real, unescaped * still counts")
	require.False(t, rules.HasWildcard(`a\[b\]c`))

	require.Equal(t, "Library/Caches", rules.EscapeLiteral("Library/Caches"))
}

func TestStoreCoveringHandlesANameWithWildcardCharacters(t *testing.T) {
	s, _ := open(t)

	path := "Library/Mail/[Gmail].mbox/Quote.pdf"
	pattern := "/" + rules.EscapeLiteral(path)

	_, _, err := s.Add(rules.Rule{Source: "/Users/me", Pattern: pattern})
	require.NoError(t, err)

	got, _, exact, ok := s.Covering("/Users/me", "/Users/me/"+path, false)
	require.True(t, ok)
	require.True(t, exact, "an escaped literal pattern is still an exact match for its one object")
	require.Equal(t, pattern, got)
}

func TestToKopiaSyntaxClosesTheRealGap(t *testing.T) {
	m, err := rules.NewMatcher("Library/Caches/")
	require.NoError(t, err)

	require.True(t, m.Match("Library/Caches", true))
	require.True(t, m.Match("Library/Containers/com.example.app/Data/Library/Caches", true))
}

func TestStoreCoveringReportsExactVsBroad(t *testing.T) {
	s, _ := open(t)

	for _, r := range []rules.Rule{
		{Pattern: "node_modules/"},
		{Source: "/Users/me", Pattern: "/Config/settings.cache"},
		{Source: "/Users/me", Pattern: "/Library/Caches/"},
	} {
		_, _, err := s.Add(r)
		require.NoError(t, err)
	}

	_, _, _, ok := s.Covering("/Users/me", "/Users/me/Documents/a.txt", false)
	require.False(t, ok)

	pattern, ids, exact, ok := s.Covering("/Users/me", "/Users/me/Projects/x/node_modules", true)
	require.True(t, ok)
	require.Equal(t, "node_modules/", pattern)
	require.Len(t, ids, 1)
	require.False(t, exact)

	pattern, _, exact, ok = s.Covering("/Users/me", "/Users/me/Config/settings.cache", false)
	require.True(t, ok)
	require.Equal(t, "/Config/settings.cache", pattern)
	require.True(t, exact)

	_, _, _, ok = s.Covering("/Users/me", "/Users/me/Config/other.cache", false)
	require.False(t, ok)

	_, _, exact, ok = s.Covering("/Users/me", "/Users/me/Library/Caches", true)
	require.True(t, ok)
	require.True(t, exact)

	_, _, exact, ok = s.Covering("/Users/me", "/Users/me/Library/Caches/nested/thing", false)
	require.True(t, ok)
	require.False(t, exact)

	_, _, _, ok = s.Covering("/Users/me", "/Users/other/Library/Caches", true)
	require.False(t, ok)

	pattern, _, _, ok = s.CoveringEither("/Users/me", "/Users/me/Library/Caches")
	require.True(t, ok)
	require.Equal(t, "/Library/Caches/", pattern)
}

// TestMigrateOldFilesAppliesTheAnchoringFixOnceAndRemovesTheOldFiles covers the one-shot rewrite from this
// package's two predecessors: a pre-house-syntax exclusion-rules.json pattern that relied on Kopia's own
// "a slash in the middle also roots it" rule gets the same anchoring fix exclusion.go's own migrateAnchoring
// used to apply (gated on the old file's Version, so a deliberate any-depth pattern added after that
// migration already ran is left alone), and ignored-errors.json's rows keep their Kind/Expires intact.
func TestMigrateOldFilesAppliesTheAnchoringFixOnceAndRemovesTheOldFiles(t *testing.T) {
	dir := t.TempDir()

	exclusionsJSON := `{
		"version": 1,
		"rules": [
			{"id": "a1", "source": "", "pattern": "Library/Caches/", "addedBy": "import"},
			{"id": "a2", "source": "", "pattern": "/Already/Anchored/", "addedBy": "import"}
		]
	}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "exclusion-rules.json"), []byte(exclusionsJSON), 0o600))

	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	ignoredJSON, err := json.Marshal(map[string]any{
		"rules": []map[string]any{
			{"id": "i1", "source": "/Users/me", "pattern": "/flaky", "kind": "busy", "created": time.Now(), "expires": expires},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ignored-errors.json"), ignoredJSON, 0o600))

	s, err := rules.Open(dir, time.Now)
	require.NoError(t, err)

	byID := map[string]rules.Rule{}
	for _, r := range s.Rules() {
		byID[r.ID] = r
	}

	require.Equal(t, "/Library/Caches/", byID["a1"].Pattern, "was ambiguous, got an explicit leading slash")
	require.Equal(t, "/Already/Anchored/", byID["a2"].Pattern)
	require.Equal(t, rules.RuleExclude, byID["a1"].EffectiveType())

	require.Equal(t, rules.RuleIgnore, byID["i1"].EffectiveType())
	require.Equal(t, rules.ErrorBusy, byID["i1"].Kind)
	require.NotNil(t, byID["i1"].Expires)
	require.True(t, byID["i1"].Expires.Equal(expires))

	require.NoFileExists(t, filepath.Join(dir, "exclusion-rules.json"))
	require.NoFileExists(t, filepath.Join(dir, "ignored-errors.json"))
	require.FileExists(t, filepath.Join(dir, "rules.json"))
}

// TestMigrateOldFilesLeavesAnAnyDepthPatternAddedAfterTheMigration guards the bug the original anchoring
// migration's first version had: re-inspecting every pattern's shape instead of gating on the old file's
// own Version would catch a pattern that spells "any depth" the house way on purpose (no leading slash,
// added after the migration already ran) and anchor it by mistake.
func TestMigrateOldFilesLeavesAnAnyDepthPatternAddedAfterTheMigration(t *testing.T) {
	dir := t.TempDir()

	exclusionsJSON := `{
		"version": 2,
		"rules": [
			{"id": "b1", "source": "", "pattern": "DuetExpertCenter/streams/", "addedBy": "manual"}
		]
	}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "exclusion-rules.json"), []byte(exclusionsJSON), 0o600))

	s, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.Equal(t, "DuetExpertCenter/streams/", s.Rules()[0].Pattern)
}

func TestOverlapReportsLiteralReachBothWays(t *testing.T) {
	others := []rules.OverlapCandidate{
		{ID: "broad", Pattern: "/Lib/"},
		{ID: "unrelated", Pattern: "/Other/Thing"},
	}

	hiddenBy, hides := rules.Overlap("/Lib/Apps", others)
	require.Len(t, hiddenBy, 1)
	require.Equal(t, "broad", hiddenBy[0].ID)
	require.Empty(t, hides)

	hiddenBy, hides = rules.Overlap("node_modules/", []rules.OverlapCandidate{
		{ID: "literal", Pattern: "/Projects/a/node_modules/"},
	})
	require.Empty(t, hiddenBy)
	require.Len(t, hides, 1)
	require.Equal(t, "literal", hides[0].ID)
}

func TestOverlapSkipsWildcardOnTheCoveredSide(t *testing.T) {
	hiddenBy, hides := rules.Overlap("*.tmp", []rules.OverlapCandidate{{ID: "x", Pattern: "/Lib/"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)

	hiddenBy, hides = rules.Overlap("/Lib/", []rules.OverlapCandidate{{ID: "x", Pattern: "*.tmp"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)
}

func TestOverlapSkipsAnExactDuplicate(t *testing.T) {
	hiddenBy, hides := rules.Overlap("/Lib/Apps", []rules.OverlapCandidate{{ID: "same", Pattern: "/Lib/Apps"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)
}

func TestStoreEditRewritesThePatternInPlace(t *testing.T) {
	s, _ := open(t)

	r, _, err := s.Add(rules.Rule{Source: "/Users/me", Pattern: "/old"})
	require.NoError(t, err)

	other, _, err := s.Add(rules.Rule{Source: "/Users/me", Pattern: "/other"})
	require.NoError(t, err)

	edited, ok, err := s.Edit(r.ID, "/new", rules.RuleExclude, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/new", edited.Pattern)
	require.Equal(t, r.ID, edited.ID)
	require.Equal(t, r.AddedAt, edited.AddedAt)
	require.Equal(t, r.AddedBy, edited.AddedBy)

	// a pattern that collides with a different rule for the same source is refused, and nothing changes
	_, ok, err = s.Edit(r.ID, "/other", rules.RuleExclude, "", 0)
	require.Error(t, err)
	require.False(t, ok)

	byID := map[string]string{}
	for _, rr := range s.Rules() {
		byID[rr.ID] = rr.Pattern
	}
	require.Equal(t, "/new", byID[r.ID])
	require.Equal(t, "/other", byID[other.ID])

	// editing an unknown id reports not-found, not an error
	_, ok, err = s.Edit("missing", "/whatever", rules.RuleExclude, "", 0)
	require.NoError(t, err)
	require.False(t, ok)

	// changing Type is allowed -- Include and Exclude are reachable from the same Edit call
	asInclude, ok, err := s.Edit(other.ID, "/other", rules.RuleInclude, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, rules.RuleInclude, asInclude.EffectiveType())
}

func TestEditRejectsIgnoreOnATargetRow(t *testing.T) {
	s, _ := open(t)

	r, _, err := s.Add(rules.Rule{Source: "/Users/me", RepoID: "repo1", Pattern: "/x"})
	require.NoError(t, err)

	_, ok, err := s.Edit(r.ID, "/x", rules.RuleIgnore, "", 0)
	require.Error(t, err)
	require.False(t, ok)
}

func TestReconciledIsRemembered(t *testing.T) {
	s, dir := open(t)
	require.False(t, s.Reconciled())
	require.NoError(t, s.MarkReconciled())
	require.True(t, s.Reconciled())

	reopened, err := rules.Open(dir, time.Now)
	require.NoError(t, err)
	require.True(t, reopened.Reconciled())
}

func TestIgnoreHelpersFilterToIgnoreRowsAndRespectExpiry(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	s, err := rules.Open(t.TempDir(), func() time.Time { return now })
	require.NoError(t, err)

	_, _, err = s.Add(rules.Rule{Source: "/Users/me", Type: rules.RuleIgnore, Pattern: "/flaky", Kind: rules.ErrorBusy})
	require.NoError(t, err)

	require.True(t, s.Ignored("/Users/me", "/flaky", "resource busy"))
	require.False(t, s.Ignored("/Users/me", "/flaky", "permission denied"))
	require.False(t, s.Ignored("/Users/other", "/flaky", "resource busy"))

	covered, n := s.Covered("/Users/me", []rules.Failure{{Path: "/flaky", Error: "resource busy"}, {Path: "/other", Error: "boom"}})
	require.Equal(t, []bool{true, false}, covered)
	require.Equal(t, 1, n)
	require.Equal(t, 1, s.CountIgnored("/Users/me", []rules.Failure{{Path: "/flaky", Error: "resource busy"}}))

	ids, exact, ok := s.CoveringIgnore("/Users/me", "flaky", false)
	require.True(t, ok)
	require.True(t, exact, "an unescaped literal pattern is an exact match for this one object")
	require.Len(t, ids, 1)
}

func TestAppliedTemplatesAddDetachAndReapply(t *testing.T) {
	s, _ := open(t)

	_, _, err := s.Add(rules.Rule{Pattern: "*.tmp", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{Source: "/home", Pattern: "node_modules/", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	global := rules.TemplateRef{Level: rules.TemplateGlobal}
	source := rules.TemplateRef{Level: rules.TemplateSource, Key: "/home"}

	require.False(t, s.IsGenerated("/home", "s3"))

	added, err := s.AddTemplate(global, "/home/", "s3")
	require.NoError(t, err)
	require.Len(t, added, 1)

	_, err = s.AddTemplate(source, "/home", "s3")
	require.NoError(t, err)
	require.Equal(t, []rules.TemplateRef{global, source}, s.AppliedTemplates("/home", "s3"))

	// a manual rule on the pair survives a detach; the template's own rows go
	_, _, err = s.Add(rules.Rule{Source: "/home", RepoID: "s3", Pattern: "by-hand/", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	removed, err := s.DetachTemplate(global, "/home", "s3")
	require.NoError(t, err)
	require.Len(t, removed, 1)
	require.Equal(t, "*.tmp", removed[0].Pattern)
	require.Equal(t, []rules.TemplateRef{source}, s.AppliedTemplates("/home", "s3"))

	var patterns []string
	for _, r := range s.BucketRules("/home", "s3") {
		patterns = append(patterns, r.Pattern)
	}

	require.ElementsMatch(t, []string{"node_modules/", "by-hand/"}, patterns)

	// reapply works only for a template the pair uses
	_, err = s.ReapplyTemplate(global, "/home", "s3")
	require.Error(t, err)

	_, err = s.ReapplyTemplate(source, "/home", "s3")
	require.NoError(t, err)

	pairs := s.AppliedPairs()
	require.Len(t, pairs, 1)
	require.Equal(t, "/home", pairs[0].Source)

	// detaching the last template takes the pair out of every propagate
	_, err = s.DetachTemplate(source, "/home", "s3")
	require.NoError(t, err)
	require.False(t, s.IsGenerated("/home", "s3"))
	require.Empty(t, s.AppliedPairs())
}

func TestGeneratedPairsWithoutAnAppliedListUseAllThreeTemplates(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"),
		[]byte(`{"version":1,"rules":[],"generated":{"target:/home:s3":true}}`), 0o600))

	s, err := rules.Open(dir, time.Now)
	require.NoError(t, err)

	require.Equal(t, []rules.TemplateRef{
		{Level: rules.TemplateGlobal},
		{Level: rules.TemplateSource, Key: "/home"},
		{Level: rules.TemplateTarget, Key: "s3"},
	}, s.AppliedTemplates("/home", "s3"))

	pairs := s.AppliedPairs()
	require.Len(t, pairs, 1)
	require.Equal(t, "s3", pairs[0].RepoID)
}

func TestRemoveTemplateRulesAndValidateRef(t *testing.T) {
	s, _ := open(t)

	_, _, err := s.Add(rules.Rule{RepoID: "s3", Pattern: "*.log", Type: rules.RuleExclude, AddedBy: rules.AddedManual})
	require.NoError(t, err)

	ref := rules.TemplateRef{Level: rules.TemplateTarget, Key: "s3"}
	require.True(t, s.TemplateHasRules(ref))
	require.NoError(t, s.RemoveTemplateRules(ref))
	require.False(t, s.TemplateHasRules(ref))

	require.Error(t, rules.ValidateTemplateRef(rules.TemplateRef{Level: rules.TemplateSource}))
	require.Error(t, rules.ValidateTemplateRef(rules.TemplateRef{Level: rules.TemplateGlobal, Key: "x"}))
	require.Error(t, rules.ValidateTemplateRef(rules.TemplateRef{Level: "nope"}))
	require.NoError(t, rules.ValidateTemplateRef(rules.TemplateRef{Level: rules.TemplateGlobal}))
}

// TestApplyTemplateKeepsTheRowsTypedOnThePairOnTop guards the priority order of a source-on-target bucket:
// the last matching row wins, so what was typed on the pair itself must come after (outrank) what Target,
// Source and Global copied in -- even when it was typed before the templates were applied, and again after
// a later update from a template.
func TestApplyTemplateKeepsTheRowsTypedOnThePairOnTop(t *testing.T) {
	s, _ := open(t)

	_, _, err := s.Add(rules.Rule{Source: "/home", RepoID: "s3", Pattern: "mine/"}) // typed before any template
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{Pattern: "*.tmp"})
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{Source: "/home", Pattern: "Downloads/"})
	require.NoError(t, err)
	_, _, err = s.Add(rules.Rule{RepoID: "s3", Pattern: "*.zip"})
	require.NoError(t, err)

	_, err = s.Generate("/home", "s3")
	require.NoError(t, err)

	patterns := func() []string {
		var out []string
		for _, r := range s.BucketRules("/home", "s3") {
			out = append(out, r.Pattern)
		}

		return out
	}

	// weakest first: Global, Source, Target, then the pair's own row
	require.Equal(t, []string{"*.tmp", "Downloads/", "*.zip", "mine/"}, patterns())

	// typed afterwards: the newest of the pair's own rows is the strongest
	_, _, err = s.Add(rules.Rule{Source: "/home", RepoID: "s3", Pattern: "newer/"})
	require.NoError(t, err)
	_, err = s.ApplyTemplate(rules.TemplateGlobal, "", "/home", "s3")
	require.NoError(t, err)
	require.Equal(t, []string{"*.tmp", "Downloads/", "*.zip", "mine/", "newer/"}, patterns())
}

// TestOpenPutsExistingPairBucketsInPriorityOrderOnce guards the one-time fix for buckets saved before the
// rows typed on a pair were kept above the template copies: opening such a file settles them, and never again
// (so an arrow press that deliberately changes the order is not undone by a restart).
func TestOpenPutsExistingPairBucketsInPriorityOrderOnce(t *testing.T) {
	dir := t.TempDir()
	file := `{"version":1,"rules":[` +
		`{"id":"a","source":"/home","repoId":"s3","type":"exclude","pattern":"mine/","order":0},` +
		`{"id":"b","source":"/home","repoId":"s3","type":"exclude","pattern":"*.tmp","order":1,"templateLevel":"global"},` +
		`{"id":"c","source":"/home","repoId":"s3","type":"exclude","pattern":"*.zip","order":2,"templateLevel":"target","templateKey":"s3"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.json"), []byte(file), 0o600))

	s, err := rules.Open(dir, time.Now)
	require.NoError(t, err)

	var got []string
	for _, r := range s.BucketRules("/home", "s3") {
		got = append(got, r.Pattern)
	}

	require.Equal(t, []string{"*.tmp", "*.zip", "mine/"}, got)

	// a deliberate move survives the next open
	moved, err := s.Move("c", 1)
	require.NoError(t, err)
	require.True(t, moved)

	s2, err := rules.Open(dir, time.Now)
	require.NoError(t, err)

	got = nil
	for _, r := range s2.BucketRules("/home", "s3") {
		got = append(got, r.Pattern)
	}

	require.Equal(t, []string{"*.tmp", "mine/", "*.zip"}, got)
}
