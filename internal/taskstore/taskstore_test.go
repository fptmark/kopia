package taskstore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/snapshot"
)

// openStore opens a fresh store for a test and returns it alongside its config and ops database paths --
// callers that need to reopen the same store (to check something survives a restart) pass both back to
// taskstore.Open.
func openStore(t *testing.T) (s *taskstore.Store, configPath, opsPath string) {
	t.Helper()

	dir := filepath.Join(t.TempDir(), "sub")
	configPath = filepath.Join(dir, "kopia-config.db")
	opsPath = filepath.Join(dir, "kopia-ops.db")

	s, err := taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return s, configPath, opsPath
}

func info(seq int, kind, desc string, status uitask.Status, start time.Time) uitask.Info {
	i := uitask.Info{
		TaskID:      uitask.FormatTaskID(seq),
		Kind:        kind,
		Description: desc,
		Status:      status,
		StartTime:   start,
		Counters:    map[string]uitask.CounterValue{},
	}

	if status.IsFinished() {
		end := start.Add(90 * time.Second)
		i.EndTime = &end
	}

	return i
}

func record(t *testing.T, s *taskstore.Store, i uitask.Info, logs ...string) {
	t.Helper()

	running := i
	running.Status = uitask.StatusRunning
	running.EndTime = nil
	require.NoError(t, s.TaskStarted(running))

	var lines []json.RawMessage
	for _, l := range logs {
		lines = append(lines, json.RawMessage(l))
	}

	require.NoError(t, s.TaskFinished(i, lines))
}

var t0 = time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)

// repoA and repoB are two distinct connected-repo ids, used by tests that prove a query stays scoped to one
// repo instead of leaking another's rows -- see e.g. TestStorageUsageHistory and the *IsPerRepo tests.
const (
	repoA = "repo-a"
	repoB = "repo-b"
)

func TestOpenCreatesAndReopens(t *testing.T) {
	s, configPath, opsPath := openStore(t)
	record(t, s, info(1, "Snapshot", "first", uitask.StatusSuccess, t0))
	require.NoError(t, s.Close())

	s2, err := taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s2.Close() //nolint:errcheck

	got, ok, err := s2.GetTask(1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "first", got.Description)

	last, err := s2.MaxTaskSeq()
	require.NoError(t, err)
	require.Equal(t, 1, last)
}

func TestEmptyStore(t *testing.T) {
	s, _, _ := openStore(t)

	last, err := s.MaxTaskSeq()
	require.NoError(t, err)
	require.Zero(t, last)

	list, total, err := s.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Empty(t, list)
	require.Zero(t, total)

	_, ok, err := s.GetTask(42)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestRoundTripKeepsEverything(t *testing.T) {
	s, _, _ := openStore(t)

	i := info(0x1f, "Snapshot", "markmalamut@marks-laptop:/Users/markmalamut at 2026-10-01", uitask.StatusFailed, t0)
	i.ErrorMessage = "snapshot task: upload error: boom"
	i.Counters = map[string]uitask.CounterValue{
		"Hashed Files": uitask.SimpleCounter(574000),
		"Hashed Bytes": uitask.BytesCounter(198_000_000_000),
		"Errors":       uitask.ErrorCounter(6),
	}

	record(t, s, i, `{"ts":1,"mod":"uploader","level":1,"msg":"hello"}`, `{"ts":2,"mod":"uploader","level":3,"msg":"bad"}`)

	got, ok, err := s.GetTask(0x1f)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "1f", got.TaskID)
	require.Equal(t, uitask.StatusFailed, got.Status)
	require.Equal(t, i.ErrorMessage, got.ErrorMessage)
	require.Equal(t, i.Description, got.Description)
	require.True(t, got.StartTime.Equal(t0))
	require.NotNil(t, got.EndTime)
	require.True(t, got.EndTime.Equal(t0.Add(90*time.Second)))
	require.Equal(t, i.Counters, got.Counters)

	logs, err := s.TaskLogs(0x1f)
	require.NoError(t, err)
	require.Len(t, logs, 2)
	require.JSONEq(t, `{"ts":2,"mod":"uploader","level":3,"msg":"bad"}`, string(logs[1]))
}

func TestFinishWithoutRecordedStart(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.TaskFinished(info(7, "Restore", "late", uitask.StatusSuccess, t0), nil))

	got, ok, err := s.GetTask(7)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, uitask.StatusSuccess, got.Status)
}

func TestTasksRunningAtShutdownAreMarkedInterrupted(t *testing.T) {
	s, configPath, opsPath := openStore(t)

	require.NoError(t, s.TaskStarted(info(1, "Snapshot", "was running", uitask.StatusRunning, t0)))
	record(t, s, info(2, "Snapshot", "finished fine", uitask.StatusSuccess, t0))
	require.NoError(t, s.Close())

	s2, err := taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s2.Close() //nolint:errcheck

	got, _, err := s2.GetTask(1)
	require.NoError(t, err)
	require.Equal(t, uitask.StatusFailed, got.Status)
	require.Contains(t, got.ErrorMessage, "interrupted")
	require.NotNil(t, got.EndTime)

	ok, _, err := s2.GetTask(2)
	require.NoError(t, err)
	require.Equal(t, uitask.StatusSuccess, ok.Status)
	require.Empty(t, ok.ErrorMessage)
}

func seed(t *testing.T, s *taskstore.Store) {
	t.Helper()

	statusOf := []uitask.Status{uitask.StatusSuccess, uitask.StatusFailed, uitask.StatusSuccess}

	for n := 1; n <= 30; n++ {
		kind := "Snapshot"
		if n%5 == 0 {
			kind = "Maintenance"
		}

		i := info(n, kind, "task number "+uitask.FormatTaskID(n), statusOf[n%3], t0.Add(time.Duration(n)*24*time.Hour))
		if i.Status == uitask.StatusFailed {
			i.ErrorMessage = "permission denied on Library/Accounts"
		}

		record(t, s, i)
	}
}

func TestListFiltersAndPaging(t *testing.T) {
	s, _, _ := openStore(t)
	seed(t, s)

	all, total, err := s.ListTasks(uitask.TaskQuery{Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 30, total)
	require.Len(t, all, 30)
	require.Equal(t, "1e", all[0].TaskID, "newest first")
	require.Equal(t, "1", all[29].TaskID)

	// default limit
	page, total, err := s.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Equal(t, 30, total)
	require.Len(t, page, 30)

	// paging walks back without gaps or repeats
	var seen []string

	before := 0

	for {
		p, tot, err := s.ListTasks(uitask.TaskQuery{Limit: 7, BeforeSeq: before})
		require.NoError(t, err)
		require.Equal(t, 30, tot, "total ignores the page position")

		if len(p) == 0 {
			break
		}

		for _, x := range p {
			seen = append(seen, x.TaskID)
		}

		seq, _ := uitask.ParseTaskID(p[len(p)-1].TaskID)
		before = seq
	}

	require.Len(t, seen, 30)
	require.Len(t, uniq(seen), 30)

	failed, total, err := s.ListTasks(uitask.TaskQuery{Status: "FAILED", Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 10, total)

	for _, f := range failed {
		require.Equal(t, uitask.StatusFailed, f.Status)
	}

	maint, total, err := s.ListTasks(uitask.TaskQuery{Kind: "Maintenance", Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 6, total)
	require.Len(t, maint, 6)

	byText, total, err := s.ListTasks(uitask.TaskQuery{Text: "LIBRARY/accounts", Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 10, total, "matches the error text, ignoring case")
	require.Len(t, byText, 10)

	byDesc, _, err := s.ListTasks(uitask.TaskQuery{Text: "number 1e", Limit: 1000})
	require.NoError(t, err)
	require.Len(t, byDesc, 1)

	// date range: tasks 10..12 started on days 10..12
	ranged, total, err := s.ListTasks(uitask.TaskQuery{
		From: t0.Add(10 * 24 * time.Hour), To: t0.Add(12*24*time.Hour + time.Hour), Limit: 1000,
	})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, ranged, 3)

	// combined
	both, _, err := s.ListTasks(uitask.TaskQuery{Status: "FAILED", Kind: "Maintenance", Limit: 1000})
	require.NoError(t, err)

	for _, b := range both {
		require.Equal(t, "Maintenance", b.Kind)
		require.Equal(t, uitask.StatusFailed, b.Status)
	}

	// text with SQL-ish characters is just text
	odd, total, err := s.ListTasks(uitask.TaskQuery{Text: "'; DROP TABLE tasks; --%_"})
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, odd)

	_, stillThere, err := s.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Equal(t, 30, stillThere)
}

// TestListTasksFiltersBySource proves the Source filter (added for the Tasks page's Kind/Source/Target
// filter row) matches a Snapshot by its "user@host:path at ..." description prefix and a Verify by its
// "Verify snapshot of path from ..." one, never matches a kind with no single source (Maintenance), never
// matches a different source, and that a path containing literal SQL LIKE wildcard characters (% and _)
// doesn't corrupt the match -- see escapeLike.
func TestListTasksFiltersBySource(t *testing.T) {
	s, _, _ := openStore(t)

	const filterSource = "alice@host:/data"

	record(t, s, info(1, "Snapshot", filterSource+" at 2026-10-01T12:00:00Z", uitask.StatusSuccess, t0))
	record(t, s, info(2, "Verify", "Verify snapshot of /data from 2026-10-01 12:00 (data it added)", uitask.StatusSuccess, t0))
	record(t, s, info(3, "Snapshot", "alice@host:/other at 2026-10-01T12:00:00Z", uitask.StatusSuccess, t0))
	record(t, s, info(4, "Maintenance", "Periodic maintenance (quick)", uitask.StatusSuccess, t0))

	const weirdSource = "alice@host:/da%ta/thing_here"
	record(t, s, info(5, "Snapshot", weirdSource+" at 2026-10-01T12:00:00Z", uitask.StatusSuccess, t0))
	// a source that only differs by treating the literal % as a wildcard must NOT match the weird one
	record(t, s, info(6, "Snapshot", "alice@host:/daXta/thing_here at 2026-10-01T12:00:00Z", uitask.StatusSuccess, t0))

	matched, total, err := s.ListTasks(uitask.TaskQuery{Source: filterSource, Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 2, total, "the Snapshot and the Verify for this source, nothing else")

	var ids []string
	for _, m := range matched {
		ids = append(ids, m.TaskID)
	}

	require.ElementsMatch(t, []string{"1", "2"}, ids)

	weird, total, err := s.ListTasks(uitask.TaskQuery{Source: weirdSource, Limit: 1000})
	require.NoError(t, err)
	require.Equal(t, 1, total, "the literal %/_ in the path must not act as a SQL wildcard")
	require.Equal(t, "5", weird[0].TaskID)

	none, total, err := s.ListTasks(uitask.TaskQuery{Source: "nobody@nowhere:/nope", Limit: 1000})
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, none)
}

// TestListTasksIsPerRepo proves RepoID actually filters (it has existed on uitask.TaskQuery since Stage 3b
// step 2, but nothing read it until now) and that an empty RepoID still means "every repo", matching its
// documented meaning (see uitask.TaskQuery.RepoID).
func TestListTasksIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)

	ta := info(1, "Snapshot", "a", uitask.StatusSuccess, t0)
	ta.RepoID = repoA
	record(t, s, ta)

	tb := info(2, "Snapshot", "b", uitask.StatusSuccess, t0.Add(time.Hour))
	tb.RepoID = repoB
	record(t, s, tb)

	a, total, err := s.ListTasks(uitask.TaskQuery{RepoID: repoA})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, a, 1)
	require.Equal(t, "a", a[0].Description)
	require.Equal(t, repoA, a[0].RepoID)

	b, total, err := s.ListTasks(uitask.TaskQuery{RepoID: repoB})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, b, 1)
	require.Equal(t, "b", b[0].Description)

	all, total, err := s.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Equal(t, 2, total, "no RepoID means every repo")
	require.Len(t, all, 2)
}

func uniq(in []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range in {
		m[s] = true
	}

	return m
}

func TestSnapshotResultAndErrors(t *testing.T) {
	s, _, _ := openStore(t)
	record(t, s, info(5, "Snapshot", "snap", uitask.StatusSuccess, t0))
	record(t, s, info(6, "Snapshot", "snap 2", uitask.StatusSuccess, t0.Add(time.Hour)))

	errs := []taskstore.SnapshotError{
		{Path: "Library/Accounts/a", Error: "unable to open: permission denied"},
		{Path: "Library/Accounts/b", Error: "unable to open: permission denied"},
	}

	require.NoError(t, s.RecordSnapshotResult("5", taskstore.SnapshotResult{
		Source: "u@h:/Users/u", SnapshotID: "abc", TotalSize: 123, TotalFiles: 4, FailedFiles: 2, Errors: errs,
	}))

	got, err := s.SnapshotErrors("5")
	require.NoError(t, err)
	require.Equal(t, errs, got)

	none, err := s.SnapshotErrors("6")
	require.NoError(t, err)
	require.NotNil(t, none)
	require.Empty(t, none)

	// recording again replaces, it does not duplicate
	require.NoError(t, s.RecordSnapshotResult("5", taskstore.SnapshotResult{Source: "u@h:/Users/u", Errors: errs[:1]}))

	got, err = s.SnapshotErrors("5")
	require.NoError(t, err)
	require.Len(t, got, 1)

	require.Error(t, s.RecordSnapshotResult("zz", taskstore.SnapshotResult{}))
}

// TestLatestSnapshotErrorsIsPerRepo proves two repos whose sources happen to share the exact same
// user@host:/path string (realistic: the same local machine backed up to two different repos) don't leak
// each other's failed files into the Errors page -- LatestSnapshotErrors had no test coverage at all before
// this, single-repo or otherwise.
func TestLatestSnapshotErrorsIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)

	const src = "u@h:/Users/u"

	ta := info(1, "Snapshot", "snap", uitask.StatusSuccess, t0)
	ta.RepoID = repoA
	record(t, s, ta)
	require.NoError(t, s.RecordSnapshotResult("1", taskstore.SnapshotResult{
		Source: src, Errors: []taskstore.SnapshotError{{Path: "a", Error: "A failed"}},
	}))

	tb := info(2, "Snapshot", "snap", uitask.StatusSuccess, t0.Add(time.Hour))
	tb.RepoID = repoB
	record(t, s, tb)
	require.NoError(t, s.RecordSnapshotResult("2", taskstore.SnapshotResult{
		Source: src, Errors: []taskstore.SnapshotError{{Path: "b", Error: "B failed"}},
	}))

	a, err := s.LatestSnapshotErrors(repoA)
	require.NoError(t, err)
	require.Equal(t, []taskstore.SourceError{{Source: src, SnapshotError: taskstore.SnapshotError{Path: "a", Error: "A failed"}}}, a)

	b, err := s.LatestSnapshotErrors(repoB)
	require.NoError(t, err)
	require.Equal(t, []taskstore.SourceError{{Source: src, SnapshotError: taskstore.SnapshotError{Path: "b", Error: "B failed"}}}, b)
}

func TestRecentTaskFailuresOnlyReturnsTheNewestPerRepoSource(t *testing.T) {
	s, _, _ := openStore(t)

	const src1 = "u@h:/d1"
	const src2 = "u@h:/d2"

	// repoA/src1: a server-initiated cancellation (the stall watchdog) -- shown, with the cancel reason as
	// its Error, same as the server's own ErrorMessage for a CANCELED task.
	cancel1 := info(1, "Snapshot", "cancel", uitask.StatusCanceled, t0)
	cancel1.RepoID = repoA
	cancel1.ErrorMessage = "no response from storage for 30s"
	cancel1.CancelReason = "no response from storage for 30s"
	record(t, s, cancel1)
	require.NoError(t, s.RecordSnapshotResult("1", taskstore.SnapshotResult{Source: src1}))

	// repoA/src2: the only task failed -- shown, with its error text.
	fail1 := info(2, "Snapshot", "fail", uitask.StatusFailed, t0)
	fail1.RepoID = repoA
	fail1.ErrorMessage = "dial tcp: no route to host"
	record(t, s, fail1)
	require.NoError(t, s.RecordSnapshotResult("2", taskstore.SnapshotResult{Source: src2}))

	// repoB/src2: an older failure superseded by a later success -- not shown at all.
	fail2 := info(3, "Snapshot", "fail", uitask.StatusFailed, t0.Add(time.Hour))
	fail2.RepoID = repoB
	fail2.ErrorMessage = "boom"
	record(t, s, fail2)
	require.NoError(t, s.RecordSnapshotResult("3", taskstore.SnapshotResult{Source: src2}))

	ok2 := info(4, "Snapshot", "ok", uitask.StatusSuccess, t0.Add(2*time.Hour))
	ok2.RepoID = repoB
	record(t, s, ok2)
	require.NoError(t, s.RecordSnapshotResult("4", taskstore.SnapshotResult{Source: src2}))

	// repoA, Maintenance kind, no source ever recorded against it: never shown -- RecentTaskFailures only
	// covers Snapshot (see its doc comment).
	maint := info(5, "Maintenance", "maint", uitask.StatusFailed, t0.Add(3*time.Hour))
	maint.RepoID = repoA
	maint.ErrorMessage = "boom"
	record(t, s, maint)

	got, err := s.RecentTaskFailures()
	require.NoError(t, err)

	byKey := map[string]taskstore.TaskFailure{}
	for _, f := range got {
		byKey[f.RepoID+"/"+f.Source] = f
	}

	require.Len(t, got, 2, "only repoA/src1 and repoA/src2 should be reported")

	c, ok := byKey[repoA+"/"+src1]
	require.True(t, ok)
	require.Equal(t, "Snapshot", c.Kind)
	require.Equal(t, "CANCELED", c.Status)
	require.Equal(t, "no response from storage for 30s", c.Error)

	f, ok := byKey[repoA+"/"+src2]
	require.True(t, ok)
	require.Equal(t, "FAILED", f.Status)
	require.Equal(t, "dial tcp: no route to host", f.Error)

	_, stillFailing := byKey[repoB+"/"+src2]
	require.False(t, stillFailing, "superseded by a later success, must not be reported")
}

func TestFailedFileCountIsPartOfTheTask(t *testing.T) {
	s, _, _ := openStore(t)
	record(t, s, info(1, "Snapshot", "clean", uitask.StatusSuccess, t0))
	record(t, s, info(2, "Snapshot", "with failures", uitask.StatusSuccess, t0.Add(time.Hour)))
	require.NoError(t, s.RecordSnapshotResult("2", taskstore.SnapshotResult{FailedFiles: 143}))

	list, _, err := s.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, 143, list[0].FailedFiles)
	require.Zero(t, list[1].FailedFiles)

	one, ok, err := s.GetTask(2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 143, one.FailedFiles)
}

func TestPruneRemovesOldTasksAndTheirData(t *testing.T) {
	s, _, opsPath := openStore(t)

	record(t, s, info(1, "Snapshot", "old", uitask.StatusSuccess, t0), `{"msg":"old log"}`)
	record(t, s, info(2, "Snapshot", "new", uitask.StatusSuccess, t0.Add(100*24*time.Hour)), `{"msg":"new log"}`)
	require.NoError(t, s.TaskStarted(info(3, "Snapshot", "still running, old", uitask.StatusRunning, t0)))
	require.NoError(t, s.RecordSnapshotResult("1", taskstore.SnapshotResult{Errors: []taskstore.SnapshotError{{Path: "p", Error: "e"}}}))

	n, err := s.Prune(t0.Add(50 * 24 * time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	_, ok, _ := s.GetTask(1)
	require.False(t, ok)
	_, ok, _ = s.GetTask(2)
	require.True(t, ok)
	_, ok, _ = s.GetTask(3)
	require.True(t, ok, "a running task is never pruned")

	logs, err := s.TaskLogs(1)
	require.NoError(t, err)
	require.Empty(t, logs, "logs go with the task")

	errs, err := s.SnapshotErrors("1")
	require.NoError(t, err)
	require.Empty(t, errs, "snapshot errors go with the task")

	// numbering still continues after the highest task, even after pruning everything older
	last, err := s.MaxTaskSeq()
	require.NoError(t, err)
	require.Equal(t, 3, last)

	require.NoError(t, s.Close())

	db, err := sql.Open("sqlite", "file:"+opsPath)
	require.NoError(t, err)

	defer db.Close() //nolint:errcheck

	var orphans int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM task_logs WHERE task_seq = 1`).Scan(&orphans))
	require.Zero(t, orphans)
}

func TestStorageUsageHistory(t *testing.T) {
	s, _, _ := openStore(t)

	h, err := s.StorageUsageHistory(repoA, 10)
	require.NoError(t, err)
	require.NotNil(t, h)
	require.Empty(t, h)

	require.NoError(t, s.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoA, ComputedAt: t0, TotalBytes: 100, BlobCount: 5, ElapsedMS: 10}))
	require.NoError(t, s.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoA, ComputedAt: t0.Add(time.Hour), TotalBytes: 250, BlobCount: 9, ElapsedMS: 20}))

	h, err = s.StorageUsageHistory(repoA, 10)
	require.NoError(t, err)
	require.Len(t, h, 2)
	require.EqualValues(t, 250, h[0].TotalBytes, "newest first")
	require.True(t, h[1].ComputedAt.Equal(t0))

	h, err = s.StorageUsageHistory(repoA, 1)
	require.NoError(t, err)
	require.Len(t, h, 1)
}

// TestStorageUsageHistoryIsPerRepo proves a query scoped to one repo never returns another's recorded size,
// even when both repos happen to record at the exact same instant (storage_usage's primary key is now
// (repo_id, computed_at), not computed_at alone -- see schemaV10).
func TestStorageUsageHistoryIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)

	require.NoError(t, s.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoA, ComputedAt: t0, TotalBytes: 100, BlobCount: 5, ElapsedMS: 10}))
	require.NoError(t, s.RecordStorageUsage(taskstore.StorageUsage{RepoID: repoB, ComputedAt: t0, TotalBytes: 999, BlobCount: 99, ElapsedMS: 99}))

	a, err := s.StorageUsageHistory(repoA, 10)
	require.NoError(t, err)
	require.Len(t, a, 1)
	require.EqualValues(t, 100, a[0].TotalBytes)
	require.Equal(t, repoA, a[0].RepoID)

	b, err := s.StorageUsageHistory(repoB, 10)
	require.NoError(t, err)
	require.Len(t, b, 1)
	require.EqualValues(t, 999, b[0].TotalBytes)
	require.Equal(t, repoB, b[0].RepoID)
}

func TestBackupIsAConsistentCopy(t *testing.T) {
	s, _, _ := openStore(t)
	seed(t, s)

	dest := filepath.Join(t.TempDir(), "task-history.backup.sqlite")
	require.NoError(t, s.BackupTo(context.Background(), dest))

	// back up again over the existing copy
	record(t, s, info(31, "Snapshot", "one more", uitask.StatusSuccess, t0.Add(40*24*time.Hour)))
	require.NoError(t, s.BackupTo(context.Background(), dest))

	// BackupTo only copies the ops database -- reopen it alongside a fresh, unrelated config database,
	// since Open always needs both paths but this test only cares about the ops side.
	cp, err := taskstore.Open(filepath.Join(t.TempDir(), "unused-config.db"), dest, "")
	require.NoError(t, err)

	defer cp.Close() //nolint:errcheck

	_, total, err := cp.ListTasks(uitask.TaskQuery{})
	require.NoError(t, err)
	require.Equal(t, 31, total)
}

func TestConfigBackupIsAConsistentCopy(t *testing.T) {
	s, _, _ := openStore(t)
	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "repo-a", DisplayName: "Repo A", ConfigFile: "/path/a"}))

	dest := filepath.Join(t.TempDir(), "config.backup.sqlite")
	require.NoError(t, s.BackupConfigTo(context.Background(), dest))

	// back up again over the existing copy
	require.NoError(t, s.AddRepo(taskstore.RegisteredRepo{ID: "repo-b", DisplayName: "Repo B", ConfigFile: "/path/b"}))
	require.NoError(t, s.BackupConfigTo(context.Background(), dest))

	// BackupConfigTo only copies the config database -- reopen it alongside a fresh, unrelated ops
	// database, since Open always needs both paths but this test only cares about the config side.
	cp, err := taskstore.Open(dest, filepath.Join(t.TempDir(), "unused-ops.db"), "")
	require.NoError(t, err)

	defer cp.Close() //nolint:errcheck

	repos, err := cp.Repos()
	require.NoError(t, err)
	require.Len(t, repos, 2)
}

func TestNewerSchemaIsRefused(t *testing.T) {
	_, configPath, opsPath := openStore(t)

	bumpVersion := func(path string) {
		db, err := sql.Open("sqlite", "file:"+path)
		require.NoError(t, err)
		_, err = db.Exec("PRAGMA user_version = 99")
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}

	bumpVersion(configPath)

	_, err := taskstore.Open(configPath, opsPath, "")
	require.ErrorContains(t, err, "newer version")
}

func TestNewerOpsSchemaIsRefused(t *testing.T) {
	_, configPath, opsPath := openStore(t)

	db, err := sql.Open("sqlite", "file:"+opsPath)
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version = 99")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	_, err = taskstore.Open(configPath, opsPath, "")
	require.ErrorContains(t, err, "newer version")
}

func TestReadableViewsForTheCommandLine(t *testing.T) {
	s, _, opsPath := openStore(t)
	record(t, s, info(0xa, "Snapshot", "viewable", uitask.StatusFailed, t0))
	require.NoError(t, s.RecordSnapshotResult("a", taskstore.SnapshotResult{
		Source: "u@h:/x", Errors: []taskstore.SnapshotError{{Path: "p/q", Error: "denied"}},
	}))
	require.NoError(t, s.Close())

	db, err := sql.Open("sqlite", "file:"+opsPath)
	require.NoError(t, err)

	defer db.Close() //nolint:errcheck

	var id, kind, started string

	require.NoError(t, db.QueryRow(`SELECT id, kind, started FROM task_history`).Scan(&id, &kind, &started))
	require.Equal(t, "a", id)
	require.Equal(t, "Snapshot", kind)
	require.NotEmpty(t, started)

	var task, p string

	require.NoError(t, db.QueryRow(`SELECT task, path FROM snapshot_error_history`).Scan(&task, &p))
	require.Equal(t, "a", task)
	require.Equal(t, "p/q", p)
}

func TestNotificationLogKeepsNewestFirst(t *testing.T) {
	s, _, _ := openStore(t)

	repoIDs := []string{"repo-a", "repo-b"}

	for i, status := range []string{"sent", "failed"} {
		require.NoError(t, s.RecordNotification(taskstore.NotificationEntry{
			SentAt: t0.Add(time.Duration(i) * time.Hour), RepoID: repoIDs[i], Destination: "iphone", Event: "failed", Mode: "now", Status: status, Attempts: i + 1, Error: "e",
		}))
	}

	got, err := s.Notifications(10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "failed", got[0].Status)
	require.Equal(t, 2, got[0].Attempts)
	require.True(t, got[0].SentAt.Equal(t0.Add(time.Hour)))
	require.Equal(t, "repo-b", got[0].RepoID, "the repo id round-trips, it is not dropped or merged across repos")
	require.Equal(t, "repo-a", got[1].RepoID)

	got, err = s.Notifications(1)
	require.NoError(t, err)
	require.Len(t, got, 1)
}

func TestRollupStateIsRememberedPerDestination(t *testing.T) {
	s, configPath, opsPath := openStore(t)

	_, ok, err := s.LastRollup("iphone")
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, s.SetLastRollup("iphone", t0))
	require.NoError(t, s.SetLastRollup("iphone", t0.Add(time.Hour)))
	require.NoError(t, s.SetLastRollup("mac", t0))
	require.NoError(t, s.Close())

	s, err = taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s.Close() //nolint:errcheck

	got, ok, err := s.LastRollup("iphone")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, got.Equal(t0.Add(time.Hour)), "survives a restart")
}

func TestDatabaseFromVersionOneGainsEveryLaterTable(t *testing.T) {
	s, configPath, opsPath := openStore(t)
	require.NoError(t, s.Close())

	db, err := sql.Open("sqlite", "file:"+opsPath)
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE notification_log")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE notification_state")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE notification_repeat")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE verification_failures")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE snapshot_verifications")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE dismissed_verifications")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE source_status_cache")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE snapshot_checks")
	require.NoError(t, err)
	// schemaV9/V10 ALTER the v1 "tasks" table itself (the others above are all tables a later schema
	// created outright), so undo those columns by hand to put "tasks" back the way v1 left it.
	_, err = db.Exec("ALTER TABLE tasks DROP COLUMN cancel_reason")
	require.NoError(t, err)
	_, err = db.Exec("ALTER TABLE tasks DROP COLUMN repo_id")
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version = 1")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	s, err = taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s.Close() //nolint:errcheck

	require.NoError(t, s.SetLastRollup("d", t0))
	require.NoError(t, s.RecordNotification(taskstore.NotificationEntry{SentAt: t0, Destination: "d", Event: "x", Mode: "now", Status: "sent", Attempts: 1}))
}

func TestConfigDatabaseFromVersionOneGainsEveryLaterTable(t *testing.T) {
	s, configPath, opsPath := openStore(t)
	require.NoError(t, s.Close())

	db, err := sql.Open("sqlite", "file:"+configPath)
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE local_state")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE retired_sources")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE sources")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE known_sources")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE policy_templates")
	require.NoError(t, err)
	_, err = db.Exec("DROP TABLE st_policy_field_source")
	require.NoError(t, err)
	// schemaV15 and schemaV17 each ALTER the schemaV12 "repos" table itself, so undo those columns by
	// hand to put "repos" back the way the first config migration left it.
	_, err = db.Exec("ALTER TABLE repos DROP COLUMN config_data")
	require.NoError(t, err)
	_, err = db.Exec("ALTER TABLE repos DROP COLUMN stall_timeout_seconds")
	require.NoError(t, err)
	_, err = db.Exec("PRAGMA user_version = 1")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	s, err = taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s.Close() //nolint:errcheck

	require.NoError(t, s.SetState("k", []byte("v")))
	require.NoError(t, s.Retire("repo-x", "u@h:/p"))
	require.NoError(t, s.RememberSource(snapshot.SourceInfo{UserName: "u", Host: "h", Path: "/p"}))
	require.NoError(t, s.SetPolicyTemplate(taskstore.PolicyTemplateGlobal, "", []byte("{}"), t0))
	require.NoError(t, s.SetPolicyFieldSource("repo-x", "/p", "f", taskstore.PolicyTemplateGlobal, "", t0))
}

func TestActivityCountsByPeriodAndKeepsFailuresApart(t *testing.T) {
	s, _, _ := openStore(t)

	add := func(seq int, kind string, st uitask.Status, hours int, src string, files, failed int64) {
		i := info(seq, kind, "x", st, t0.Add(time.Duration(hours)*time.Hour))
		record(t, s, i)

		if src != "" {
			require.NoError(t, s.RecordSnapshotResult(i.TaskID, taskstore.SnapshotResult{Source: src, TotalFiles: files, FailedFiles: failed}))
		}
	}

	add(1, "Snapshot", uitask.StatusSuccess, 1, "u@h:/a", 10, 0)
	add(2, "Snapshot", uitask.StatusSuccess, 2, "u@h:/a", 12, 3)
	add(3, "Snapshot", uitask.StatusFailed, 3, "u@h:/a", 0, 0)
	add(4, "Snapshot", uitask.StatusSuccess, 30, "u@h:/a", 99, 0) // later than the period
	add(5, "Maintenance", uitask.StatusFailed, 4, "", 0, 0)
	add(6, "Maintenance", uitask.StatusSuccess, 5, "", 0, 0)

	acts, err := s.SnapshotActivity(t0, t0.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, []taskstore.SourceActivity{{Source: "u@h:/a", Snapshots: 2, Files: 12, Failed: 1, WithSkipped: 1, MostSkipped: 3}}, acts)

	runs, failed, err := s.MaintenanceActivity(t0, t0.Add(24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 2, runs)
	require.Equal(t, 1, failed)

	acts, err = s.SnapshotActivity(t0.Add(100*time.Hour), t0.Add(200*time.Hour))
	require.NoError(t, err)
	require.Empty(t, acts)
}

func TestRepeatStateIsPerDestinationKindAndDetail(t *testing.T) {
	s, configPath, opsPath := openStore(t)

	_, ok, err := s.LastSent("mac", "failed", "/Users/me")
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, s.SetSent("mac", "failed", "/Users/me", t0))
	require.NoError(t, s.SetSent("mac", "failed", "/Users/me", t0.Add(time.Hour)))
	require.NoError(t, s.SetSent("mac", "failed", "/Applications", t0))
	require.NoError(t, s.SetSent("iphone", "failed", "/Users/me", t0))
	require.NoError(t, s.SetSent("mac", "health", "recent", t0))
	require.NoError(t, s.Close())

	s, err = taskstore.Open(configPath, opsPath, "")
	require.NoError(t, err)

	defer s.Close() //nolint:errcheck

	at, ok, err := s.LastSent("mac", "failed", "/Users/me")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, at.Equal(t0.Add(time.Hour)), "survives a restart")

	had, err := s.TakeSent("mac", "failed", "/Users/me")
	require.NoError(t, err)
	require.True(t, had)

	had, err = s.TakeSent("mac", "failed", "/Users/me")
	require.NoError(t, err)
	require.False(t, had, "nothing left to end")

	_, ok, _ = s.LastSent("mac", "failed", "/Applications")
	require.True(t, ok, "another source is untouched")
	_, ok, _ = s.LastSent("iphone", "failed", "/Users/me")
	require.True(t, ok, "another destination is untouched")

	had, err = s.TakeSent("mac", "health", "")
	require.NoError(t, err)
	require.True(t, had, "no detail clears every detail of the kind")
}

func TestSnapshotAndItsTaskFindEachOther(t *testing.T) {
	s, _, _ := openStore(t)
	record(t, s, info(5, "Snapshot", "snap", uitask.StatusSuccess, t0))
	record(t, s, info(6, "Snapshot", "snap 2", uitask.StatusSuccess, t0.Add(time.Hour)))

	require.NoError(t, s.RecordSnapshotResult("5", taskstore.SnapshotResult{Source: "u@h:/Users/u", SnapshotID: "abc"}))
	require.NoError(t, s.RecordSnapshotResult("6", taskstore.SnapshotResult{Source: "u@h:/Users/u"}))

	id, err := s.SnapshotIDOf("5")
	require.NoError(t, err)
	require.Equal(t, "abc", id)

	id, err = s.SnapshotIDOf("6")
	require.NoError(t, err)
	require.Empty(t, id, "a task that saved no snapshot has no ID")

	task, err := s.TaskOfSnapshot("abc")
	require.NoError(t, err)
	require.Equal(t, "5", task)

	for _, unknown := range []string{"", "nope"} {
		task, err = s.TaskOfSnapshot(unknown)
		require.NoError(t, err)
		require.Empty(t, task, "snapshot %q", unknown)
	}
}

func TestLastSnapshotRunReadsHowTheLatestSuccessfulRunEnded(t *testing.T) {
	s, _, _ := openStore(t)

	task := func(seq int, repo string, status uitask.Status, start time.Time, source, snapID string) {
		i := info(seq, "Snapshot", "snap", status, start)
		i.RepoID = repo
		record(t, s, i)
		require.NoError(t, s.RecordSnapshotResult(uitask.FormatTaskID(seq), taskstore.SnapshotResult{Source: source, SnapshotID: snapID}))
	}

	const src = "u@h:/Users/u"

	_, _, ok, err := s.LastSnapshotRun("nas", src)
	require.NoError(t, err)
	require.False(t, ok)

	task(1, "nas", uitask.StatusSuccess, t0, src, "abc")                        // saved
	task(2, "nas", uitask.StatusSuccess, t0.Add(time.Hour), src, "")            // found nothing new
	task(3, "nas", uitask.StatusFailed, t0.Add(2*time.Hour), src, "")           // failures never count
	task(4, "s3", uitask.StatusSuccess, t0.Add(3*time.Hour), src, "def")        // another target
	task(5, "nas", uitask.StatusSuccess, t0.Add(4*time.Hour), "u@h:/other", "") // another source

	finished, unchanged, ok, err := s.LastSnapshotRun("nas", src)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, unchanged)
	require.True(t, finished.Equal(t0.Add(time.Hour+90*time.Second)), finished)

	_, unchanged, ok, err = s.LastSnapshotRun("s3", src)
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, unchanged, "the s3 run saved a snapshot")
}
