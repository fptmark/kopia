package taskstore_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskstore"
)

func TestVerificationsKeepTheLatestOfEachKindWithTheirFailures(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(snap, mode string, ok bool, errs int64, failures ...string) int64 {
		var fs []taskstore.VerificationFailure
		for _, p := range failures {
			fs = append(fs, taskstore.VerificationFailure{Path: p, Error: "bad"})
		}

		id, _, err := s.RecordVerification(taskstore.Verification{
			SnapshotID: snap, Source: "u@h:/home", Mode: mode, Percent: 100, StartedAt: now, FinishedAt: now.Add(time.Minute),
			OK: ok, Files: 10, Bytes: 100, ReadFiles: 10, ReadBytes: 100, ErrorCount: errs,
		}, fs)
		require.NoError(t, err)

		return id
	}

	rec("s1", "full", false, 2, "/b", "/a")
	second := rec("s1", "full", true, 0)
	rec("s1", "new", true, 0)
	rec("s2", "sample", false, 1, "/x")

	got, err := s.LatestVerifications([]string{"s1", "s2", "none"})
	require.NoError(t, err)
	require.Len(t, got, 3) // s1 full, s1 new, s2 sample

	var s1full taskstore.Verification

	for _, v := range got {
		if v.SnapshotID == "s1" && v.Mode == "full" {
			s1full = v
		}
	}

	require.Equal(t, second, s1full.ID)
	require.True(t, s1full.OK)
	require.Equal(t, now.Add(time.Minute), s1full.FinishedAt)

	// the newest full result replaced the failed one, whose failures are still there by its ID
	v, ok, err := s.GetVerification(1)
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, v.OK)
	require.EqualValues(t, 2, v.FailureKept)

	f, err := s.VerificationFailures(1, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"/a", "/b"}, []string{f[0].Path, f[1].Path})

	f, err = s.VerificationFailures(1, 1)
	require.NoError(t, err)
	require.Len(t, f, 1)

	_, ok, err = s.GetVerification(999)
	require.NoError(t, err)
	require.False(t, ok)

	none, err := s.LatestVerifications(nil)
	require.NoError(t, err)
	require.Empty(t, none)
}

// TestLatestVerificationOfSourcesIgnoresWhichSnapshotItChecked is the Sources page's own need: the single
// most recent verification of a source, across every mode and snapshot -- not "the verification of the
// source's current latest snapshot," which this deliberately does not try to answer (a source's latest
// snapshot can change after it was last verified; the caller compares SnapshotID itself if it cares).
func TestLatestVerificationOfSourcesIgnoresWhichSnapshotItChecked(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(snap, source, mode string, finishedAt time.Time) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			SnapshotID: snap, Source: source, Mode: mode, Percent: 100,
			StartedAt: finishedAt, FinishedAt: finishedAt, OK: true,
		}, nil)
		require.NoError(t, err)
	}

	// an older snapshot's "new" check, then a newer snapshot's "sample" check -- different modes, the latest
	// by time must win regardless, and it's against a snapshot other than this source's hypothetical current one
	rec("s1-old", "u@h:/a", "new", now.Add(-time.Hour))
	rec("s1-new", "u@h:/a", "sample", now)
	rec("s2", "u@h:/b", "full", now.Add(-30*time.Minute))

	got, err := s.LatestVerificationOfSources([]string{"u@h:/a", "u@h:/b", "u@h:/none"})
	require.NoError(t, err)
	require.Len(t, got, 2)

	bySource := map[string]taskstore.Verification{}
	for _, v := range got {
		bySource[v.Source] = v
	}

	require.Equal(t, "s1-new", bySource["u@h:/a"].SnapshotID)
	require.Equal(t, "sample", bySource["u@h:/a"].Mode)
	require.Equal(t, "s2", bySource["u@h:/b"].SnapshotID)

	empty, err := s.LatestVerificationOfSources(nil)
	require.NoError(t, err)
	require.Empty(t, empty)
}

// TestLatestVerificationOfSourcesIsPerRepo is the regression case for the multi-target bug: the same source
// path backed up to two different repos must each keep their own latest verification, not have the
// more-recently-verified repo's row silently returned for both (which misattributes one target's
// verification history to the other on the Sources page).
func TestLatestVerificationOfSourcesIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(repoID, snap, source string, ok bool, finishedAt time.Time) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoID, SnapshotID: snap, Source: source, Mode: "full", Percent: 100,
			StartedAt: finishedAt, FinishedAt: finishedAt, OK: ok,
		}, nil)
		require.NoError(t, err)
	}

	// "repo-a" was verified an hour ago and passed; "repo-b" (same source) was verified more recently and
	// failed. Grouping by source alone would return only repo-b's row for both.
	rec("repo-a", "s-a", "u@h:/shared", true, now.Add(-time.Hour))
	rec("repo-b", "s-b", "u@h:/shared", false, now)

	got, err := s.LatestVerificationOfSources([]string{"u@h:/shared"})
	require.NoError(t, err)
	require.Len(t, got, 2)

	byRepo := map[string]taskstore.Verification{}
	for _, v := range got {
		byRepo[v.RepoID] = v
	}

	require.Equal(t, "s-a", byRepo["repo-a"].SnapshotID)
	require.True(t, byRepo["repo-a"].OK)
	require.Equal(t, "s-b", byRepo["repo-b"].SnapshotID)
	require.False(t, byRepo["repo-b"].OK)
}

func TestVerificationCountsCoversEveryModeRecentlyAndNotDismissed(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC()

	rec := func(mode string, ok bool, ago time.Duration) int64 {
		id, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoA, SnapshotID: "s", Source: "u@h:/x", Mode: mode, StartedAt: now.Add(-ago), FinishedAt: now.Add(-ago), OK: ok,
		}, nil)
		require.NoError(t, err)

		return id
	}

	total, failed, err := s.VerificationCounts(repoA, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Zero(t, total+failed)

	rec("new", true, time.Hour)
	bad := rec("new", false, 2*time.Hour)
	rec("new", false, 30*time.Hour) // too old
	rec("full", false, time.Hour)   // counted too: full/sample and new-data share one rollup now
	badSample := rec("sample", false, time.Hour)

	total, failed, err = s.VerificationCounts(repoA, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	require.EqualValues(t, 3, failed)

	// dismissing a failure stops it counting at all, not just from the banner
	require.NoError(t, s.DismissVerifications([]int64{bad, badSample}))

	total, failed, err = s.VerificationCounts(repoA, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.EqualValues(t, 1, failed)
}

// TestVerificationCountsIsPerRepo proves the same source string in two different repos doesn't have its
// counts conflated.
func TestVerificationCountsIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC()

	rec := func(repoID string, ok bool) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoID, SnapshotID: "s", Source: "u@h:/x", Mode: "new", StartedAt: now, FinishedAt: now, OK: ok,
		}, nil)
		require.NoError(t, err)
	}

	rec(repoA, true)
	rec(repoA, false)
	rec(repoB, false)

	total, failed, err := s.VerificationCounts(repoA, now.Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.EqualValues(t, 1, failed)

	total, failed, err = s.VerificationCounts(repoB, now.Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.EqualValues(t, 1, failed)
}

func TestFailingVerificationsIsTheNewestBadOneOfEachSourceAndModeUntilDismissed(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(src, mode string, ok bool, errs int64) int64 {
		id, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoA, SnapshotID: src + "-snap", Source: src, Mode: mode, Percent: 10, StartedAt: now, FinishedAt: now,
			OK: ok, Files: 5, ErrorCount: errs,
		}, nil)
		require.NoError(t, err)

		return id
	}

	rec("u@h:/a", "sample", false, 3) // superseded below, should not appear
	bad := rec("u@h:/a", "sample", false, 7)
	rec("u@h:/a", "new", true, 0) // passing, should not appear
	rec("u@h:/b", "full", true, 0)

	got, err := s.FailingVerifications(repoA)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, bad, got[0].ID)
	require.Equal(t, "u@h:/a", got[0].Source)
	require.EqualValues(t, 7, got[0].ErrorCount)

	// a newer passing result for the same source and mode clears it
	rec("u@h:/a", "sample", true, 0)

	got, err = s.FailingVerifications(repoA)
	require.NoError(t, err)
	require.Empty(t, got)

	// dismissing hides a failure until a newer one of the same source and mode replaces it
	again := rec("u@h:/a", "sample", false, 1)

	require.NoError(t, s.DismissVerifications([]int64{again}))

	got, err = s.FailingVerifications(repoA)
	require.NoError(t, err)
	require.Empty(t, got)

	newer := rec("u@h:/a", "sample", false, 2)

	got, err = s.FailingVerifications(repoA)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, newer, got[0].ID)

	require.NoError(t, s.DismissVerifications(nil)) // a no-op, not an error
}

// TestFailingVerificationsIsPerRepo proves the same source string failing in two different repos doesn't
// leak between them on the Errors banner.
func TestFailingVerificationsIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(repoID string, errs int64) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoID, SnapshotID: "s", Source: "u@h:/a", Mode: "sample", Percent: 10,
			StartedAt: now, FinishedAt: now, OK: false, ErrorCount: errs,
		}, nil)
		require.NoError(t, err)
	}

	rec(repoA, 1)
	rec(repoB, 2)

	a, err := s.FailingVerifications(repoA)
	require.NoError(t, err)
	require.Len(t, a, 1)
	require.EqualValues(t, 1, a[0].ErrorCount)
	require.Equal(t, repoA, a[0].RepoID)

	b, err := s.FailingVerifications(repoB)
	require.NoError(t, err)
	require.Len(t, b, 1)
	require.EqualValues(t, 2, b[0].ErrorCount)
	require.Equal(t, repoB, b[0].RepoID)
}

func TestVerificationNamesItsTaskTheWayTheUIDoes(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	_, _, err := s.RecordVerification(taskstore.Verification{
		SnapshotID: "s1", Source: "u@h:/home", Mode: "full", StartedAt: now, FinishedAt: now, OK: true, TaskSeq: 205,
	}, nil)
	require.NoError(t, err)

	_, _, err = s.RecordVerification(taskstore.Verification{
		SnapshotID: "s2", Source: "u@h:/home", Mode: "full", StartedAt: now, FinishedAt: now, OK: true,
	}, nil)
	require.NoError(t, err)

	got, err := s.LatestVerifications([]string{"s1", "s2"})
	require.NoError(t, err)

	ids := map[string]string{}
	for _, v := range got {
		ids[v.SnapshotID] = v.TaskID
	}

	require.Equal(t, "cd", ids["s1"], "205 is cd in hexadecimal, as the task is named in the UI")
	require.Empty(t, ids["s2"])
}

func TestRecordVerificationReportsWhatItClearedAndFindsItByTask(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(mode string, ok bool, taskSeq int, when time.Time) (id, clearedSeq int64) {
		id, clearedSeq, err := s.RecordVerification(taskstore.Verification{
			SnapshotID: "s1", Source: "u@h:/home", Mode: mode, Percent: 10, StartedAt: when, FinishedAt: when,
			OK: ok, TaskSeq: taskSeq,
		}, nil)
		require.NoError(t, err)

		return id, clearedSeq
	}

	// the first result of its kind clears nothing: there is no prior one to clear
	_, cleared := rec("sample", false, 11, now)
	require.Zero(t, cleared)

	// a failure right after a failure clears nothing: the immediately prior result is still bad
	rec("sample", false, 12, now.Add(time.Minute))
	bad, cleared := rec("sample", false, 13, now.Add(2*time.Minute))
	require.Zero(t, cleared)

	// a pass right after that failure clears it
	_, cleared = rec("sample", true, 14, now.Add(3*time.Minute))
	require.Equal(t, bad, cleared, "clears 13, the immediately prior result, not 11 or 12")

	// a pass right after a pass clears nothing
	_, cleared = rec("sample", true, 15, now.Add(4*time.Minute))
	require.Zero(t, cleared)

	// a different mode bucket is unaffected by the sample failures above
	_, cleared = rec("new", true, 16, now.Add(5*time.Minute))
	require.Zero(t, cleared)

	ids, err := s.RecentlyClearedTaskIDs(now.Add(-time.Hour))
	require.NoError(t, err)
	require.Equal(t, []string{"e"}, ids, "14 is e in hexadecimal: only the task that actually cleared something")

	ids, err = s.RecentlyClearedTaskIDs(now.Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, ids, "nothing finished after a cutoff in the future")
}

func TestFailingVerificationsSinceNamesEveryModeAndRespectsDismissal(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	id, _, err := s.RecordVerification(taskstore.Verification{
		RepoID: repoA, SnapshotID: "s1", Source: "u@h:/Applications", Mode: "new", StartedAt: now, FinishedAt: now, OK: false, ErrorCount: 1,
	}, nil)
	require.NoError(t, err)

	// a sample failure is named too: one rollup now covers every mode
	sampleID, _, err := s.RecordVerification(taskstore.Verification{
		RepoID: repoA, SnapshotID: "s2", Source: "u@h:/Users", Mode: "sample", StartedAt: now, FinishedAt: now, OK: false, ErrorCount: 1,
	}, nil)
	require.NoError(t, err)

	got, err := s.FailingVerificationsSince(repoA, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, got, 2)

	require.NoError(t, s.DismissVerifications([]int64{id, sampleID}))

	got, err = s.FailingVerificationsSince(repoA, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Empty(t, got)
}

// TestFailingVerificationsSinceIsPerRepo proves the same source string failing in two different repos
// doesn't leak between them.
func TestFailingVerificationsSinceIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	rec := func(repoID string) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoID, SnapshotID: "s", Source: "u@h:/Applications", Mode: "new", StartedAt: now, FinishedAt: now, OK: false, ErrorCount: 1,
		}, nil)
		require.NoError(t, err)
	}

	rec(repoA)
	rec(repoB)

	a, err := s.FailingVerificationsSince(repoA, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, a, 1)
	require.Equal(t, repoA, a[0].RepoID)

	b, err := s.FailingVerificationsSince(repoB, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, b, 1)
	require.Equal(t, repoB, b[0].RepoID)
}

func TestLastVerificationOfSourceUsesTheSameModeBucketAsFailingVerifications(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	_, ok, err := s.LastVerificationOfSource(repoA, "u@h:/a", "sample")
	require.NoError(t, err)
	require.False(t, ok, "no verification recorded yet")

	rec := func(mode string, at time.Time) {
		_, _, err := s.RecordVerification(taskstore.Verification{
			RepoID: repoA, SnapshotID: "s", Source: "u@h:/a", Mode: mode, StartedAt: at, FinishedAt: at, OK: true,
		}, nil)
		require.NoError(t, err)
	}

	sampleTime := now.Add(-2 * time.Hour)
	rec("sample", sampleTime)

	// an hourly "new" check in between does not count toward the sample schedule's last-run
	rec("new", now.Add(-time.Hour))

	got, ok, err := s.LastVerificationOfSource(repoA, "u@h:/a", "sample")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, sampleTime, got)

	// full shares the same bucket as sample
	got, ok, err = s.LastVerificationOfSource(repoA, "u@h:/a", "full")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, sampleTime, got)

	// "new" has its own bucket
	newTime := now.Add(-time.Hour)
	got, ok, err = s.LastVerificationOfSource(repoA, "u@h:/a", "new")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, newTime, got)

	// a different source is unaffected
	_, ok, err = s.LastVerificationOfSource(repoA, "u@h:/b", "sample")
	require.NoError(t, err)
	require.False(t, ok)
}

// TestLastVerificationOfSourceIsPerRepo proves the same source string verified in two different repos
// doesn't leak between them -- a periodic verify schedule in repo A must not see repo B's run as satisfying
// its own due date.
func TestLastVerificationOfSourceIsPerRepo(t *testing.T) {
	s, _, _ := openStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	aTime := now.Add(-2 * time.Hour)

	_, _, err := s.RecordVerification(taskstore.Verification{
		RepoID: repoA, SnapshotID: "s", Source: "u@h:/a", Mode: "sample", StartedAt: aTime, FinishedAt: aTime, OK: true,
	}, nil)
	require.NoError(t, err)

	bTime := now.Add(-time.Hour)

	_, _, err = s.RecordVerification(taskstore.Verification{
		RepoID: repoB, SnapshotID: "s", Source: "u@h:/a", Mode: "sample", StartedAt: bTime, FinishedAt: bTime, OK: true,
	}, nil)
	require.NoError(t, err)

	got, ok, err := s.LastVerificationOfSource(repoA, "u@h:/a", "sample")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, aTime, got, "repo B's later run must not count as repo A's")

	got, ok, err = s.LastVerificationOfSource(repoB, "u@h:/a", "sample")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, bTime, got)
}
