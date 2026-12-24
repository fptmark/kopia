package server

import (
	"context"
	"crypto/sha256"
	"github.com/kopia/kopia/internal/cache"
	"hash"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/internal/retry"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/content"
	"github.com/kopia/kopia/repo/object"
)

const (
	verifyWorkers      = 8
	verifyQueueLength  = 4096
	verifyFailuresKept = 10000
	// failures are written to the task log up to this many, so the Tasks page shows them too.
	verifyFailuresLogged = 500
	verifyProgressEvery  = time.Second
	// newDataSlack widens the time window of "what this snapshot wrote" a little on both sides.
	newDataSlack = 10 * time.Second
)

// snapVerifyStats counts the work of a verification so far.
type snapVerifyStats struct {
	// Total is how many files (or pieces of stored data) there are to check, when that is known up front.
	Total     int64
	Files     int64
	Bytes     int64
	ReadFiles int64
	ReadBytes int64
	// Errors is how many reads failed for a reason that is not a connection problem -- the only count that
	// means "this data may actually be bad".
	Errors int64
	// Interrupted is how many reads failed because the task was canceled mid-read or a connection kept
	// failing until the retry budget ran out -- not evidence of anything wrong with the data, just that the
	// read didn't happen. See (*snapVerify).fail.
	Interrupted int64
}

// snapVerifyResult is what a verification found. Every failure is counted; the first verifyFailuresKept are kept.
type snapVerifyResult struct {
	snapVerifyStats
	Failures []taskstore.VerificationFailure
}

// treeRoot is a snapshot (or part of one) to read back, with the path it is reported under.
type treeRoot struct {
	Path  string
	Entry fs.Entry
}

type snapVerifyOptions struct {
	// Percent is the share of the files read back in full: 100 reads every one, 1 about a hundredth.
	Percent float64
	// ExpectedFiles is the number of files in the trees, for progress; 0 when unknown.
	ExpectedFiles int64
	// BlobMap lists the pack blobs in storage, so each content can be checked to be in a pack that is there
	// and long enough. Nil skips that check.
	BlobMap map[blob.ID]blob.Metadata
	// BlobReader re-checks a single pack blob live when a BlobMap lookup misses, before reporting it as
	// really missing. BlobMap is a one-time snapshot taken before a run that can take a long time; Maintenance
	// can legitimately repack content into a new blob while the run is still in progress, which a miss
	// against that stale snapshot alone cannot tell apart from the blob actually being gone. Nil skips the
	// live re-check, so a BlobMap miss is reported as missing immediately.
	BlobReader blob.Reader
	Progress   func(snapVerifyStats)
	// CachedListings lets the folder walk use the folder-listing cache. By default the folders are read from the
	// target too, so damage to a folder's stored data is found like damage to a file's.
	CachedListings bool
	// LiveRoot, when set, is the live filesystem corresponding to RootPath (the single tree root being
	// verified): every file this run already reads back from the repository (the Percent gate below) is also
	// compared against its live copy at the same relative path, instead of the old once-a-day, one-random-
	// file "restore" check running as a separate operation. A live file that's missing, or has changed (a
	// different size or modification time) since the snapshot, isn't comparable and is silently skipped, not
	// failed -- the same rule the old check used. Nil (the default) skips the live comparison entirely, same
	// as today.
	LiveRoot fs.Directory
	RootPath string
}

// snapVerify reads a snapshot back. Unlike snapshotfs.Verifier it keeps the path of every failure and never
// stops early, so the result says how much is damaged and where.
type snapVerify struct {
	rep  repo.Repository
	opts snapVerifyOptions
	seen sync.Map

	files, bytes, readFiles, readBytes, errs, interrupted, total atomic.Int64

	mu       sync.Mutex
	failures []taskstore.VerificationFailure

	progressThrottle throttle
}

type verifyJob struct {
	entry fs.Entry
	path  string
}

// verifyTrees reads back the given snapshot trees. Directories are walked once each, however often they
// occur; files that share stored data are checked once.
func verifyTrees(ctx context.Context, rep repo.Repository, roots []treeRoot, opts snapVerifyOptions) snapVerifyResult {
	if !opts.CachedListings {
		ctx = cache.WithBypass(ctx)
	}

	v := &snapVerify{rep: rep, opts: opts, progressThrottle: throttle{interval: verifyProgressEvery}}
	v.total.Store(opts.ExpectedFiles)

	jobs := make(chan verifyJob, verifyQueueLength)

	var wg sync.WaitGroup

	for range verifyWorkers {
		wg.Go(func() {
			for j := range jobs {
				if ctx.Err() == nil {
					v.checkFile(ctx, j)
				}
			}
		})
	}

	for _, r := range roots {
		v.walk(ctx, r.Entry, r.Path, jobs)
	}

	close(jobs)
	wg.Wait()

	return v.result()
}

func (v *snapVerify) stats() snapVerifyStats {
	return snapVerifyStats{
		Total: v.total.Load(), Files: v.files.Load(), Bytes: v.bytes.Load(), ReadFiles: v.readFiles.Load(), ReadBytes: v.readBytes.Load(),
		Errors: v.errs.Load(), Interrupted: v.interrupted.Load(),
	}
}

func (v *snapVerify) result() snapVerifyResult {
	v.mu.Lock()
	defer v.mu.Unlock()

	return snapVerifyResult{snapVerifyStats: v.stats(), Failures: append([]taskstore.VerificationFailure(nil), v.failures...)}
}

// fail records a read that didn't succeed. A read that failed only because the task was already being
// canceled, or because the connection kept failing until the retry budget gave up, is not evidence that the
// stored data is bad -- it's recorded separately, as Interrupted, so it never shows up as a "corrupt" result.
// The caller (runSnapshotVerify) turns any Interrupted count into a plain task failure, so the retry-tier
// mechanism (docs/retry-tiers.md) retries it like any other failure once the connection looks stable again.
func (v *snapVerify) fail(ctx context.Context, path string, err error) {
	interrupted := ctx.Err() != nil || retry.IsExhausted(err)

	var n int64
	if interrupted {
		n = v.interrupted.Add(1)
	} else {
		n = v.errs.Add(1)
	}

	if n <= verifyFailuresLogged {
		if interrupted {
			userLog(ctx).Infof("%v: %v (connection interrupted, not treated as a failure)", path, err)
		} else {
			userLog(ctx).Errorf("%v: %v", path, err)
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if len(v.failures) < verifyFailuresKept {
		v.failures = append(v.failures, taskstore.VerificationFailure{Path: path, Error: err.Error(), Interrupted: interrupted})
	}
}

func (v *snapVerify) report() {
	if v.opts.Progress == nil {
		return
	}

	v.progressThrottle.Trigger(func() { v.opts.Progress(v.stats()) })
}

// firstVisit reports true the first time it sees a stored object.
func (v *snapVerify) firstVisit(id object.ID) bool {
	_, loaded := v.seen.LoadOrStore(id.String(), struct{}{})

	return !loaded
}

func (v *snapVerify) walk(ctx context.Context, e fs.Entry, path string, jobs chan<- verifyJob) {
	if ctx.Err() != nil {
		return
	}

	dir, ok := e.(fs.Directory)
	if !ok {
		select {
		case jobs <- verifyJob{entry: e, path: path}:
		case <-ctx.Done():
		}

		return
	}

	if h, ok := e.(object.HasObjectID); ok && !v.firstVisit(h.ObjectID()) {
		return
	}

	err := fs.IterateEntries(ctx, dir, func(ctx context.Context, c fs.Entry) error {
		v.walk(ctx, c, path+"/"+c.Name(), jobs)

		return nil
	})
	if err != nil && ctx.Err() == nil {
		v.fail(ctx, path, errors.Wrap(err, "unable to list the folder"))
	}
}

func (v *snapVerify) checkFile(ctx context.Context, j verifyJob) {
	defer v.report()

	v.files.Add(1)
	v.bytes.Add(j.entry.Size())

	h, ok := j.entry.(object.HasObjectID)
	if !ok {
		return
	}

	oid := h.ObjectID()
	if !v.firstVisit(oid) {
		return
	}

	contentIDs, err := v.rep.VerifyObject(ctx, oid)
	if err != nil {
		v.fail(ctx, j.path, errors.Wrap(err, "the stored data is incomplete"))

		return
	}

	if err := v.checkPacks(ctx, contentIDs); err != nil {
		v.fail(ctx, j.path, err)

		return
	}

	if v.opts.Percent < 100 && 100*rand.Float64() >= v.opts.Percent { //nolint:gosec
		return
	}

	// read the data from the target itself: a copy in this machine's cache would pass without the target
	// being asked, and the read would leave its own copy behind
	r, err := v.rep.OpenObject(cache.WithBypass(ctx), oid)
	if err != nil {
		v.fail(ctx, j.path, errors.Wrap(err, "unable to open the stored data"))

		return
	}

	defer r.Close() //nolint:errcheck

	var dst io.Writer = io.Discard

	var sum hash.Hash
	if v.opts.LiveRoot != nil {
		sum = sha256.New()
		dst = sum
	}

	n, err := io.Copy(dst, r)
	if err != nil {
		v.fail(ctx, j.path, errors.Wrap(err, "unable to read the stored data back"))

		return
	}

	v.readFiles.Add(1)
	v.readBytes.Add(n)

	if sum != nil {
		if err := v.compareLive(ctx, j, sum); err != nil {
			v.fail(ctx, j.path, err)
		}
	}
}

// compareLive compares a file this read-back already pulled from the repository against its live copy on
// disk, folding in what used to be a separate, once-a-day, one-random-file "restore" check -- coverage of
// the live files now scales with whatever percent the read-back itself is already set to. A live file
// that's missing, or has changed (a different size or modification time) since the snapshot, isn't
// comparable and is silently skipped (nil, not a failure), the same rule the old check used.
func (v *snapVerify) compareLive(ctx context.Context, j verifyJob, storedSum hash.Hash) error {
	rel := strings.TrimPrefix(j.path, v.opts.RootPath+"/")

	live, err := entryAt(ctx, v.opts.LiveRoot, rel)
	if err != nil {
		return nil //nolint:nilerr // deleted or moved since the snapshot
	}

	liveFile, ok := live.(fs.File)
	if !ok || liveFile.Size() != j.entry.Size() || !liveFile.ModTime().Equal(j.entry.ModTime()) {
		return nil
	}

	liveSum, _, err := hashFile(ctx, liveFile)
	if err != nil {
		return nil //nolint:nilerr // not a backup problem
	}

	var want [sha256.Size]byte

	copy(want[:], storedSum.Sum(nil))

	if liveSum != want {
		return errors.New("differs from the live file")
	}

	return nil
}

// checkPacks confirms each content lies inside a pack blob that is in storage.
func (v *snapVerify) checkPacks(ctx context.Context, ids []content.ID) error {
	if v.opts.BlobMap == nil {
		return nil
	}

	for _, id := range ids {
		ci, err := v.rep.ContentInfo(ctx, id)
		if err != nil {
			return errors.Wrapf(err, "content %v is not in the index", id)
		}

		if err := v.checkPack(ctx, ci); err != nil {
			return err
		}
	}

	return nil
}

// checkPack confirms ci's content lies inside a pack blob that is in storage, long enough to hold it. A
// miss against BlobMap -- a one-time snapshot taken before this run started -- is re-checked live via
// BlobReader before being reported as a real failure: see BlobReader's doc comment.
func (v *snapVerify) checkPack(ctx context.Context, ci content.Info) error {
	bm, found := v.opts.BlobMap[ci.PackBlobID]
	if !found {
		bm, found = v.liveCheckPack(ctx, ci.PackBlobID)
	}

	if !found {
		return errors.Errorf("pack blob %v is missing from storage", ci.PackBlobID)
	}

	if end := int64(ci.PackOffset) + int64(ci.PackedLength); end > bm.Length {
		return errors.Errorf("pack blob %v is %d bytes but its data runs to byte %d", ci.PackBlobID, bm.Length, end)
	}

	return nil
}

func (v *snapVerify) liveCheckPack(ctx context.Context, id blob.ID) (blob.Metadata, bool) {
	if v.opts.BlobReader == nil {
		return blob.Metadata{}, false
	}

	bm, err := v.opts.BlobReader.GetMetadata(ctx, id)
	if err != nil {
		return blob.Metadata{}, false
	}

	return bm, true
}

// verifyNewContents reads back every piece of stored data written between from and to: what a snapshot added
// to the repository (data it shared with earlier snapshots is not written again). Each pack blob is looked up in
// storage and each content is read, decrypted and checked against its hash.
func verifyNewContents(ctx context.Context, dr repo.DirectRepository, from, to time.Time, progress func(snapVerifyStats)) (snapVerifyResult, error) {
	cr := dr.ContentReader()
	from, to = from.Add(-newDataSlack), to.Add(newDataSlack)

	var infos []content.Info

	if err := cr.IterateContents(ctx, content.IterateOptions{Parallel: 1}, func(ci content.Info) error {
		if t := ci.Timestamp(); !t.Before(from) && !t.After(to) {
			infos = append(infos, ci)
		}

		return nil
	}); err != nil {
		return snapVerifyResult{}, errors.Wrap(err, "unable to list the stored data")
	}

	// one lookup per pack blob, live (not a one-time snapshot of the whole listing), so checkPack's own
	// live-recheck fallback has nothing to add here and BlobReader is left unset.
	packs := map[blob.ID]blob.Metadata{}
	bad := map[blob.ID]bool{}

	v := &snapVerify{opts: snapVerifyOptions{Progress: progress, BlobMap: packs}, progressThrottle: throttle{interval: verifyProgressEvery}}
	v.total.Store(int64(len(infos)))

	for _, ci := range infos {
		if _, done := packs[ci.PackBlobID]; done || bad[ci.PackBlobID] {
			continue
		}

		bm, err := dr.BlobReader().GetMetadata(ctx, ci.PackBlobID)
		if err != nil {
			bad[ci.PackBlobID] = true

			v.fail(ctx, "pack "+string(ci.PackBlobID), errors.Wrap(err, "not found in storage"))

			continue
		}

		packs[ci.PackBlobID] = bm
	}

	jobs := make(chan content.Info, verifyQueueLength)

	var wg sync.WaitGroup

	for range verifyWorkers {
		wg.Go(func() {
			for ci := range jobs {
				if ctx.Err() != nil {
					continue
				}

				v.files.Add(1)

				if err := v.checkPack(ctx, ci); err != nil {
					v.fail(ctx, "content "+ci.ContentID.String(), err)
					v.report()

					continue
				}

				data, err := cr.GetContent(cache.WithBypass(ctx), ci.ContentID) // from the target itself, not the cache
				if err != nil {
					v.fail(ctx, "content "+ci.ContentID.String()+" in pack "+string(ci.PackBlobID), errors.Wrap(err, "unable to read the stored data back"))
					v.report()

					continue
				}

				v.bytes.Add(int64(len(data)))
				v.readFiles.Add(1)
				v.readBytes.Add(int64(len(data)))
				v.report()
			}
		})
	}

	for _, ci := range infos {
		if bad[ci.PackBlobID] {
			continue
		}

		select {
		case jobs <- ci:
		case <-ctx.Done():
		}
	}

	close(jobs)
	wg.Wait()

	return v.result(), nil
}
