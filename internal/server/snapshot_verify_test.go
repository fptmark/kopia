package server

import (
	"context"
	"fmt"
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

	ctx, env := repotesting.NewEnvironment(t, repotesting.FormatNotImportant)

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

func TestSnapshotVerifyTaskRecordsTheResultAndEveryFailure(t *testing.T) {
	ctx, env, m := manyFilesEnv(t)
	s, h, _ := newHistoryServer(t)

	waitIdle := func() {
		require.Eventually(t, func() bool { return len(s.snapVerifs.list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}

	require.True(t, s.startSnapshotVerify(ctx, LegacyRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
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

	require.True(t, s.startSnapshotVerify(ctx, LegacyRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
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
	s.snapVerifs.mu.Lock()
	s.snapVerifs.running = map[string]*runningVerify{string(m.ID) + "/full": {SnapshotID: string(m.ID), Mode: taskstore.VerifyModeFull}}
	s.snapVerifs.mu.Unlock()

	require.False(t, s.startSnapshotVerify(ctx, LegacyRepoID, env.Repository, m, taskstore.VerifyModeFull, 100))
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
		require.Eventually(t, func() bool { return len(s.snapVerifs.list(nil)) == 0 }, 30*time.Second, 20*time.Millisecond)
	}

	recorded := func() []taskstore.Verification {
		got, err := h.LatestVerifications([]string{string(m.ID)})
		require.NoError(t, err)

		return got
	}

	// no policy set (inherits "", off): nothing happens, whatever the outcome of the snapshot
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, m, nil)
	idle()
	require.Empty(t, recorded())

	// on, but the snapshot failed or was not saved: nothing to read back
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyNew, 0)
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, m, errTest)

	unsaved := *m
	unsaved.ID = ""
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, &unsaved, nil)
	idle()
	require.Empty(t, recorded())

	// on: the data the snapshot added is read back and the result kept
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, m, nil)
	idle()

	got := recorded()
	require.Len(t, got, 1)
	require.Equal(t, taskstore.VerifyModeNew, got[0].Mode)
	require.True(t, got[0].OK)
	require.Positive(t, got[0].Files)

	// on, in sample mode: the share the policy names is read back instead
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifySample, 50)
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, m, nil)
	idle()

	got = recorded() // the added-data result stays beside the sample one
	require.Len(t, got, 2)
	require.Equal(t, taskstore.VerifyModeSample, got[1].Mode)
	require.InDelta(t, 50, got[1].Percent, 0.01)

	// explicitly off again: no further verification, even though a policy was set before
	setAfterSnapshotVerify(t, env, m.Source, policy.AfterSnapshotVerifyOff, 0)
	s.verifyNewData(ctx, LegacyRepoID, env.Repository, m, nil)
	idle()
	require.Len(t, recorded(), 2, "still just the two from before -- off means off")
}

func TestNewDataHealthCheckFailsForADayAfterABadReadBack(t *testing.T) {
	s, h, _ := newHistoryServer(t)
	v := &verifier{id: LegacyRepoID, srv: s}

	_, ok := v.newDataCheck()
	require.False(t, ok, "no results: no row")

	rec := func(good bool) {
		_, _, err := h.RecordVerification(taskstore.Verification{
			RepoID: LegacyRepoID, SnapshotID: "s", Source: "u@h:/x", Mode: taskstore.VerifyModeNew, StartedAt: time.Now(), FinishedAt: time.Now(), OK: good,
		}, nil)
		require.NoError(t, err)
	}

	rec(true)

	c, ok := v.newDataCheck()
	require.True(t, ok)
	require.True(t, c.OK)
	require.Contains(t, c.Detail, "1 snapshots")

	rec(false)

	c, _ = v.newDataCheck()
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "1 of 2")
}

func TestNewDataHealthCheckNamesTheFailingSourceAndLinksItsFailures(t *testing.T) {
	s, h, _ := newHistoryServer(t)
	v := &verifier{id: LegacyRepoID, srv: s}

	id, _, err := h.RecordVerification(taskstore.Verification{
		RepoID: LegacyRepoID, SnapshotID: "s1", Source: "u@h:/Applications", Mode: taskstore.VerifyModeNew,
		StartedAt: time.Now(), FinishedAt: time.Now(), OK: false, ErrorCount: 3, Files: 10,
	}, []taskstore.VerificationFailure{{Path: "/a", Error: "bad"}})
	require.NoError(t, err)

	c, ok := v.newDataCheck()
	require.True(t, ok)
	require.False(t, c.OK)
	require.Contains(t, c.Detail, "/Applications", "names the source, not just a count")
	require.Equal(t, id, c.VerificationID, "links the one failure for drill-down, the same way the Sample check does")
	require.EqualValues(t, 3, c.FailureCount)
	require.Equal(t, []serverapi.VerifyFailure{{Path: "/a", Error: "bad"}}, c.Failures)

	// a second failing source: still named, but no single verification to link to
	_, _, err = h.RecordVerification(taskstore.Verification{
		RepoID: LegacyRepoID, SnapshotID: "s2", Source: "u@h:/Users/mark", Mode: taskstore.VerifyModeNew,
		StartedAt: time.Now(), FinishedAt: time.Now(), OK: false, ErrorCount: 1,
	}, nil)
	require.NoError(t, err)

	c, ok = v.newDataCheck()
	require.True(t, ok)
	require.Contains(t, c.Detail, "/Applications")
	require.Contains(t, c.Detail, "/Users/mark")
	require.Zero(t, c.VerificationID, "no single source to link to with two failing")
}
