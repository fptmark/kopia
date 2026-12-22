package server

import (
	"context"
	"github.com/kopia/kopia/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/notification/notifydata"
	"github.com/kopia/kopia/repo/manifest"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
)

func TestSavedWithoutID(t *testing.T) {
	saved := func(id string) *notifydata.ManifestWithError {
		r := &notifydata.ManifestWithError{Saved: true}
		r.Manifest.ID = manifest.ID(id)

		return r
	}

	require.False(t, savedWithoutID(saved("abc")), "saved with an ID is fine")
	require.True(t, savedWithoutID(saved("")), "saved without an ID is the bug")
	require.False(t, savedWithoutID(&notifydata.ManifestWithError{}), "not saved (identical to the last one, or failed) has no ID and that is fine")
}

// A snapshot taken the way the scheduler takes one must come out with its ID, or nothing can link or verify it.
func TestScheduledSnapshotKeepsItsIDAndIsVerifiedWhenThePolicyAsksForIt(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)
	s.rootctx = ctx
	s.maxParallelSnapshots = 1
	s.parallelSnapshotsChanged = sync.NewCond(&s.parallelSnapshotsMutex)

	dir := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, n), []byte("content of "+n), 0o600))
	}

	src := snapshot.SourceInfo{Host: env.Repository.ClientOptions().Hostname, UserName: env.Repository.ClientOptions().Username, Path: dir}
	sm := newSourceManager(src, s, LegacyRepoID, env.Repository)

	idle := func() {
		require.Eventually(t, func() bool { return len(s.snapVerifsFor(LegacyRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}

	snapshotIDs := func() []string {
		ms, err := snapshot.ListSnapshots(ctx, env.Repository, src)
		require.NoError(t, err)

		ids := make([]string, 0, len(ms))
		for _, m := range ms {
			ids = append(ids, string(m.ID))
		}

		return ids
	}

	// explicitly off: the snapshot is saved, nothing is verified
	setAfterSnapshotVerify(t, env, src, policy.AfterSnapshotVerifyOff, 0)
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))
	idle()

	first := snapshotIDs()
	require.Len(t, first, 1)

	got, err := h.LatestVerifications(first)
	require.NoError(t, err)
	require.Empty(t, got)

	// policy on: the next snapshot is verified, under its own ID
	require.NoError(t, os.WriteFile(filepath.Join(dir, "d.txt"), []byte("a new file"), 0o600))
	setAfterSnapshotVerify(t, env, src, policy.AfterSnapshotVerifyNew, 0)
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))

	require.Eventually(t, func() bool { return len(s.snapVerifsFor(LegacyRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)

	var second string

	for _, id := range snapshotIDs() {
		if id != first[0] {
			second = id
		}
	}

	require.NotEmpty(t, second)

	got, err = h.LatestVerifications([]string{second})
	require.NoError(t, err)
	require.Len(t, got, 1, "the snapshot taken with the setting on is verified")
	require.Equal(t, taskstore.VerifyModeNew, got[0].Mode)
	require.True(t, got[0].OK)

	// sample mode: the policy's share is read back instead
	setAfterSnapshotVerify(t, env, src, policy.AfterSnapshotVerifySample, 50)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "e.txt"), []byte("another"), 0o600))
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))
	idle()

	var third string

	for _, id := range snapshotIDs() {
		if id != first[0] && id != second {
			third = id
		}
	}

	got, err = h.LatestVerifications([]string{third})
	require.NoError(t, err)
	require.NotEmpty(t, got)
	require.Equal(t, taskstore.VerifyModeSample, got[len(got)-1].Mode)
}

// A snapshot that finds nothing changed must not save a new manifest (whatever the policy says -- the old
// "skip identical snapshots" setting is gone and ignored) -- and the task recording that run must say so, or the Tasks page shows it exactly like a snapshot
// that really did save one.
func TestIdenticalSnapshotIsSkippedAndFlaggedNoChanges(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)
	s, _, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)
	s.maxParallelSnapshots = 1
	s.parallelSnapshotsChanged = sync.NewCond(&s.parallelSnapshotsMutex)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("content of a"), 0o600))

	src := snapshot.SourceInfo{Host: env.Repository.ClientOptions().Hostname, UserName: env.Repository.ClientOptions().Username, Path: dir}
	sm := newSourceManager(src, s, LegacyRepoID, env.Repository)

	// a stored policy that still says "keep identical snapshots" must make no difference
	require.NoError(t, policy.SetPolicy(ctx, env.RepositoryWriter, src, &policy.Policy{
		RetentionPolicy: policy.RetentionPolicy{IgnoreIdenticalSnapshots: policy.NewOptionalBool(false)},
	}))
	require.NoError(t, env.RepositoryWriter.Flush(ctx))

	lastSnapshotTask := func() uitask.Info {
		tasks, _, err := s.taskmgr.QueryTasks(ctx, uitask.TaskQuery{Kind: "Snapshot", Limit: 1})
		require.NoError(t, err)
		require.NotEmpty(t, tasks)

		return tasks[0]
	}

	snapshotIDs := func() []string {
		ms, err := snapshot.ListSnapshots(ctx, env.Repository, src)
		require.NoError(t, err)

		ids := make([]string, 0, len(ms))
		for _, m := range ms {
			ids = append(ids, string(m.ID))
		}

		return ids
	}

	// first snapshot: nothing to compare against, so it's saved as usual, no "No changes" flag.
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))
	require.Len(t, snapshotIDs(), 1)
	require.NotContains(t, lastSnapshotTask().Counters, "No changes")

	// the real scheduler refreshes this between attempts (runAttempt -> refreshStatus); snapshotInternal
	// reads it to know what the previous snapshot was.
	sm.refreshStatus(ctx)

	// nothing in the directory changed: the second attempt must not save a new manifest...
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))
	require.Len(t, snapshotIDs(), 1, "no new manifest should be saved when nothing changed")

	// ...and the task recording that attempt must say so.
	task := lastSnapshotTask()
	require.Contains(t, task.Counters, "No changes")
	require.Equal(t, int64(1), task.Counters["No changes"].Value)

	// ...and the run is kept against the snapshot it proved identical, once however often it repeats.
	require.NoError(t, s.runSnapshotTask(ctx, LegacyRepoID, src, env.Repository, true, sm.snapshotInternal))
	require.Len(t, snapshotIDs(), 1)

	checks := s.snapshotChecks(ctx, LegacyRepoID, src, mustLoad(t, ctx, env, src))
	require.Len(t, checks, 1)
	require.Equal(t, snapshotIDs()[0], string(checks[0].SnapshotID))
	require.Equal(t, 2, checks[0].Checks)
}

func mustLoad(t *testing.T, ctx context.Context, env *repotesting.Environment, src snapshot.SourceInfo) []*snapshot.Manifest {
	t.Helper()

	ms, err := snapshot.ListSnapshots(ctx, env.Repository, src)
	require.NoError(t, err)

	return ms
}

// A source too small for the spot-check budget is read in full; a big one gets the same few MB however large.
func TestSpotCheckPercentKeepsTheReadAboutTheSameSize(t *testing.T) {
	sized := func(n int64) *snapshot.Manifest {
		return &snapshot.Manifest{RootEntry: &snapshot.DirEntry{DirSummary: &fs.DirectorySummary{TotalFileSize: n}}}
	}

	require.InDelta(t, 100, spotCheckPercent(sized(1<<20)), 0)
	require.InDelta(t, 100, spotCheckPercent(nil), 0)
	require.InDelta(t, 100*float64(spotCheckBytes)/float64(100<<30), spotCheckPercent(sized(100<<30)), 1e-9)
}

func TestAFailedVerifiedCheckClearsOnceTheNewestSnapshotsAreVerified(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)
	s.notifier = &recordingNotifier{}

	failedAt := time.Now().Add(-time.Hour)
	v := &verifier{srv: s, rep: env.Repository, known: map[string]verifyCheck{
		checkVerified: {Name: checkVerified, OK: false, Detail: "5 errors", CheckedAt: failedAt},
	}}

	state := func() string {
		v.mu.Lock()
		defer v.mu.Unlock()

		return v.status.State
	}

	record := func(ok bool, ago time.Duration, mode string) {
		_, _, err := h.RecordVerification(taskstore.Verification{
			SnapshotID: string(m.ID), Source: m.Source.String(), Mode: mode, Percent: 100,
			StartedAt: time.Now().Add(-ago), FinishedAt: time.Now().Add(-ago), OK: ok,
		}, nil)
		require.NoError(t, err)
	}

	// nothing verified since the failure
	v.clearIfVerified(ctx)
	require.False(t, v.known[checkVerified].OK)

	// verified before the failure only
	record(true, 2*time.Hour, taskstore.VerifyModeSample)
	v.clearIfVerified(ctx)
	require.False(t, v.known[checkVerified].OK)

	// a later verification that failed
	record(false, 30*time.Minute, taskstore.VerifyModeFull)
	v.clearIfVerified(ctx)
	require.False(t, v.known[checkVerified].OK)

	// a later one that passed
	record(true, time.Minute, taskstore.VerifyModeFull)
	v.clearIfVerified(ctx)
	require.True(t, v.known[checkVerified].OK)
	require.Equal(t, "ok", state())
}
