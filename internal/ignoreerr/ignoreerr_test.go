package ignoreerr_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/exclusion"
	"github.com/kopia/kopia/internal/ignoreerr"
)

const (
	denied  = "unable to read directory: open /x: operation not permitted"
	vanish  = "open /x: no such file or directory"
	srcPath = "/Users/me"
)

func TestKindOf(t *testing.T) {
	require.Equal(t, ignoreerr.KindPermission, ignoreerr.KindOf(denied))
	require.Equal(t, ignoreerr.KindPermission, ignoreerr.KindOf("open: Permission denied"))
	require.Equal(t, ignoreerr.KindMissing, ignoreerr.KindOf(vanish))
	require.Equal(t, ignoreerr.KindBusy, ignoreerr.KindOf("resource busy"))
	require.Equal(t, ignoreerr.KindOther, ignoreerr.KindOf("input/output error"))
}

func TestRuleMatches(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)

	cases := []struct {
		name string
		r    ignoreerr.Rule
		src  string
		path string
		msg  string
		want bool
	}{
		{"exact file", ignoreerr.Rule{Pattern: "/Library/a"}, srcPath, "Library/a", denied, true},
		// gitignore syntax has no "file only, never a directory" distinction the old Scope: "file" did --
		// only trailing-slash-or-not, and a no-trailing-slash pattern matches a directory of that name too
		// (so its children count as covered, same as a real excluded directory would never be descended into).
		{"no trailing slash still covers a same-named directory's children", ignoreerr.Rule{Pattern: "/Library/a"}, srcPath, "Library/a/b", denied, true},
		{"folder covers itself", ignoreerr.Rule{Pattern: "/Library/a/"}, srcPath, "Library/a", denied, true},
		{"folder covers children", ignoreerr.Rule{Pattern: "/Library/a/"}, srcPath, "Library/a/b/c", denied, true},
		{"folder is not a name prefix", ignoreerr.Rule{Pattern: "/Library/a/"}, srcPath, "Library/ab", denied, false},
		{"no leading slash is any depth", ignoreerr.Rule{Pattern: "a/"}, srcPath, "Library/a/b", denied, true},
		{"other source", ignoreerr.Rule{Source: "/Applications", Pattern: "a/"}, srcPath, "a", denied, false},
		{"same source", ignoreerr.Rule{Source: srcPath, Pattern: "/a/"}, srcPath + "/", "a", denied, true},
		{"any source", ignoreerr.Rule{Pattern: "/a/"}, "/Applications", "a", denied, true},
		{"kind matches", ignoreerr.Rule{Pattern: "/a/", Kind: "permission"}, srcPath, "a/b", denied, true},
		{"kind differs", ignoreerr.Rule{Pattern: "/a/", Kind: "permission"}, srcPath, "a/b", vanish, false},
		{"whole source by kind", ignoreerr.Rule{Pattern: "*", Kind: "missing"}, srcPath, "anything", vanish, true},
		{"expired", ignoreerr.Rule{Pattern: "/a/", Expires: &past}, srcPath, "a", denied, false},
		{"not yet expired", ignoreerr.Rule{Pattern: "/a/", Expires: &future}, srcPath, "a", denied, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, c.r.Matches(c.src, c.path, c.msg, now))
		})
	}
}

func TestRuleCoversIsKindAgnosticAndReportsExactness(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

	// Covers reaches an object even though its rule only ever hides one kind of error -- a rule applies by
	// name/path, and Kind only matters once a real error of that kind actually happens (see Matches).
	kinded := ignoreerr.Rule{Pattern: "/a/", Kind: "permission"}
	exact, ok := kinded.Covers(srcPath, "a", now, true)
	require.True(t, ok)
	require.True(t, exact)

	// a broad, unanchored pattern covers a descendant but isn't that object's own rule
	broad := ignoreerr.Rule{Pattern: "a/"}
	exact, ok = broad.Covers(srcPath, "x/y/a", now, true)
	require.True(t, ok)
	require.False(t, exact)

	// a folder rule is exact for the folder itself, not for a child inside it
	folder := ignoreerr.Rule{Pattern: "/Library/Caches/"}
	exact, ok = folder.Covers(srcPath, "Library/Caches", now, true)
	require.True(t, ok)
	require.True(t, exact)

	exact, ok = folder.Covers(srcPath, "Library/Caches/nested", now, false)
	require.True(t, ok)
	require.False(t, exact)

	// nothing covers an unrelated path
	_, ok = folder.Covers(srcPath, "Library/Other", now, true)
	require.False(t, ok)

	// a real name with gitignore-special characters ([Gmail].mbox, a real macOS Mail folder) stays an exact
	// match once its own pattern escapes them -- the literal brackets don't get read as wildcard syntax
	bracketed := "Library/Mail/[Gmail].mbox/Quote.pdf"
	rule := ignoreerr.Rule{Pattern: "/" + exclusion.EscapeLiteral(bracketed)}
	exact, ok = rule.Covers(srcPath, bracketed, now, false)
	require.True(t, ok)
	require.True(t, exact)

	// an expired rule covers nothing
	past := now.Add(-time.Hour)
	expired := ignoreerr.Rule{Pattern: "/a/", Expires: &past}
	_, ok = expired.Covers(srcPath, "a", now, true)
	require.False(t, ok)
}

func TestValidate(t *testing.T) {
	for _, r := range []ignoreerr.Rule{
		{},                        // no pattern
		{Pattern: "a", Kind: "x"}, // unknown kind
		{Pattern: "# comment"},    // invalid pattern
	} {
		require.Error(t, r.Validate(), "%+v", r)
	}

	ok := ignoreerr.Rule{Source: "/Users/me/", Pattern: " /Library/a/ "}
	require.NoError(t, ok.Validate())
	require.Equal(t, "/Library/a/", ok.Pattern)
	require.Equal(t, "/Users/me", ok.Source)
}

func TestStore(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	file := filepath.Join(t.TempDir(), "ignored-errors.json")

	s, err := ignoreerr.Open(file, func() time.Time { return now })
	require.NoError(t, err)
	require.Empty(t, s.Rules())
	require.False(t, s.Ignored(srcPath, "Library/a", denied))

	r, err := s.Add(ignoreerr.Rule{Source: srcPath, Pattern: "/Library/a/", Kind: "permission"})
	require.NoError(t, err)
	require.NotEmpty(t, r.ID)
	require.Equal(t, now, r.Created)

	again, err := s.Add(ignoreerr.Rule{Source: srcPath, Pattern: "/Library/a/", Kind: "permission"})
	require.NoError(t, err)
	require.Equal(t, r.ID, again.ID)
	require.Len(t, s.Rules(), 1)

	require.True(t, s.Ignored(srcPath, "Library/a/b", denied))
	require.Equal(t, 1, s.CountIgnored(srcPath, []ignoreerr.Failure{{Path: "Library/a/b", Error: denied}, {Path: "Library/z", Error: denied}}))

	ids, exact, ok := s.Covering(srcPath, "Library/a", true)
	require.True(t, ok)
	require.True(t, exact)
	require.Equal(t, []string{r.ID}, ids)

	_, _, ok = s.Covering(srcPath, "Library/z", true)
	require.False(t, ok)

	// rules survive a restart
	s2, err := ignoreerr.Open(file, func() time.Time { return now })
	require.NoError(t, err)
	require.Equal(t, s.Rules(), s2.Rules())

	removed, err := s2.Remove(r.ID)
	require.NoError(t, err)
	require.True(t, removed)
	require.False(t, s2.Ignored(srcPath, "Library/a/b", denied))

	removed, err = s2.Remove(r.ID)
	require.NoError(t, err)
	require.False(t, removed)
}

func TestStoreEditRewritesTheRuleInPlace(t *testing.T) {
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	file := filepath.Join(t.TempDir(), "ignored-errors.json")

	s, err := ignoreerr.Open(file, func() time.Time { return now })
	require.NoError(t, err)

	r, err := s.Add(ignoreerr.Rule{Source: srcPath, Pattern: "/Library/a/", Kind: "permission"})
	require.NoError(t, err)

	other, err := s.Add(ignoreerr.Rule{Source: srcPath, Pattern: "/Library/b/", Kind: "missing"})
	require.NoError(t, err)

	edited, ok, err := s.Edit(r.ID, "/Library/c/", "busy", 30)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "/Library/c/", edited.Pattern)
	require.Equal(t, "busy", edited.Kind)
	require.NotNil(t, edited.Expires)
	require.Equal(t, now.Add(30*24*time.Hour), *edited.Expires)
	require.Equal(t, r.ID, edited.ID)
	require.Equal(t, r.Created, edited.Created)

	// clearing the expiry (0 days) makes it permanent again
	edited, ok, err = s.Edit(r.ID, "/Library/c/", "busy", 0)
	require.NoError(t, err)
	require.True(t, ok)
	require.Nil(t, edited.Expires)

	// a pattern+kind that collides with a different rule for the same source is refused
	_, ok, err = s.Edit(r.ID, "/Library/b/", "missing", 0)
	require.Error(t, err)
	require.False(t, ok)

	byID := map[string]ignoreerr.Rule{}
	for _, rr := range s.Rules() {
		byID[rr.ID] = rr
	}
	require.Equal(t, "/Library/c/", byID[r.ID].Pattern)
	require.Equal(t, "/Library/b/", byID[other.ID].Pattern)

	_, ok, err = s.Edit("missing", "/whatever", "", 0)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestOpenMigratesPathAndScopeOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ignored-errors.json")
	require.NoError(t, os.WriteFile(file, []byte(`{
		"rules": [
			{"id": "f1", "source": "/Users/me", "path": "Library/a", "scope": "file", "kind": "permission"},
			{"id": "f2", "source": "/Users/me", "path": "Library/b", "scope": "folder"},
			{"id": "f3", "source": "/Users/me", "path": "", "scope": "folder", "kind": "missing"}
		]
	}`), 0o600))

	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

	s, err := ignoreerr.Open(file, func() time.Time { return now })
	require.NoError(t, err)

	byID := map[string]ignoreerr.Rule{}
	for _, r := range s.Rules() {
		byID[r.ID] = r
	}

	require.Equal(t, "/Library/a", byID["f1"].Pattern)
	require.Equal(t, "permission", byID["f1"].Kind)
	require.Equal(t, "/Library/b/", byID["f2"].Pattern)
	require.Equal(t, "*", byID["f3"].Pattern)
	require.Equal(t, "missing", byID["f3"].Kind)

	// the migrated rules still match the way the old Path+Scope ones did (a plain pattern has no "never a
	// directory" distinct from Scope: "file" -- see TestRuleMatches)
	require.True(t, byID["f1"].Matches("/Users/me", "Library/a", denied, now))
	require.True(t, byID["f2"].Matches("/Users/me", "Library/b/child", denied, now))
	require.True(t, byID["f3"].Matches("/Users/me", "anything/at/all", vanish, now))

	reopened, err := ignoreerr.Open(file, func() time.Time { return now })
	require.NoError(t, err)
	require.Equal(t, s.Rules(), reopened.Rules()) // idempotent
}

func TestNilStoreIgnoresNothing(t *testing.T) {
	var s *ignoreerr.Store

	require.False(t, s.Ignored(srcPath, "a", denied))
	require.Zero(t, s.CountIgnored(srcPath, []ignoreerr.Failure{{Path: "a"}}))
	require.Empty(t, s.Rules())

	_, _, ok := s.Covering(srcPath, "a", false)
	require.False(t, ok)
}
