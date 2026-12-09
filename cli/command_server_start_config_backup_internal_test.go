package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func openConfigBackupTestStore(t *testing.T) *taskstore.Store {
	t.Helper()

	dir := t.TempDir()
	s, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() }) //nolint:errcheck

	return s
}

// This exercises exactly the failure mode from the real incident: a repo's local config file is lost
// outside our own control (there, a stray disconnect/remove API call hit the real "default" repo instead
// of a throwaway one) and must be regenerated from the registry's own backup copy, with no file ever
// shared or cycled between repos.
func TestRestoreConfigFileIfMissing_RestoresFromBackup(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configFile := filepath.Join(dir, "subdir", "repository.config")
	entry := taskstore.RegisteredRepo{ID: "default", ConfigFile: configFile, ConfigData: []byte(`{"hello":"world"}`)}

	_, err := os.Stat(configFile)
	require.True(t, os.IsNotExist(err), "precondition: file must not exist yet")

	restoreConfigFileIfMissing(context.Background(), entry)

	got, err := os.ReadFile(configFile)
	require.NoError(t, err)
	require.Equal(t, entry.ConfigData, got)
}

func TestRestoreConfigFileIfMissing_NoOpWhenFileAlreadyExists(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configFile := filepath.Join(dir, "repository.config")
	require.NoError(t, os.WriteFile(configFile, []byte("the real current content"), 0o600))

	entry := taskstore.RegisteredRepo{ID: "default", ConfigFile: configFile, ConfigData: []byte("a stale backup that must not overwrite it")}

	restoreConfigFileIfMissing(context.Background(), entry)

	got, err := os.ReadFile(configFile)
	require.NoError(t, err)
	require.Equal(t, "the real current content", string(got), "an existing file must never be overwritten by the backup")
}

func TestRestoreConfigFileIfMissing_NoOpWhenNoBackupYet(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configFile := filepath.Join(dir, "repository.config")
	entry := taskstore.RegisteredRepo{ID: "default", ConfigFile: configFile} // ConfigData nil: never connected yet

	restoreConfigFileIfMissing(context.Background(), entry)

	_, err := os.Stat(configFile)
	require.True(t, os.IsNotExist(err), "nothing to restore from, so nothing should be created")
}

func TestRefreshRepoConfigBackup_UpdatesRegistry(t *testing.T) {
	t.Parallel()

	s := openConfigBackupTestStore(t)

	dir := t.TempDir()
	configFile := filepath.Join(dir, "repository.config")
	require.NoError(t, os.WriteFile(configFile, []byte("content v1"), 0o600))
	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "default", DisplayName: "Default", ConfigFile: configFile}))

	refreshRepoConfigBackup(context.Background(), s, taskstore.RegisteredRepo{ID: "default", ConfigFile: configFile})

	r, ok, err := s.GetRepo("default")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte("content v1"), r.ConfigData)

	// A later refresh (kopia's own periodic format-blob cache rewrite) must not leave the backup stale.
	require.NoError(t, os.WriteFile(configFile, []byte("content v2, rewritten in place"), 0o600))
	refreshRepoConfigBackup(context.Background(), s, taskstore.RegisteredRepo{ID: "default", ConfigFile: configFile})

	r, ok, err = s.GetRepo("default")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte("content v2, rewritten in place"), r.ConfigData)
}
