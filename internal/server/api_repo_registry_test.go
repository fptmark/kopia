package server

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

// TestConfigFileForIsScopedPerRepo is the regression test for a real bug found reviewing the multi-repo
// design against the shipped scheduler: Server.disconnect used to always use s.options.ConfigFile
// regardless of which id it was tearing down, so a second repo's disconnect would call repo.Disconnect and
// DeletePassword against the FIRST repo's config file instead of its own.
func TestConfigFileForIsScopedPerRepo(t *testing.T) {
	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))
	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "second", DisplayName: "Second", ConfigFile: "/b/repository.config"}))

	s := &Server{options: Options{LocalDB: db, ConfigFile: "/a/repository.config"}}

	require.Equal(t, "/a/repository.config", s.configFileFor("default"))
	require.Equal(t, "/b/repository.config", s.configFileFor("second"), "a second repo's own config file, not the first's")
}

// TestConfigFileForHasNoFallback confirms an id the registry does not know, or no registry at all, resolves to
// nothing: there is no default config file to fall back to.
func TestConfigFileForHasNoFallback(t *testing.T) {
	s := &Server{options: Options{ConfigFile: "/a/repository.config"}}

	require.Empty(t, s.configFileFor("default"))
	require.Empty(t, s.configFileFor("anything"), "no registry to consult")

	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: "/a/repository.config"}))

	s = &Server{options: Options{LocalDB: db, ConfigFile: "/a/repository.config"}}

	require.Empty(t, s.configFileFor("never-registered"))
}
