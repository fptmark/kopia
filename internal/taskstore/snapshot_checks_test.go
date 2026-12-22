package taskstore_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUnchangedChecksCollapseToOneRowPerSnapshot(t *testing.T) {
	s, _, _ := openStore(t)
	t0 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	for i := range 3 {
		require.NoError(t, s.RecordUnchangedCheck("nas", "u@h:/d", "snapA", "root1", t0.Add(time.Duration(i)*time.Hour)))
	}

	require.NoError(t, s.RecordUnchangedCheck("nas", "u@h:/d", "snapB", "root2", t0.Add(5*time.Hour)))

	got, err := s.SnapshotChecks("nas", "u@h:/d")
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "snapB", got[0].SnapshotID) // newest first
	require.Equal(t, 1, got[0].Checks)
	require.Equal(t, "snapA", got[1].SnapshotID)
	require.Equal(t, 3, got[1].Checks)
	require.True(t, got[1].FirstChecked.Equal(t0))
	require.True(t, got[1].LastChecked.Equal(t0.Add(2*time.Hour)))

	// another repo's checks are separate
	other, err := s.SnapshotChecks("s3", "u@h:/d")
	require.NoError(t, err)
	require.Empty(t, other)
}

func TestKeepSnapshotChecksForgetsRemovedSnapshots(t *testing.T) {
	s, _, _ := openStore(t)
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

	require.NoError(t, s.RecordUnchangedCheck("nas", "u@h:/d", "snapA", "r", at))
	require.NoError(t, s.RecordUnchangedCheck("nas", "u@h:/d", "snapB", "r", at))
	require.NoError(t, s.KeepSnapshotChecks("nas", "u@h:/d", map[string]bool{"snapB": true}))

	got, err := s.SnapshotChecks("nas", "u@h:/d")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "snapB", got[0].SnapshotID)
}
