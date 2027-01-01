package server

import (
	"bytes"
	"context"
	"fmt"
	"github.com/kopia/kopia/internal/testutil"
	"github.com/kopia/kopia/repo/content"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/gather"
	"github.com/kopia/kopia/internal/mockfs"
	"github.com/kopia/kopia/internal/repotesting"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/snapshotfs"
	"github.com/kopia/kopia/snapshot/upload"
)

const manyFiles = 20

// manyFilesEnv has a saved snapshot of manyFiles files with different content, more than the five failures the
// old verifier stopped at.
func manyFilesEnv(t *testing.T) (context.Context, *repotesting.Environment, *snapshot.Manifest) {
	t.Helper()

	return manyFilesEnvWith(t)
}

func manyFilesEnvWith(t *testing.T, opts ...repotesting.Options) (context.Context, *repotesting.Environment, *snapshot.Manifest) {
	t.Helper()

	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant, opts...)

	live := mockfs.NewDirectory()
	d := live.AddDir("docs", 0o755)

	for i := range manyFiles {
		d.AddFile(fmt.Sprintf("f%02d.txt", i), []byte(fmt.Sprintf("file number %d with its own content, long enough to matter", i)), 0o644)
	}

	src := snapshot.SourceInfo{Host: env.Repository.ClientOptions().Hostname, UserName: env.Repository.ClientOptions().Username, Path: "/data"}

	m, err := upload.NewUploader(env.RepositoryWriter).Upload(ctx, live, nil, src)
	require.NoError(t, err)

	_, err = snapshot.SaveSnapshot(ctx, env.RepositoryWriter, m)
	require.NoError(t, err)
	require.NoError(t, env.RepositoryWriter.Flush(ctx))

	return ctx, env, m
}

func rootOf(t *testing.T, env *repotesting.Environment, m *snapshot.Manifest) []treeRoot {
	t.Helper()

	root, err := snapshotfs.SnapshotRoot(env.Repository, m)
	require.NoError(t, err)

	return []treeRoot{{Path: m.Source.Path, Entry: root}}
}

func blobMapOf(ctx context.Context, t *testing.T, env *repotesting.Environment) map[blob.ID]blob.Metadata {
	t.Helper()

	bm, err := blob.ReadBlobMap(ctx, env.RootStorage())
	require.NoError(t, err)

	return bm
}

func packIDs(ctx context.Context, t *testing.T, env *repotesting.Environment) []blob.ID {
	t.Helper()

	var packs []blob.ID

	require.NoError(t, env.RootStorage().ListBlobs(ctx, "p", func(bm blob.Metadata) error {
		packs = append(packs, bm.BlobID)

		return nil
	}))
	require.NotEmpty(t, packs)

	return packs
}

func TestVerifyTreesPassesOnAHealthySnapshot(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)

	res := verifyTrees(ctx, env.Repository, rootOf(t, env, m), snapVerifyOptions{Percent: 100, BlobMap: blobMapOf(ctx, t, env), ExpectedFiles: manyFiles})

	require.Zero(t, res.Errors, "%v", res.Failures)
	require.EqualValues(t, manyFiles, res.Total, "the total progress is measured against")
	require.EqualValues(t, manyFiles, res.Files)
	require.EqualValues(t, manyFiles, res.ReadFiles)
	require.Positive(t, res.ReadBytes)
}

func TestVerifyTreesReportsEveryLostFileWithItsPath(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)

	for _, id := range packIDs(ctx, t, env) {
		require.NoError(t, env.RootStorage().DeleteBlob(ctx, id))
	}

	res := verifyTrees(ctx, env.Repository, rootOf(t, env, m), snapVerifyOptions{Percent: 100, BlobMap: blobMapOf(ctx, t, env)})

	require.EqualValues(t, manyFiles, res.Errors, "no limit on the failures counted")
	require.Len(t, res.Failures, manyFiles)

	var paths []string
	for _, f := range res.Failures {
		paths = append(paths, f.Path)
		require.Contains(t, f.Error, "missing from storage")
	}

	sort.Strings(paths)
	require.Equal(t, "/data/docs/f00.txt", paths[0])
	require.Equal(t, "/data/docs/f19.txt", paths[manyFiles-1])
}

// TestVerifyTreesChecksPackLiveWhenBlobMapMisses covers the fix for a real, confirmed false-positive:
// BlobMap is a one-time snapshot taken before a run that can take a long time, and Maintenance can
// legitimately repack content into a new blob while the run is still in progress -- which a miss against
// that stale snapshot alone cannot tell apart from the blob actually being gone. BlobReader re-checks live
// before reporting a real failure; without it (nil), a miss is still reported immediately, same as before.
func TestVerifyTreesChecksPackLiveWhenBlobMapMisses(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)

	bm := blobMapOf(ctx, t, env)

	// simulate BlobMap having gone stale: a real pack blob this snapshot's content actually lives in is
	// still really there, but missing from this one-time snapshot of the listing, as if it had been written
	// (by a concurrent Maintenance repack) after BlobMap was captured.
	delete(bm, packIDs(ctx, t, env)[0])

	withoutLiveRecheck := verifyTrees(ctx, env.Repository, rootOf(t, env, m), snapVerifyOptions{Percent: 100, BlobMap: bm})
	require.Positive(t, withoutLiveRecheck.Errors, "a BlobMap miss with no BlobReader reports missing immediately, same as before this fix")
	require.Contains(t, withoutLiveRecheck.Failures[0].Error, "missing from storage")

	withLiveRecheck := verifyTrees(ctx, env.Repository, rootOf(t, env, m), snapVerifyOptions{Percent: 100, BlobMap: bm, BlobReader: env.RootStorage()})
	require.Zero(t, withLiveRecheck.Errors, "%v", withLiveRecheck.Failures)
}

func TestVerifyTreesFindsDataThatCannotBeReadBack(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)

	// damage bytes all through every pack, so the blobs are there with the right length but the data is wrong
	for _, id := range packIDs(ctx, t, env) {
		var b gather.WriteBuffer

		require.NoError(t, env.RootStorage().GetBlob(ctx, id, 0, -1, &b))

		data := append([]byte(nil), b.ToByteSlice()...)
		for i := 0; i < len(data); i += 50 {
			data[i] ^= 0xff
		}

		require.NoError(t, env.RootStorage().PutBlob(ctx, id, gather.FromSlice(data), blob.PutOptions{}))
		b.Close()
	}

	// a second connection has no cached copy of the data, as the server has after a restart
	other := env.MustConnectOpenAnother(t)

	root, err := snapshotfs.SnapshotRoot(other, m)
	require.NoError(t, err)

	res := verifyTrees(ctx, other, []treeRoot{{Path: m.Source.Path, Entry: root}}, snapVerifyOptions{Percent: 100, BlobMap: blobMapOf(ctx, t, env)})
	require.Positive(t, res.Errors)
	require.NotEmpty(t, res.Failures[0].Path)
}

func TestVerifyTreesWithoutAReadStillChecksTheStorageListing(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)

	packs := packIDs(ctx, t, env)
	require.NoError(t, env.RootStorage().DeleteBlob(ctx, packs[0]))

	res := verifyTrees(ctx, env.Repository, rootOf(t, env, m), snapVerifyOptions{Percent: 0.0001, BlobMap: blobMapOf(ctx, t, env)})
	require.Positive(t, res.Errors)
	require.EqualValues(t, res.Errors, len(res.Failures))
}

// TestVerifyTreesComparesAgainstTheLiveFileWhenConfigured covers folding the old, separate, once-a-day
// "restore" check into the percent-based read-back: whatever file checkFile already reads back from the
// repository, it also compares against the live file at the same path when LiveRoot is set.
func TestVerifyTreesComparesAgainstTheLiveFileWhenConfigured(t *testing.T) {
	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

	live := mockfs.NewDirectory()
	live.AddFile("a.txt", []byte("alpha content, long enough to matter"), 0o644)
	live.AddFile("b.txt", []byte("bravo content, long enough to matter"), 0o644)
	live.AddFile("c.txt", []byte("charlie content, long enough to matter"), 0o644)

	src := snapshot.SourceInfo{Host: env.Repository.ClientOptions().Hostname, UserName: env.Repository.ClientOptions().Username, Path: "/data"}

	m, err := upload.NewUploader(env.RepositoryWriter).Upload(ctx, live, nil, src)
	require.NoError(t, err)
	require.NoError(t, env.RepositoryWriter.Flush(ctx))

	root, err := snapshotfs.SnapshotRoot(env.Repository, m)
	require.NoError(t, err)

	roots := []treeRoot{{Path: "/data", Entry: root}}
	opts := func() snapVerifyOptions { return snapVerifyOptions{Percent: 100, LiveRoot: live, RootPath: "/data"} }

	// nothing has changed: every file compares equal, no failures
	res := verifyTrees(ctx, env.Repository, roots, opts())
	require.Zero(t, res.Errors, "%v", res.Failures)
	require.EqualValues(t, 3, res.ReadFiles)

	// a live file that changed since the snapshot (different size) isn't comparable -- skipped, not failed
	live.Remove("a.txt")
	live.AddFile("a.txt", []byte("a completely different, longer alpha content now"), 0o644)
	res = verifyTrees(ctx, env.Repository, roots, opts())
	require.Zero(t, res.Errors, "a changed live file is skipped, not failed: %v", res.Failures)

	// a live file tampered with but left the same size (and so, in mockfs, the same modtime too): a real mismatch
	live.Remove("b.txt")
	live.AddFile("b.txt", []byte("BRAVO CONTENT, long enough to matter"), 0o644) // same length as the original
	res = verifyTrees(ctx, env.Repository, roots, opts())
	require.EqualValues(t, 1, res.Errors)
	require.Contains(t, res.Failures[0].Path, "b.txt")
	require.Contains(t, res.Failures[0].Error, "differs from the live file")

	// restore it so only the next scenario's file is the one under test
	live.Remove("b.txt")
	live.AddFile("b.txt", []byte("bravo content, long enough to matter"), 0o644)

	// the live file is gone entirely: also skipped, not failed
	live.Remove("c.txt")
	res = verifyTrees(ctx, env.Repository, roots, opts())
	require.Zero(t, res.Errors, "a missing live file is skipped, not failed: %v", res.Failures)
}

func TestVerifyNewContentsChecksOnlyWhatTheWindowWrote(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	dr := env.Repository.(repo.DirectRepository)

	now := time.Now()

	all, err := verifyNewContents(ctx, dr, now.Add(-time.Hour), now.Add(time.Hour), nil)
	require.NoError(t, err)
	require.Zero(t, all.Errors, "%v", all.Failures)
	require.Positive(t, all.Files)
	require.Equal(t, all.Files, all.ReadFiles)
	require.Equal(t, all.Files, all.Total, "every content that was listed was checked")

	// a window long before the snapshot wrote nothing
	none, err := verifyNewContents(ctx, dr, now.Add(-72*time.Hour), now.Add(-48*time.Hour), nil)
	require.NoError(t, err)
	require.Zero(t, none.Files)

	for _, id := range packIDs(ctx, t, env) {
		require.NoError(t, env.RootStorage().DeleteBlob(ctx, id))
	}

	bad, err := verifyNewContents(ctx, dr, now.Add(-time.Hour), now.Add(time.Hour), nil)
	require.NoError(t, err)
	require.Positive(t, bad.Errors)
	require.Contains(t, bad.Failures[0].Path, "pack ")

	_ = m
}

// TestEnsureBaselineVerifiedQueuesASampleVerifyThroughTheSharedPath covers the deep health check's baseline
// read going through the exact same path manual/post-snapshot/scheduled Verify already share
// (runQueuedVerifyOnce), instead of a private reimplementation -- so it's visible to the collision guard
// and shows up as a real, task-tracked Verify.
func TestEnsureBaselineVerifiedQueuesASampleVerifyThroughTheSharedPath(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)

	v := &verifier{id: testRepoID, srv: s, rep: env.Repository}

	v.ensureBaselineVerified(ctx, map[snapshot.SourceInfo]*snapshot.Manifest{m.Source: m})

	got, err := h.LatestVerifications([]string{string(m.ID)})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, taskstore.VerifyModeSample, got[0].Mode)
	require.True(t, got[0].OK)
	require.Positive(t, got[0].TaskSeq, "went through the real task-tracked path, visible to the collision guard")

	// a source already verified (any mode but new) within the window is left alone, not re-verified again
	v.ensureBaselineVerified(ctx, map[snapshot.SourceInfo]*snapshot.Manifest{m.Source: m})

	again, err := h.LatestVerifications([]string{string(m.ID)})
	require.NoError(t, err)
	require.Len(t, again, 1, "already covered within the window: no second verify queued")
	require.Equal(t, got[0].ID, again[0].ID)
}

func TestSnapshotVerifyTaskRecordsTheResultAndEveryFailure(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)

	waitIdle := func() {
		require.Eventually(t, func() bool { return len(s.snapVerifsFor(testRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}

	require.True(t, s.startSnapshotVerify(ctx, testRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
	waitIdle()

	got, err := h.LatestVerifications([]string{string(m.ID)})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.True(t, got[0].OK)
	require.EqualValues(t, manyFiles, got[0].Files)
	require.Positive(t, got[0].TaskSeq)

	for _, id := range packIDs(ctx, t, env) {
		require.NoError(t, env.RootStorage().DeleteBlob(ctx, id))
	}

	require.True(t, s.startSnapshotVerify(ctx, testRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
	waitIdle()

	got, err = h.LatestVerifications([]string{string(m.ID)})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.False(t, got[0].OK)
	require.EqualValues(t, manyFiles, got[0].ErrorCount)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/snapshots/verifications/x/failures", http.NoBody)
	req = mux.SetURLVars(req, map[string]string{"id": fmt.Sprint(got[0].ID)})

	res, aerr := handleVerificationFailures(ctx, requestContext{w: httptest.NewRecorder(), req: req, srv: s})
	require.Nil(t, aerr)
	require.Len(t, res.(*verificationFailuresResponse).Failures, manyFiles)

	// the same verification cannot be queued twice at once
	reg := s.snapVerifsFor(testRepoID)
	reg.mu.Lock()
	reg.running = map[string]*runningVerify{string(m.ID) + "/full": {SnapshotID: string(m.ID), Mode: taskstore.VerifyModeFull}}
	reg.mu.Unlock()

	require.False(t, s.startSnapshotVerify(ctx, testRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
}

// TestVerifyRegistryKeyDistinguishesSamplePercent is the registry's own test for a bug found 2026-11-15: a
// 5% sample request was silently skipped ("already queued or running") because it collided in the registry
// with an unrelated 10% sample already running for the same snapshot -- the two check a different amount of
// the snapshot, so one must not be treated as a duplicate of the other. Full-mode dedup (one key per
// snapshot, any percent is always 100) is unaffected and still covered by the test above.
func TestVerifyRegistryKeyDistinguishesSamplePercent(t *testing.T) {
	var g snapVerifyRegistry

	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeSample, Percent: 10}))
	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeSample, Percent: 5}))
	require.False(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeSample, Percent: 10}))
	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeFull, Percent: 100}))
	require.False(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeFull, Percent: 100}))
	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Mode: taskstore.VerifyModeNew, Percent: 100}))
}

// TestHandleSourceVerificationsReportsTheLatestRegardlessOfSnapshot is the API's own test for the Sources
// page's "Last verify" column (built 2026-11-15): it must answer "when was this source last verified at
// all," not silently report "never" just because the source has since taken a newer snapshot than the one
// that was actually checked.
func TestHandleSourceVerificationsReportsTheLatestRegardlessOfSnapshot(t *testing.T) {
	s, h, _ := newHistoryServer(t)

	_, _, err := h.RecordVerification(taskstore.Verification{
		SnapshotID: "old-snap", Source: "u@h:/a", Mode: taskstore.VerifyModeSample, Percent: 10,
		StartedAt: time.Now(), FinishedAt: time.Now(), OK: true,
	}, nil)
	require.NoError(t, err)

	rc := rcFor(s, http.MethodPost, "/api/v1/sources/verifications", `{"sources":["u@h:/a","u@h:/b"]}`, nil)

	res, aerr := handleSourceVerifications(context.Background(), rc)
	require.Nil(t, aerr)

	got := res.(*sourceVerificationsResponse)
	require.Len(t, got.Verifications, 1)
	require.Equal(t, "u@h:/a", got.Verifications[0].Source)
	require.Equal(t, "old-snap", got.Verifications[0].SnapshotID)

	// a source with no verification at all, or a server with no connection, reports an empty list, not an error
	empty := rcFor(s, http.MethodPost, "/api/v1/sources/verifications", `{"sources":["u@h:/none"]}`, nil)
	res, aerr = handleSourceVerifications(context.Background(), empty)
	require.Nil(t, aerr)
	require.Empty(t, res.(*sourceVerificationsResponse).Verifications)

	_, aerr = handleSourceVerifications(context.Background(), requestContext{srv: &Server{}})
	require.NotNil(t, aerr)
}

// setAfterSnapshotVerify sets SchedulingPolicy.AfterSnapshotVerify/Percent on src, the same per-source policy
// field the Snapshot schedule tab edits.
func setAfterSnapshotVerify(t *testing.T, env *repotesting.Environment, src snapshot.SourceInfo, mode string, percent float64) {
	t.Helper()

	require.NoError(t, policy.SetPolicy(context.Background(), env.RepositoryWriter, src, &policy.Policy{
		SchedulingPolicy: policy.SchedulingPolicy{AfterSnapshotVerify: mode, AfterSnapshotVerifyPercent: percent},
	}))
	require.NoError(t, env.RepositoryWriter.Flush(context.Background()))
}

func TestNewlyWrittenDataIsReadBackAfterASnapshotWhenThePolicyAsksForIt(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)

	idle := func() {
		require.Eventually(t, func() bool { return len(s.snapVerifsFor(testRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}

	recorded := func() []taskstore.Verification {
		got, err := h.LatestVerifications([]string{string(m.ID)})
		require.NoError(t, err)

		return got
	}

	// explicitly off: nothing happens, whatever the outcome of the snapshot
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyOff, 0)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, true, nil)
	idle()
	require.Empty(t, recorded())

	// on, and the snapshot was never saved at all (no manifest ID): nothing to read back, error or not
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyNew, 0)
	unsaved := *m
	unsaved.ID = ""
	s.verifyNewData(ctx, testRepoID, env.Repository, &unsaved, false, nil)
	idle()
	require.Empty(t, recorded())

	// on, and the manifest WAS saved, but the run errored afterward (e.g. a stall applying retention) --
	// the new data is real and still gets checked; the run's own error doesn't erase that.
	s.verifyNewData(ctx, testRepoID, env.Repository, m, true, errTest)
	idle()

	got := recorded()
	require.Len(t, got, 1, "saved data is still verified even though the run went on to error")
	require.Equal(t, taskstore.VerifyModeNew, got[0].Mode)
	require.True(t, got[0].OK)
	require.Positive(t, got[0].Files)

	// on, in sample mode: the share the policy names is read back instead
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifySample, 50)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, true, nil)
	idle()

	got = recorded() // the new-data result from above stays beside the sample one (one slot each, see
	// LatestVerifications)
	require.Len(t, got, 2)
	require.Equal(t, taskstore.VerifyModeSample, got[1].Mode)
	require.InDelta(t, 50, got[1].Percent, 0.01)

	// explicitly off again: no further verification, even though a policy was set before
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyOff, 0)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, true, nil)
	idle()
	require.Len(t, recorded(), 2, "still just the two from before -- off means off")
}

// TestSkippedIdenticalSnapshotStillVerifiesEveryMode covers the case the snapshot was attempted successfully
// but nothing changed, so nothing was saved (caller passes the existing/previous manifest, which has a real
// ID, and saved=false): every mode -- "new" included -- still re-checks that existing snapshot rather than
// skipping. "new" mode's own window is fixed to that snapshot's own StartTime/EndTime, so repeating it stays
// cheap and bounded no matter how long the source goes without changing, and it's what lets a save whose own
// verify got interrupted (see verifyNewData's saved/snapshotErr handling) get picked up again by the very
// next run instead of being lost for good.
func TestSkippedIdenticalSnapshotStillVerifiesEveryMode(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)

	idle := func() {
		require.Eventually(t, func() bool { return len(s.snapVerifsFor(testRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}
	recorded := func() []taskstore.Verification {
		got, err := h.LatestVerifications([]string{string(m.ID)})
		require.NoError(t, err)

		return got
	}

	// "new" mode re-checks the same existing snapshot's own window instead of skipping
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyNew, 0)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, false, nil)
	idle()

	got := recorded()
	require.Len(t, got, 1)
	require.Equal(t, taskstore.VerifyModeNew, got[0].Mode)

	// "full" still re-checks the existing, unchanged snapshot
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyFull, 0)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, false, nil)
	idle()

	got = recorded() // the new-mode result from above stays beside the full one (one slot each)
	require.Len(t, got, 2)
	require.Equal(t, taskstore.VerifyModeFull, got[1].Mode)

	// "sample" too (LatestVerifications keeps one full-or-sample result per snapshot, so this replaces "full")
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifySample, 50)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, false, nil)
	idle()

	got = recorded()
	require.Len(t, got, 2)
	require.Equal(t, taskstore.VerifyModeSample, got[1].Mode)

	// a genuine failure still suppresses all of this, skip or not
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyFull, 0)
	s.verifyNewData(ctx, testRepoID, env.Repository, m, false, errTest)
	idle()
	require.Len(t, recorded(), 2, "still just the two from before -- the error suppressed this one")
}

func TestVerifiedCheckFailsForADayAfterABadReadBack(t *testing.T) {
	s, h, _ := newHistoryServer(t)
	v := &verifier{id: testRepoID, srv: s}

	_, ok := v.verifiedCheck()
	require.False(t, ok, "no results: no row")

	rec := func(mode string, good bool) {
		_, _, err := h.RecordVerification(taskstore.Verification{
			RepoID: testRepoID, SnapshotID: "s", Source: "u@h:/x", Mode: mode, StartedAt: time.Now(), FinishedAt: time.Now(), OK: good,
		}, nil)
		require.NoError(t, err)
	}

	rec(taskstore.VerifyModeNew, true)

	c, ok := v.verifiedCheck()
	require.True(t, ok)
	require.True(t, c.OK)
	require.Contains(t, c.Detail, "1 read-backs")

	// a sample verification counts toward the same rollup as a new-data one -- one merged check, any mode
	rec(taskstore.VerifyModeSample, false)

	c, _ = v.verifiedCheck()
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "1 of 2")
}

func TestVerifiedCheckNamesTheFailingSourceAndLinksItsFailures(t *testing.T) {
	s, h, _ := newHistoryServer(t)
	v := &verifier{id: testRepoID, srv: s}

	id, _, err := h.RecordVerification(taskstore.Verification{
		RepoID: testRepoID, SnapshotID: "s1", Source: "u@h:/Applications", Mode: taskstore.VerifyModeNew,
		StartedAt: time.Now(), FinishedAt: time.Now(), OK: false, ErrorCount: 3, Files: 10,
	}, []taskstore.VerificationFailure{{Path: "/a", Error: "bad"}})
	require.NoError(t, err)

	c, ok := v.verifiedCheck()
	require.True(t, ok)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "/Applications", "names the source, not just a count")
	require.Equal(t, id, c.VerificationID, "links the one failure for drill-down")
	require.EqualValues(t, 3, c.FailureCount)
	require.Equal(t, []serverapi.VerifyFailure{{Path: "/a", Error: "bad"}}, c.Failures)
	require.Equal(t, []snapshot.SourceInfo{{Host: "h", UserName: "u", Path: "/Applications"}}, c.Sources, "feeds the Tasks page's Src chip the same way the other checks do")

	// a second failing source: still named, but no single verification to link to
	_, _, err = h.RecordVerification(taskstore.Verification{
		RepoID: testRepoID, SnapshotID: "s2", Source: "u@h:/Users/mark", Mode: taskstore.VerifyModeNew,
		StartedAt: time.Now(), FinishedAt: time.Now(), OK: false, ErrorCount: 1,
	}, nil)
	require.NoError(t, err)

	c, ok = v.verifiedCheck()
	require.True(t, ok)
	require.Contains(t, c.Detail, "/Applications")
	require.Contains(t, c.Detail, "/Users/mark")
	require.Zero(t, c.VerificationID, "no single source to link to with two failing")
	require.Len(t, c.Sources, 2)
}

// With no verify configured at all, a saved snapshot still gets the small automatic spot check -- a sample, not
// the new-data read-back -- so every source and target is checked without anyone setting anything.
func TestNothingConfiguredStillSpotChecksTheSnapshot(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)
	installTestRepo(s, env.Repository)

	s.verifyNewData(ctx, testRepoID, env.Repository, m, true, nil)
	require.Eventually(t, func() bool { return len(s.snapVerifsFor(testRepoID).list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)

	got, err := h.LatestVerifications([]string{string(m.ID)})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, taskstore.VerifyModeSample, got[0].Mode)
	require.True(t, got[0].OK)
}

// A read-back must ask the target, not a copy of the data this machine already holds: after a first verify has
// read (and so cached) every file, damaging the stored data must still make the next one fail.
func TestVerifyReadsTheTargetNotTheCache(t *testing.T) {
	// the test repository has no data cache unless asked for one
	ctx, env, m := manyFilesEnvWith(t, repotesting.Options{ConnectOptions: func(o *repo.ConnectOptions) {
		o.CachingOptions = content.CachingOptions{
			CacheDirectory:         testutil.TempDirectory(t),
			ContentCacheSizeBytes:  100 << 20,
			MetadataCacheSizeBytes: 100 << 20,
		}
	}})
	rep := env.Repository

	root, err := snapshotfs.SnapshotRoot(rep, m)
	require.NoError(t, err)

	roots := []treeRoot{{Path: m.Source.Path, Entry: root}}
	opts := func() snapVerifyOptions { return snapVerifyOptions{Percent: 100, BlobMap: blobMapOf(ctx, t, env)} }

	first := verifyTrees(ctx, rep, roots, opts())
	require.Zero(t, first.Errors, "%v", first.Failures)

	for _, id := range packIDs(ctx, t, env) {
		var data gather.WriteBuffer

		require.NoError(t, env.RootStorage().GetBlob(ctx, id, 0, -1, &data))

		damaged := bytes.Repeat([]byte{0xAB}, data.Length()) // same size, so the blob listing still looks right
		data.Close()

		require.NoError(t, env.RootStorage().PutBlob(ctx, id, gather.FromSlice(damaged), blob.PutOptions{}))
	}

	second := verifyTrees(ctx, rep, roots, opts())
	require.Positive(t, second.Errors, "damaged data on the target must fail the verify even though it was read before")
}

// The "data it added" read-back asks the target too: damaged data fails it even after a first pass cached it.
func TestVerifyNewContentsReadsTheTargetNotTheCache(t *testing.T) {
	ctx, env, _ := manyFilesEnvWith(t, repotesting.Options{ConnectOptions: func(o *repo.ConnectOptions) {
		o.CachingOptions = content.CachingOptions{
			CacheDirectory:         testutil.TempDirectory(t),
			ContentCacheSizeBytes:  100 << 20,
			MetadataCacheSizeBytes: 100 << 20,
		}
	}})
	dr := env.Repository.(repo.DirectRepository)
	now := time.Now()

	first, err := verifyNewContents(ctx, dr, now.Add(-time.Hour), now.Add(time.Hour), nil)
	require.NoError(t, err)
	require.Zero(t, first.Errors, "%v", first.Failures)

	for _, id := range packIDs(ctx, t, env) {
		var data gather.WriteBuffer

		require.NoError(t, env.RootStorage().GetBlob(ctx, id, 0, -1, &data))

		damaged := bytes.Repeat([]byte{0xAB}, data.Length())
		data.Close()

		require.NoError(t, env.RootStorage().PutBlob(ctx, id, gather.FromSlice(damaged), blob.PutOptions{}))
	}

	second, err := verifyNewContents(ctx, dr, now.Add(-time.Hour), now.Add(time.Hour), nil)
	require.NoError(t, err)
	require.Positive(t, second.Errors)
}

// A verify asks the target for the folders as well as the files, so damage to a folder's stored data is found even
// after the folder was read once; only the automatic spot check after a snapshot uses the listing cache.
func TestVerifyReadsFolderListingsFromTheTargetUnlessToldNotTo(t *testing.T) {
	ctx, env, m := manyFilesEnvWith(t, repotesting.Options{ConnectOptions: func(o *repo.ConnectOptions) {
		o.CachingOptions = content.CachingOptions{
			CacheDirectory:         testutil.TempDirectory(t),
			ContentCacheSizeBytes:  100 << 20,
			MetadataCacheSizeBytes: 100 << 20,
		}
	}})
	rep := env.Repository

	root, err := snapshotfs.SnapshotRoot(rep, m)
	require.NoError(t, err)

	roots := []treeRoot{{Path: m.Source.Path, Entry: root}}
	opts := func(cached bool) snapVerifyOptions {
		return snapVerifyOptions{Percent: 100, CachedListings: cached, BlobMap: blobMapOf(ctx, t, env)}
	}

	// reading the folders once leaves them in the listing cache
	warm := verifyTrees(ctx, rep, roots, opts(true))
	require.Zero(t, warm.Errors, "%v", warm.Failures)

	// damage only the packs that hold folder listings
	damaged := 0

	require.NoError(t, env.RootStorage().ListBlobs(ctx, "q", func(bm blob.Metadata) error {
		var data gather.WriteBuffer
		defer data.Close()

		require.NoError(t, env.RootStorage().GetBlob(ctx, bm.BlobID, 0, -1, &data))
		require.NoError(t, env.RootStorage().PutBlob(ctx, bm.BlobID, gather.FromSlice(bytes.Repeat([]byte{0xAB}, data.Length())), blob.PutOptions{}))

		damaged++

		return nil
	}))
	require.Positive(t, damaged, "the snapshot has folder listings stored in their own packs")

	cached := verifyTrees(ctx, rep, roots, opts(true))
	require.Zero(t, cached.Errors, "the listing cache answered, as it is allowed to for the automatic spot check")

	fresh := verifyTrees(ctx, rep, roots, opts(false))
	require.Positive(t, fresh.Errors, "damaged folder data on the target must fail a verify even though the folders were read before")
}

func autoVerify(snap, source, mode string, percent float64, at time.Time) *runningVerify {
	return &runningVerify{SnapshotID: snap, Source: source, Mode: mode, Percent: percent, State: "queued", SnapshotTime: at, automatic: true}
}

// TestVerifyRegistryKeepsOneCheckPerSnapshot is the 2027-01-01 "duplicate waiting verifies" bug: after a
// catch-up the Tasks page listed the data-it-added check and a 30% sample of the same snapshot side by side.
// A stronger check replaces a weaker automatic one that is still waiting, and a weaker automatic one is not
// added behind a stronger one.
func TestVerifyRegistryKeepsOneCheckPerSnapshot(t *testing.T) {
	var g snapVerifyRegistry

	now := time.Now()

	newData := autoVerify("s1", "u@h:/home", taskstore.VerifyModeNew, 100, now)
	require.True(t, g.add(newData))

	// the scheduled 30% sample of the same snapshot takes the waiting new-data check's place
	sample := &runningVerify{SnapshotID: "s1", Source: "u@h:/home", Mode: taskstore.VerifyModeSample, Percent: 30, State: "queued", SnapshotTime: now}
	require.True(t, g.add(sample))
	require.True(t, newData.canceled)
	require.False(t, sample.canceled)

	// a weaker automatic check behind it is not worth queuing; neither is one of the same strength
	require.False(t, g.add(autoVerify("s1", "u@h:/home", taskstore.VerifyModeNew, 100, now)))
	require.False(t, g.add(autoVerify("s1", "u@h:/home", taskstore.VerifyModeSample, 30, now)))

	// but somebody asking for a weaker one by hand still gets it
	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Source: "u@h:/home", Mode: taskstore.VerifyModeSample, Percent: 10, State: "queued", SnapshotTime: now}))
}

func TestVerifyRegistryNeverDropsARequestedOrRunningCheck(t *testing.T) {
	var g snapVerifyRegistry

	now := time.Now()

	running := autoVerify("s1", "u@h:/a", taskstore.VerifyModeNew, 100, now)
	running.State = "running"
	require.True(t, g.add(running))

	requested := &runningVerify{SnapshotID: "s2", Source: "u@h:/a", Mode: taskstore.VerifyModeSample, Percent: 5, State: "queued", SnapshotTime: now.Add(-time.Hour)}
	require.True(t, g.add(requested))

	// a full check of the running one's snapshot queues behind it; neither is dropped
	require.True(t, g.add(&runningVerify{SnapshotID: "s1", Source: "u@h:/a", Mode: taskstore.VerifyModeFull, Percent: 100, State: "queued", SnapshotTime: now}))
	require.False(t, running.canceled)

	// a newer snapshot of the source does not drop a check somebody asked for
	require.True(t, g.add(autoVerify("s3", "u@h:/a", taskstore.VerifyModeSample, 5, now.Add(time.Hour))))
	require.False(t, requested.canceled)
}

func TestVerifyRegistryDropsAWaitingCheckOfAnOlderSnapshot(t *testing.T) {
	var g snapVerifyRegistry

	now := time.Now()

	older := autoVerify("old", "u@h:/a", taskstore.VerifyModeSample, 5, now.Add(-time.Hour))
	otherSource := autoVerify("b1", "u@h:/b", taskstore.VerifyModeSample, 5, now.Add(-time.Hour))
	full := autoVerify("old2", "u@h:/a", taskstore.VerifyModeFull, 100, now.Add(-2*time.Hour))

	require.True(t, g.add(older))
	require.True(t, g.add(otherSource))
	require.True(t, g.add(full))
	require.True(t, g.add(autoVerify("new", "u@h:/a", taskstore.VerifyModeSample, 5, now)))

	require.True(t, older.canceled, "a newer snapshot of the same source was taken")
	require.False(t, otherSource.canceled, "another source is not affected")
	require.False(t, full.canceled, "a full check is never dropped for a newer snapshot")
}

func TestAlreadyVerifiedNew(t *testing.T) {
	s, h, _ := newHistoryServer(t)
	m := &snapshot.Manifest{ID: "snap1"}

	require.False(t, s.alreadyVerifiedNew("nas", m))

	rec := func(ok bool, repoID string) {
		t.Helper()

		_, _, err := h.RecordVerification(taskstore.Verification{
			RepoID: repoID, SnapshotID: "snap1", Source: "u@h:/a", Mode: taskstore.VerifyModeNew, Percent: 100,
			StartedAt: time.Now(), FinishedAt: time.Now(), OK: ok,
		}, nil)
		require.NoError(t, err)
	}

	rec(true, "other")
	require.False(t, s.alreadyVerifiedNew("nas", m), "another target's verification does not count")

	rec(false, "nas")
	require.False(t, s.alreadyVerifiedNew("nas", m), "a failed one does not count")

	rec(true, "nas")
	require.True(t, s.alreadyVerifiedNew("nas", m))
}
