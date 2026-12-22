package taskstore_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
)

func TestDatabaseInfoDescribesBothFiles(t *testing.T) {
	s, configPath, opsPath := openStore(t)
	record(t, s, info(1, "Snapshot", "snap", uitask.StatusSuccess, t0))

	infos, err := s.DatabaseInfo()
	require.NoError(t, err)
	require.Len(t, infos, 2)

	require.Equal(t, taskstore.DBConfig, infos[0].Name)
	require.Equal(t, configPath, infos[0].Path)
	require.Equal(t, taskstore.DBOps, infos[1].Name)
	require.Equal(t, opsPath, infos[1].Path)

	for _, i := range infos {
		require.Positive(t, i.PageSize)
		require.Positive(t, i.Pages)
		require.Positive(t, i.SchemaVersion)
		require.Equal(t, "wal", i.JournalMode)
		require.NotEmpty(t, i.Tables)
		require.Positive(t, i.SizeBytes+i.WALBytes)
	}

	rows := map[string]int64{}
	for _, tb := range infos[1].Tables {
		rows[tb.Name] = tb.Rows
	}

	require.EqualValues(t, 1, rows["tasks"])
}

func TestCompactReturnsFreeSpaceAndCheckFindsNothingWrong(t *testing.T) {
	s, _, _ := openStore(t)

	for i := 1; i <= 300; i++ {
		record(t, s, info(i, "Snapshot", strings.Repeat("x", 2000), uitask.StatusSuccess, t0), strings.Repeat(`"line"`, 300))
	}

	_, err := s.Prune(t0.AddDate(1, 0, 0)) // removes them all, leaving free pages behind
	require.NoError(t, err)

	before, err := s.DatabaseInfo()
	require.NoError(t, err)
	require.Positive(t, before[1].FreeBytes, "deleted rows leave free space inside the file")

	b, a, err := s.Compact(taskstore.DBOps)
	require.NoError(t, err)
	require.Less(t, a, b)

	after, err := s.DatabaseInfo()
	require.NoError(t, err)
	require.Zero(t, after[1].FreeBytes)

	problems, err := s.CheckIntegrity(taskstore.DBOps)
	require.NoError(t, err)
	require.Empty(t, problems)

	_, _, err = s.Compact("nope")
	require.Error(t, err)
	_, err = s.CheckIntegrity("nope")
	require.Error(t, err)
}

func TestStatBackup(t *testing.T) {
	require.False(t, taskstore.StatBackup("").Exists)
	require.False(t, taskstore.StatBackup(t.TempDir()+"/missing").Exists)

	f := t.TempDir() + "/b.sqlite"
	require.NoError(t, os.WriteFile(f, []byte("abc"), 0o600))

	b := taskstore.StatBackup(f)
	require.True(t, b.Exists)
	require.EqualValues(t, 3, b.SizeBytes)
}
