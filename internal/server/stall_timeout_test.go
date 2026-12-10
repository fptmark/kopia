package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestStorageStallTimeoutWithNoLocalDB(t *testing.T) {
	s := &Server{options: Options{}}

	require.Equal(t, defaultStorageStallTimeout, s.storageStallTimeout("repo1"))
}

func TestStorageStallTimeoutFallsBackToStorageTypeDefaultWhenNoOverride(t *testing.T) {
	for _, tc := range []struct {
		name     string
		register bool
	}{
		{"repo not registered at all", false},
		{"registered, no override set", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := prefsDB(t, "")

			if tc.register {
				require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "repo1", DisplayName: "Repo 1", ConfigFile: "x"}))
			}

			s := &Server{options: Options{LocalDB: db}}

			// not connected (s.repos is nil/empty), so the storage type is unknown -- treated the same
			// as a local/LAN type, the more conservative default.
			require.Equal(t, defaultStorageStallTimeout, s.storageStallTimeout("repo1"))
		})
	}
}

func TestStorageStallTimeoutUsesTheRepoOverrideWhenSet(t *testing.T) {
	db := prefsDB(t, "")
	require.NoError(t, db.AddRepo(taskstore.RegisteredRepo{ID: "repo1", DisplayName: "Repo 1", ConfigFile: "x"}))

	ok, err := db.UpdateRepoStallTimeout("repo1", 120)
	require.NoError(t, err)
	require.True(t, ok)

	s := &Server{options: Options{LocalDB: db}}

	require.Equal(t, 120*time.Second, s.storageStallTimeout("repo1"))
}

func TestDefaultStallTimeoutForStorageType(t *testing.T) {
	for _, st := range []string{"s3", "b2", "gcs", "azureBlob", "rclone"} {
		require.Equal(t, cloudStorageStallTimeout, defaultStallTimeoutForStorageType(st), st)
	}

	for _, st := range []string{"filesystem", "sftp", "webdav", "", "unknown-type"} {
		require.Equal(t, defaultStorageStallTimeout, defaultStallTimeoutForStorageType(st), st)
	}
}

func TestWakeGraceDurationDefaultsWhenPreferenceIsUnsetOrInvalid(t *testing.T) {
	for _, body := range []string{
		``,                         // no local database at all
		`{}`,                       // stored, field never set
		`{"wakeGraceSeconds": 0}`,  // explicitly zero
		`{"wakeGraceSeconds": -5}`, // nonsensical stored value
	} {
		s := &Server{options: Options{LocalDB: prefsDB(t, body)}}

		require.Equal(t, defaultWakeGrace, s.wakeGraceDuration(), "for body %q", body)
	}
}

func TestWakeGraceDurationUsesTheStoredValue(t *testing.T) {
	s := &Server{options: Options{LocalDB: prefsDB(t, `{"wakeGraceSeconds": 120}`)}}

	require.Equal(t, 120*time.Second, s.wakeGraceDuration())
}

func TestWakeGraceDurationOnANilServerUsesTheDefault(t *testing.T) {
	var s *Server

	require.Equal(t, defaultWakeGrace, s.wakeGraceDuration())
}

// prefsDB returns a local database with its ui_preferences key set to body, or a database with no
// ui_preferences key at all (matching no local database being configured) when body is empty.
func prefsDB(t *testing.T, body string) *taskstore.Store {
	t.Helper()

	dir := t.TempDir()
	db, err := taskstore.Open(filepath.Join(dir, "config.db"), filepath.Join(dir, "ops.db"), "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	if body != "" {
		require.NoError(t, db.SetState(uiPreferencesStateKey, []byte(body)))
	}

	return db
}
