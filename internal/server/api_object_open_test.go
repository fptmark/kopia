package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/repo/object"
)

func TestAFileTakenOutOfASnapshotStaysInItsOwnFolder(t *testing.T) {
	oid, err := object.ParseID("abcdef0123456789abcdef0123456789")
	require.NoError(t, err)

	dir := t.TempDir()

	for name, want := range map[string]string{
		"report.pdf":             "report.pdf",
		"../../etc/passwd":       "passwd",
		`..\..\Windows\evil.txt`: "evil.txt",
		"/abs/olute/name.txt":    "name.txt",
		"":                       oid.String(),
		"..":                     oid.String(),
	} {
		path, err := extractForOpening(dir, oid, name, strings.NewReader("data"))
		require.NoError(t, err, name)
		require.Equal(t, filepath.Join(dir, oid.String(), want), path, name)

		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "data", string(got))

		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Zero(t, info.Mode()&0o111, "never executable")
	}
}

func TestProgramsAreShownButNotStarted(t *testing.T) {
	for _, n := range []string{"a.command", "A.EXE", "x.sh", "Thing.app"} {
		require.True(t, notOpenedDirectly[strings.ToLower(filepath.Ext(n))], n)
	}

	require.False(t, notOpenedDirectly[".pdf"])
}
