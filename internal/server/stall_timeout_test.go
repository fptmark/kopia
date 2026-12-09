package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestStorageStallTimeoutDefaultsWhenPreferenceIsUnsetOrInvalid(t *testing.T) {
	for _, body := range []string{
		``,                                   // no local database at all
		`{}`,                                 // stored, field never set
		`{"storageStallTimeoutSeconds": 0}`,  // explicitly zero
		`{"storageStallTimeoutSeconds": -5}`, // nonsensical stored value
	} {
		s := &Server{options: Options{LocalDB: prefsDB(t, body)}}

		require.Equal(t, defaultStorageStallTimeout, s.storageStallTimeout(), "for body %q", body)
	}
}

func TestStorageStallTimeoutUsesTheStoredValue(t *testing.T) {
	s := &Server{options: Options{LocalDB: prefsDB(t, `{"storageStallTimeoutSeconds": 90}`)}}

	require.Equal(t, 90*time.Second, s.storageStallTimeout())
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
