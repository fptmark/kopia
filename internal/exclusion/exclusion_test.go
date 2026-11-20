package exclusion_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/exclusion"
)

func open(t *testing.T) (*exclusion.Store, string) {
	t.Helper()

	file := filepath.Join(t.TempDir(), "exclusion-rules.json")
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

	s, err := exclusion.Open(file, func() time.Time { return now })
	require.NoError(t, err)

	return s, file
}

func TestAddValidatesDedupesAndDates(t *testing.T) {
	s, _ := open(t)

	r, added, err := s.Add(exclusion.Rule{Pattern: "  node_modules/ "})
	require.NoError(t, err)
	require.True(t, added)
	require.Equal(t, "node_modules/", r.Pattern)
	require.Equal(t, exclusion.AddedManual, r.AddedBy)
	require.NotNil(t, r.AddedAt)
	require.True(t, r.Global())
	require.Len(t, r.ID, 12)

	again, added, err := s.Add(exclusion.Rule{Pattern: "node_modules/"})
	require.NoError(t, err)
	require.False(t, added)
	require.Equal(t, r.ID, again.ID)

	// the same pattern for a source is a different rule
	_, added, err = s.Add(exclusion.Rule{Source: "/Users/me/", Pattern: "node_modules/"})
	require.NoError(t, err)
	require.True(t, added)
	require.Len(t, s.Rules(), 2)
	require.Equal(t, "/Users/me", s.Rules()[1].Source)

	for _, bad := range []string{"", "   ", "a\nb", "# comment", "!keep"} {
		_, _, err := s.Add(exclusion.Rule{Pattern: bad})
		require.Error(t, err, bad)
	}
}

func TestRulesSurviveReopeningAndRemovalIsKept(t *testing.T) {
	s, file := open(t)

	r, _, err := s.Add(exclusion.Rule{Pattern: ".Trash/", AddedBy: exclusion.AddedCompare})
	require.NoError(t, err)

	reopened, err := exclusion.Open(file, time.Now)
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

	again, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.Len(t, again.Removed(), 1)
}

func TestNetRulesCombineBothSets(t *testing.T) {
	s, _ := open(t)

	for _, r := range []exclusion.Rule{
		{Pattern: "node_modules/"},
		{Pattern: ".Trash/"},
		{Source: "/Users/me", Pattern: "/Library/Caches"},
		{Source: "/Users/me", Pattern: "node_modules/"},
		{Source: "/Applications", Pattern: "/Foo.app"},
	} {
		_, _, err := s.Add(r)
		require.NoError(t, err)
	}

	net := s.Net("/Users/me/")
	require.Len(t, net, 3)

	from := map[string]string{}
	for _, n := range net {
		from[n.Pattern] = n.From
	}

	require.Equal(t, map[string]string{".Trash/": "global", "/Library/Caches": "source", "node_modules/": "both"}, from)
	require.Equal(t, []string{".Trash/", "/Foo.app", "node_modules/"}, s.NetPatterns("/Applications"))
	require.Equal(t, []string{".Trash/", "node_modules/"}, s.NetPatterns("/somewhere/else"))
	require.Equal(t, []string{"/Library/Caches", "node_modules/"}, s.SourcePatterns("/Users/me"))
}

func TestImportRunsOnceAndKeepsDatesUnknown(t *testing.T) {
	s, file := open(t)
	require.False(t, s.Imported())

	n, err := s.Import([]string{"node_modules/", ".Trash/"}, map[string][]string{
		"/Users/me": {"/milo.db-wal", "node_modules/", "Library/Containers/com.docker.docker/Data/vms"},
	})
	require.NoError(t, err)
	require.Equal(t, 4, n) // node_modules/ in the source is the global rule
	require.True(t, s.Imported())

	for _, r := range s.Rules() {
		require.Equal(t, exclusion.AddedImport, r.AddedBy)
		require.Nil(t, r.AddedAt)
	}

	n, err = s.Import([]string{"more/"}, nil)
	require.NoError(t, err)
	require.Zero(t, n)

	reopened, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.True(t, reopened.Imported())
	require.Len(t, reopened.Rules(), 4)
}

func TestOpenReportsAFileThatCannotBeRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "r.json")
	require.NoError(t, os.WriteFile(file, []byte("{not json"), 0o600))

	_, err := exclusion.Open(file, time.Now)
	require.Error(t, err)
}

func TestSetHelpers(t *testing.T) {
	require.True(t, exclusion.SameSet([]string{"a", "b", "a"}, []string{"b", "a"}))
	require.False(t, exclusion.SameSet([]string{"a"}, []string{"a", "b"}))
	require.Equal(t, []string{"c"}, exclusion.Difference([]string{"a", "c", "b"}, []string{"a", "b", "d"}))
	require.Equal(t, []string{"a", "b"}, exclusion.Unique([]string{"b", "a", "b"}))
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
		// no leading slash: the house rule is "any depth", even though the pattern already has an
		// internal slash (and its own **) -- Other/Projects/a/build matches too, unlike raw gitignore's
		// own "a slash in the middle also roots it" rule, which ToKopiaSyntax exists to route around.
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
		m, err := exclusion.NewMatcher(pattern)
		require.NoError(t, err, pattern)

		for _, tc := range cases {
			require.Equal(t, tc.want, m.Match(tc.path, tc.isDir), "%s on %s (dir=%v)", pattern, tc.path, tc.isDir)
		}
	}

	_, err := exclusion.NewMatcher("")
	require.Error(t, err)
}

func TestToKopiaSyntax(t *testing.T) {
	for pattern, want := range map[string]string{
		"/Library/Caches/":   "/Library/Caches/",   // leading slash: already anchored, unchanged
		"node_modules/":      "node_modules/",      // no slash at all: already any-depth, unchanged
		"*.tmp":              "*.tmp",              // no slash at all: unchanged
		"Library/Caches/":    "**/Library/Caches/", // internal slash, no leading one: house says any-depth
		"Projects/a/build":   "**/Projects/a/build",
		"Projects/**/build/": "**/Projects/**/build/", // the pattern's own ** doesn't change the rule
	} {
		require.Equal(t, want, exclusion.ToKopiaSyntax(pattern), pattern)
	}

	require.Equal(t,
		[]string{"/Library/Caches/", "**/Library/FileProvider/"},
		exclusion.ToKopiaSyntaxAll([]string{"/Library/Caches/", "Library/FileProvider/"}),
	)
}

func TestEscapeLiteralAndHasWildcard(t *testing.T) {
	// a real name with gitignore-special characters: escaping it must make it match only that literal name,
	// not whatever the unescaped characters would mean as wildcards ([Gmail] as a one-of-G-m-a-i-l class).
	// ']' needs no escaping of its own: it's only special as the close of an unescaped '[' sequence, and
	// escaping '[' already keeps the tokenizer from ever starting one.
	name := "[Gmail].mbox"
	escaped := exclusion.EscapeLiteral(name)
	require.Equal(t, `\[Gmail].mbox`, escaped)
	require.False(t, exclusion.HasWildcard(escaped), "an escaped character isn't a wildcard")

	m, err := exclusion.NewMatcher("/" + escaped)
	require.NoError(t, err)
	require.True(t, m.Match(name, true), "the escaped pattern matches the literal name")
	require.False(t, m.Match("Xmail.mbox", true), "and nothing else, unlike the unescaped [Gmail] class would")

	// a real, unescaped wildcard pattern is still reported as one
	require.True(t, exclusion.HasWildcard("*.tmp"))
	require.True(t, exclusion.HasWildcard(`a\[b]*c`), "the real, unescaped * still counts")
	require.False(t, exclusion.HasWildcard(`a\[b\]c`))

	// a path with no special characters passes through unchanged
	require.Equal(t, "Library/Caches", exclusion.EscapeLiteral("Library/Caches"))
}

func TestStoreCoveringHandlesANameWithWildcardCharacters(t *testing.T) {
	s, _ := open(t)

	path := "Library/Mail/[Gmail].mbox/Quote.pdf"
	pattern := "/" + exclusion.EscapeLiteral(path)

	_, _, err := s.Add(exclusion.Rule{Source: "/Users/me", Pattern: pattern})
	require.NoError(t, err)

	got, _, exact, ok := s.Covering("/Users/me", "/Users/me/"+path, false)
	require.True(t, ok)
	require.True(t, exact, "an escaped literal pattern is still an exact match for its one object")
	require.Equal(t, pattern, got)
}

// TestToKopiaSyntaxClosesTheRealGap confirms, end to end through NewMatcher, the exact case the live
// exclusion-rules.json data motivated this shim for: a Library/Caches/-shaped pattern now reaches a nested
// per-app sandbox container's own Library/Caches, which raw wcmatch's own mid-slash-roots-it rule would
// otherwise silently miss.
func TestToKopiaSyntaxClosesTheRealGap(t *testing.T) {
	m, err := exclusion.NewMatcher("Library/Caches/")
	require.NoError(t, err)

	require.True(t, m.Match("Library/Caches", true))
	require.True(t, m.Match("Library/Containers/com.example.app/Data/Library/Caches", true))
}

func TestStoreCoveringReportsExactVsBroad(t *testing.T) {
	s, _ := open(t)

	for _, r := range []exclusion.Rule{
		{Pattern: "node_modules/"},                               // global, broad (any depth)
		{Source: "/Users/me", Pattern: "/Config/settings.cache"}, // source, exact literal file
		{Source: "/Users/me", Pattern: "/Library/Caches/"},       // source, exact literal folder
	} {
		_, _, err := s.Add(r)
		require.NoError(t, err)
	}

	// an object with no covering rule at all
	_, _, _, ok := s.Covering("/Users/me", "/Users/me/Documents/a.txt", false)
	require.False(t, ok)

	// a broad global pattern reaches a descendant, but isn't that object's own rule
	pattern, ids, exact, ok := s.Covering("/Users/me", "/Users/me/Projects/x/node_modules", true)
	require.True(t, ok)
	require.Equal(t, "node_modules/", pattern)
	require.Len(t, ids, 1)
	require.False(t, exact)

	// the literal file rule is an exact match for that one object, and nothing else
	pattern, _, exact, ok = s.Covering("/Users/me", "/Users/me/Config/settings.cache", false)
	require.True(t, ok)
	require.Equal(t, "/Config/settings.cache", pattern)
	require.True(t, exact)

	_, _, _, ok = s.Covering("/Users/me", "/Users/me/Config/other.cache", false)
	require.False(t, ok)

	// the folder rule is exact for the folder itself, but not for a child inside it (even though, in
	// practice, Kopia would never walk into an already-excluded folder to find that child at all)
	_, _, exact, ok = s.Covering("/Users/me", "/Users/me/Library/Caches", true)
	require.True(t, ok)
	require.True(t, exact)

	_, _, exact, ok = s.Covering("/Users/me", "/Users/me/Library/Caches/nested/thing", false)
	require.True(t, ok)
	require.False(t, exact)

	// a path outside the source entirely is never covered
	_, _, _, ok = s.Covering("/Users/me", "/Users/other/Library/Caches", true)
	require.False(t, ok)

	// CoveringEither finds the folder's file-scope coverage without knowing it's a directory
	pattern, _, _, ok = s.CoveringEither("/Users/me", "/Users/me/Library/Caches")
	require.True(t, ok)
	require.Equal(t, "/Library/Caches/", pattern)
}

func TestOpenMigratesAnchoringOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "exclusion-rules.json")
	require.NoError(t, os.WriteFile(file, []byte(`{
		"version": 1,
		"rules": [
			{"id": "a1", "source": "", "pattern": "Library/Caches/", "addedBy": "import"},
			{"id": "a2", "source": "", "pattern": "node_modules/", "addedBy": "import"},
			{"id": "a3", "source": "", "pattern": "/Already/Anchored/", "addedBy": "import"}
		]
	}`), 0o600))

	s, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)

	byID := map[string]string{}
	for _, r := range s.Rules() {
		byID[r.ID] = r.Pattern
	}

	require.Equal(t, "/Library/Caches/", byID["a1"]) // was ambiguous, got an explicit leading slash
	require.Equal(t, "node_modules/", byID["a2"])    // already any-depth, untouched
	require.Equal(t, "/Already/Anchored/", byID["a3"])

	// the migrated pattern still matches only the rooted folder, not a nested one of the same name -- the
	// same real-world behavior "Library/Caches/" had before this shim existed (wcmatch's own mid-slash rule
	// already treated it as rooted; the migration just spells that out with an explicit leading slash)
	m, err := exclusion.NewMatcher(byID["a1"])
	require.NoError(t, err)
	require.True(t, m.Match("Library/Caches", true))
	require.False(t, m.Match("Containers/x/Library/Caches", true))

	reopened, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.Equal(t, s.Rules(), reopened.Rules()) // idempotent: a second open changes nothing further
}

// TestOpenLeavesAnAnyDepthPatternAddedAfterTheMigration guards the bug the migration's first version had: it
// re-inspected every pattern's shape on every Open instead of running once, so a pattern someone typed after
// the house syntax already existed -- spelling "any depth" the new way, with no leading slash, on purpose --
// looked exactly like the old ambiguous shape migrateAnchoring exists to fix, and got silently anchored on
// the very next restart.
func TestOpenLeavesAnAnyDepthPatternAddedAfterTheMigration(t *testing.T) {
	file := filepath.Join(t.TempDir(), "exclusion-rules.json")
	require.NoError(t, os.WriteFile(file, []byte(`{
		"version": 2,
		"rules": [
			{"id": "b1", "source": "", "pattern": "DuetExpertCenter/streams/", "addedBy": "manual"}
		]
	}`), 0o600))

	s, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.Equal(t, "DuetExpertCenter/streams/", s.Rules()[0].Pattern)

	reopened, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.Equal(t, "DuetExpertCenter/streams/", reopened.Rules()[0].Pattern)
}

func TestOverlapReportsLiteralReachBothWays(t *testing.T) {
	others := []exclusion.OverlapCandidate{
		{ID: "broad", Pattern: "/Lib/"},
		{ID: "unrelated", Pattern: "/Other/Thing"},
	}

	// /Lib already reaches /Lib/Apps -- adding /Lib/Apps would do nothing new
	hiddenBy, hides := exclusion.Overlap("/Lib/Apps", others)
	require.Len(t, hiddenBy, 1)
	require.Equal(t, "broad", hiddenBy[0].ID)
	require.Empty(t, hides)

	// a wildcard candidate can still be the covering side: "node_modules/" reaches the literal rule below
	hiddenBy, hides = exclusion.Overlap("node_modules/", []exclusion.OverlapCandidate{
		{ID: "literal", Pattern: "/Projects/a/node_modules/"},
	})
	require.Empty(t, hiddenBy)
	require.Len(t, hides, 1)
	require.Equal(t, "literal", hides[0].ID)
}

func TestOverlapSkipsWildcardOnTheCoveredSide(t *testing.T) {
	// neither direction can be tested when the covered side has a wildcard -- it names no one object
	hiddenBy, hides := exclusion.Overlap("*.tmp", []exclusion.OverlapCandidate{{ID: "x", Pattern: "/Lib/"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)

	hiddenBy, hides = exclusion.Overlap("/Lib/", []exclusion.OverlapCandidate{{ID: "x", Pattern: "*.tmp"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)
}

func TestOverlapSkipsAnExactDuplicate(t *testing.T) {
	hiddenBy, hides := exclusion.Overlap("/Lib/Apps", []exclusion.OverlapCandidate{{ID: "same", Pattern: "/Lib/Apps"}})
	require.Empty(t, hiddenBy)
	require.Empty(t, hides)
}

func TestStoreEditRewritesThePatternInPlace(t *testing.T) {
	s, _ := open(t)

	r, _, err := s.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/old"})
	require.NoError(t, err)

	other, _, err := s.Add(exclusion.Rule{Source: "/Users/me", Pattern: "/other"})
	require.NoError(t, err)

	edited, ok, err := s.Edit(r.ID, "/new")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/new", edited.Pattern)
	require.Equal(t, r.ID, edited.ID)
	require.Equal(t, r.AddedAt, edited.AddedAt)
	require.Equal(t, r.AddedBy, edited.AddedBy)

	// a pattern that collides with a different rule for the same source is refused, and nothing changes
	_, ok, err = s.Edit(r.ID, "/other")
	require.Error(t, err)
	require.False(t, ok)

	byID := map[string]string{}
	for _, rr := range s.Rules() {
		byID[rr.ID] = rr.Pattern
	}
	require.Equal(t, "/new", byID[r.ID])
	require.Equal(t, "/other", byID[other.ID])

	// editing an unknown id reports not-found, not an error
	_, ok, err = s.Edit("missing", "/whatever")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestReconciledIsRemembered(t *testing.T) {
	s, file := open(t)
	require.False(t, s.Reconciled())
	require.NoError(t, s.MarkReconciled())
	require.True(t, s.Reconciled())

	reopened, err := exclusion.Open(file, time.Now)
	require.NoError(t, err)
	require.True(t, reopened.Reconciled())
}
