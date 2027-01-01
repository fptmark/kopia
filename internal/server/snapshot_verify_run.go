package server

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs"
	"github.com/kopia/kopia/fs/localfs"
	"github.com/kopia/kopia/internal/clock"
	"github.com/kopia/kopia/internal/notifyhub"
	"github.com/kopia/kopia/internal/taskstore"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/snapshotfs"
)

// runningVerify is a verification that is queued or reading data now.
type runningVerify struct {
	SnapshotID string    `json:"snapshotId"`
	Source     string    `json:"source"`
	Mode       string    `json:"mode"`
	Percent    float64   `json:"percent"`
	State      string    `json:"state"` // queued or running
	StartedAt  time.Time `json:"startedAt"`
	Total      int64     `json:"total"` // files to check, 0 when not known yet
	Files      int64     `json:"files"`
	Bytes      int64     `json:"bytes"`
	ReadBytes  int64     `json:"readBytes"`
	Errors     int64     `json:"errors"`
	Phase      string    `json:"phase"`      // listing (the blobs in storage) or reading
	ProgressAt time.Time `json:"progressAt"` // when the counters last moved, or the phase last changed

	// SnapshotTime is when the snapshot being checked was taken.
	SnapshotTime time.Time `json:"snapshotTime"`

	// cachedListings lets the folder walk use the folder-listing cache. Only the automatic spot check after a
	// snapshot sets it: it runs after every snapshot and reads folders that snapshot just wrote, so asking the
	// target for each folder again would add many requests for no extra assurance. Every other verify asks the
	// target for its folders, as it does for the file data.
	cachedListings bool

	// automatic marks a check the server queued on its own after a snapshot (see verifyNewData), as opposed to
	// one somebody asked for or the verify schedule fired. Only an automatic check can be dropped to make room
	// for a stronger one or a newer snapshot (see add); it is never allowed to crowd out a requested one.
	automatic bool

	// cancel is closed to take a queued verification out of the line (see cancelQueued); canceled says it was.
	cancel   chan struct{}
	canceled bool
}

// key identifies this exact check: two requests collide (the second is skipped, see add) only when they'd
// check the same thing. A sample at one percent is not a duplicate of a sample at another percent -- a 5%
// request must not be silently absorbed into an already-running 10% one, which only checks half as much.
func (r *runningVerify) key() string {
	switch r.Mode {
	case taskstore.VerifyModeNew:
		return r.SnapshotID + "/new"
	case taskstore.VerifyModeSample:
		return fmt.Sprintf("%s/sample/%g", r.SnapshotID, r.Percent)
	default:
		return r.SnapshotID + "/full"
	}
}

// snapVerifyRegistry knows the verifications in flight against one repo's storage. They run one at a time:
// they all read from the same storage, and two at once would only slow each other down. Lives as a
// connectedRepo field (see its doc comment) and is resolved per call via Server.snapVerifsFor, the same
// pattern currentVerifier uses for the analogous per-repo verifier.
type snapVerifyRegistry struct {
	mu      sync.Mutex
	running map[string]*runningVerify

	gateOnce sync.Once
	gate     chan struct{}
}

func (g *snapVerifyRegistry) turn() chan struct{} {
	g.gateOnce.Do(func() { g.gate = make(chan struct{}, 1) })

	return g.gate
}

// strength ranks how much a check confirms about a snapshot: every file beats a sample of some files (the
// bigger the share, the more), and a sample beats the check of only the data the snapshot added.
func (r *runningVerify) strength() float64 {
	switch r.Mode {
	case taskstore.VerifyModeNew:
		return 0
	case taskstore.VerifyModeSample:
		return r.Percent
	default:
		return 101
	}
}

// add registers a verification, or reports false when it is not worth running: the same one is already queued
// or running, or (for an automatic check only) the same snapshot is already being checked at least as well.
//
// A snapshot is not checked twice in the line: a stronger check takes the place of a weaker automatic one that
// is still waiting. And an automatic check still waiting for an older snapshot of a source is dropped when a
// newer snapshot of that source is checked -- the older one is not what anybody wants confirmed any more.
func (g *snapVerifyRegistry) add(r *runningVerify) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.running == nil {
		g.running = map[string]*runningVerify{}
	}

	if _, ok := g.running[r.key()]; ok {
		return false
	}

	var drop []*runningVerify

	for _, e := range g.running {
		if e.canceled {
			continue
		}

		if e.SnapshotID == r.SnapshotID {
			if r.automatic && e.strength() >= r.strength() {
				return false
			}

			if e.automatic && e.State == "queued" && e.strength() < r.strength() {
				drop = append(drop, e)
			}

			continue
		}

		if e.automatic && e.State == "queued" && e.Source == r.Source && e.Mode != taskstore.VerifyModeFull && e.SnapshotTime.Before(r.SnapshotTime) {
			drop = append(drop, e)
		}
	}

	for _, e := range drop {
		e.canceled = true
		close(e.cancel)
	}

	r.cancel = make(chan struct{})
	g.running[r.key()] = r

	return true
}

// cancelQueued takes a verification that is still waiting for its turn out of the line. It reports false when
// there is none like that: it has already started (stop it from the Tasks list), or finished.
func (g *snapVerifyRegistry) cancelQueued(snapshotID, mode string, percent float64) bool {
	probe := runningVerify{SnapshotID: snapshotID, Mode: mode, Percent: percent}

	g.mu.Lock()
	defer g.mu.Unlock()

	r, ok := g.running[probe.key()]
	if !ok || r.State != "queued" || r.canceled {
		return false
	}

	r.canceled = true
	close(r.cancel)

	return true
}

func (g *snapVerifyRegistry) remove(r *runningVerify) {
	g.mu.Lock()
	defer g.mu.Unlock()

	delete(g.running, r.key())
}

func (g *snapVerifyRegistry) update(r *runningVerify, f func(*runningVerify)) {
	g.mu.Lock()
	defer g.mu.Unlock()

	f(r)
}

// list returns a copy of those running, for the given snapshots (all when ids is empty).
func (g *snapVerifyRegistry) list(ids []string) []runningVerify {
	g.mu.Lock()
	defer g.mu.Unlock()

	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}

	out := []runningVerify{}

	for _, r := range g.running {
		if len(ids) == 0 || want[r.SnapshotID] {
			out = append(out, *r)
		}
	}

	return out
}

// startSnapshotVerify queues the verification of one snapshot as a Verify task and returns at once. It reports
// false when that verification is already queued or running.
func (s *Server) startSnapshotVerify(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, mode string, percent float64) bool {
	return s.startSnapshotVerifyWith(ctx, id, rep, m, mode, percent, false)
}

// startSnapshotVerifyWith is startSnapshotVerify that says whether the folder walk may use the listing cache.
func (s *Server) startSnapshotVerifyWith(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, mode string, percent float64, cachedListings bool) bool {
	return s.startVerify(ctx, id, rep, m, mode, percent, cachedListings, false)
}

// startVerify is startSnapshotVerifyWith that also says whether the server is queuing the check on its own.
func (s *Server) startVerify(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, mode string, percent float64, cachedListings, automatic bool) bool {
	rv := &runningVerify{
		SnapshotID: string(m.ID), Source: m.Source.String(), Mode: mode, Percent: percent, State: "queued", StartedAt: clock.Now(),
		SnapshotTime: m.StartTime.ToTime(), cachedListings: cachedListings, automatic: automatic,
	}

	reg := s.snapVerifsFor(id)

	if !reg.add(rv) {
		return false
	}

	ctx = context.WithoutCancel(ctx)

	go func() {
		defer reg.remove(rv)

		_ = s.runQueuedVerify(ctx, id, rep, m, rv)
	}()

	return true
}

// runQueuedVerifyOnce is runQueuedVerify for a caller that isn't already tracking a runningVerify of its
// own (the scheduled-verify retry loop, which needs a fresh one per attempt): it reports false instead of
// running when the same snapshot+mode is already queued or running elsewhere (e.g. a manual Verify click
// racing the same cycle), rather than silently skipping the attempt.
func (s *Server) runQueuedVerifyOnce(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, mode string, percent float64) error {
	rv := &runningVerify{
		SnapshotID: string(m.ID), Source: m.Source.String(), Mode: mode, Percent: percent, State: "queued", StartedAt: clock.Now(),
		SnapshotTime: m.StartTime.ToTime(),
	}

	reg := s.snapVerifsFor(id)

	if !reg.add(rv) {
		return errors.New("already queued or running")
	}

	defer reg.remove(rv)

	return s.runQueuedVerify(ctx, id, rep, m, rv)
}

// runVerifyTask is runSnapshotTask's Verify counterpart: the scheduled-verify call site's single entry
// point into the shared start/notify flow (executeScheduledTask) -- including, for the first time, an
// actual alert on failure (EventVerifyFailed; a failed scheduled Verify used to get no notification at
// all). Deliberately separate from runQueuedVerify/runQueuedVerifyOnce's other two callers --
// startSnapshotVerify's manual/AfterSnapshotVerify path, and verifier.go's ensureBaselineVerified
// health-check sweep -- which must keep their current, different failure handling: routing either of them
// through here would start alerting on paths nobody asked to alert on.
func (s *Server) runVerifyTask(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, mode string, percent float64, src string, willExhaustRetriesOnFailure bool, markAttempted func()) error {
	err := s.executeScheduledTask(ctx, markAttempted, willExhaustRetriesOnFailure,
		func(ctx context.Context) error {
			return s.runQueuedVerifyOnce(ctx, id, rep, m, mode, percent)
		},
		notifyhub.Event{ID: notifyhub.EventVerifyFailed, RepoID: id, TargetName: s.repoDisplayName(id), Source: src},
	)
	if err == nil {
		s.emit(ctx, notifyhub.Event{ID: notifyhub.EventVerifyFailed, RepoID: id, TargetName: s.repoDisplayName(id), Source: src, Recovered: true})
	}

	return err
}

// runQueuedVerify waits its turn (one verify at a time against the repo: they all read from the same
// storage, and two at once would only slow each other down), then runs it as a recorded task and returns
// the task's error.
func (s *Server) runQueuedVerify(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, rv *runningVerify) error {
	reg := s.snapVerifsFor(id)

	gate := reg.turn()

	select {
	case gate <- struct{}{}:
	case <-rv.cancel: // nil (never taken) for a verification that was not registered through add
		return errors.New("canceled while waiting for its turn")
	case <-ctx.Done():
		return errors.Wrap(ctx.Err(), "canceled while waiting for its turn")
	}

	defer func() { <-gate }()

	reg.update(rv, func(r *runningVerify) {
		r.State = "running"
		r.StartedAt = clock.Now()
		r.Phase = "reading"
		r.ProgressAt = r.StartedAt
	})

	desc := fmt.Sprintf("Verify snapshot of %v from %v (%v)", m.Source.Path, m.StartTime.ToTime().Local().Format("2006-01-02 15:04"), describeVerifyMode(rv.Mode, rv.Percent))

	return s.taskmgr.Run(ctx, id, "Verify", desc, func(ctx context.Context, ctrl uitask.Controller) error {
		return s.runSnapshotVerify(ctx, id, ctrl, rep, m, rv)
	})
}

func describeVerifyMode(mode string, percent float64) string {
	switch mode {
	case taskstore.VerifyModeNew:
		return "data it added"
	case taskstore.VerifyModeSample:
		// a whole number: a sample of 2.427924735444617% reads as 2%, and never as 0%
		return fmt.Sprintf("%d%% of files", max(1, int(math.Round(percent))))
	default:
		return "every file"
	}
}

func (s *Server) runSnapshotVerify(ctx context.Context, id string, ctrl uitask.Controller, rep repo.Repository, m *snapshot.Manifest, rv *runningVerify) error {
	return runCancelable(ctx, ctrl, func(ctx context.Context) error {
		// a sleeping Mac drops the NAS connection and the read-back stalls for the whole nap. The scheduled
		// path also gets this via executeScheduledTask/runVerifyTask -- the two keep-awake holds briefly
		// coexist in that case, torn down at essentially the same moment, which is harmless; this call stays
		// because startSnapshotVerify's manual/AfterSnapshotVerify path and verifier.go's health-check sweep
		// call in here directly, without going through runVerifyTask at all.
		defer s.keepAwake(ctx)()

		return s.runSnapshotVerifyInner(ctx, id, ctrl, rep, m, rv)
	})
}

func (s *Server) runSnapshotVerifyInner(ctx context.Context, id string, ctrl uitask.Controller, rep repo.Repository, m *snapshot.Manifest, rv *runningVerify) error {
	started := clock.Now()

	// note the source on the task itself, so a verify that is canceled or fails before it records a result
	// can still be found by source (see taskstore.LatestVerifyAttempts)
	if h := s.options.TaskHistory; h != nil && ctrl.CurrentTaskID() != "" {
		if err := h.SetTaskSource(ctrl.CurrentTaskID(), m.Source.String(), string(m.ID)); err != nil {
			userLog(ctx).Errorf("unable to record the source of verify task %v: %v", ctrl.CurrentTaskID(), err)
		}
	}

	reg := s.snapVerifsFor(id)

	progress := func(st snapVerifyStats) {
		reg.update(rv, func(r *runningVerify) {
			if st.Files != r.Files || st.ReadBytes != r.ReadBytes || st.Errors != r.Errors {
				r.ProgressAt = clock.Now()
			}

			r.Total, r.Files, r.Bytes, r.ReadBytes, r.Errors = st.Total, st.Files, st.Bytes, st.ReadBytes, st.Errors
		})
		counters := map[string]uitask.CounterValue{
			"Files checked": uitask.SimpleCounter(st.Files),
			"Total files":   uitask.SimpleCounter(st.Total),
			"Data read":     uitask.BytesCounter(st.ReadBytes),
			"Failures":      uitask.ErrorCounter(st.Errors),
		}
		if st.Interrupted > 0 {
			counters["Interrupted (connection)"] = uitask.SimpleCounter(st.Interrupted)
		}
		ctrl.ReportCounters(counters)
	}

	var res snapVerifyResult

	if rv.Mode == taskstore.VerifyModeNew {
		dr, ok := rep.(repo.DirectRepository)
		if !ok {
			return errors.New("this repository connection cannot read stored data directly")
		}

		ctrl.ReportProgressInfo("reading the data this snapshot added")

		var err error

		res, err = verifyNewContents(ctx, dr, m.StartTime.ToTime(), m.EndTime.ToTime(), progress)
		if err != nil {
			return err
		}
	} else {
		opts := snapVerifyOptions{Percent: rv.Percent, Progress: progress}

		if m.RootEntry != nil && m.RootEntry.DirSummary != nil {
			opts.ExpectedFiles = m.RootEntry.DirSummary.TotalFileCount
			reg.update(rv, func(r *runningVerify) { r.Total = opts.ExpectedFiles })
		}

		if dr, ok := rep.(repo.DirectRepository); ok {
			ctrl.ReportProgressInfo("listing the pack blobs in storage")
			reg.update(rv, func(r *runningVerify) { r.Phase, r.ProgressAt = "listing", clock.Now() })

			blobs, err := blob.ReadBlobMap(ctx, dr.BlobReader())
			if err != nil {
				return errors.Wrap(err, "unable to list the blobs in storage")
			}

			opts.BlobMap = blobs
			opts.BlobReader = dr.BlobReader()
		}

		root, err := snapshotfs.SnapshotRoot(rep, m)
		if err != nil {
			return errors.Wrap(err, "unable to open the snapshot")
		}

		// a file this read-back already reads is also compared against its live copy, when there is one --
		// folding in what used to be a separate, once-a-day, one-random-file "restore" check. A source this
		// machine can't resolve locally (a different host's source, or one that's moved) just gets no live
		// comparison, same as if nothing had changed since the snapshot.
		opts.RootPath = m.Source.Path
		opts.CachedListings = rv.cachedListings

		if live, err := localfs.NewEntry(m.Source.Path); err == nil {
			if liveDir, ok := live.(fs.Directory); ok {
				opts.LiveRoot = liveDir
			}
		}

		ctrl.ReportProgressInfo("reading the snapshot back")
		reg.update(rv, func(r *runningVerify) { r.Phase, r.ProgressAt = "reading", clock.Now() })

		res = verifyTrees(ctx, rep, []treeRoot{{Path: m.Source.Path, Entry: root}}, opts)
	}

	if ctx.Err() != nil {
		return errors.New("canceled before the whole snapshot was read; nothing was recorded")
	}

	v := taskstore.Verification{
		RepoID:     id,
		SnapshotID: string(m.ID), Source: m.Source.String(), Mode: rv.Mode, Percent: rv.Percent,
		StartedAt: started, FinishedAt: clock.Now(), OK: res.Errors == 0,
		Files: res.Files, Bytes: res.Bytes, ReadFiles: res.ReadFiles, ReadBytes: res.ReadBytes,
		ErrorCount: res.Errors, InterruptedCount: res.Interrupted,
	}

	if seq, ok := uitask.ParseTaskID(ctrl.CurrentTaskID()); ok {
		v.TaskSeq = seq
	}

	if h := s.options.TaskHistory; h != nil {
		if _, clearedSeq, err := h.RecordVerification(v, res.Failures); err != nil {
			userLog(ctx).Errorf("unable to record the verification result: %v", err)
		} else if clearedSeq != 0 {
			userLog(ctx).Infof("cleared: %v's previous verification (#%d, %v) failed; this one found everything reads back fine", m.Source.Path, clearedSeq, describeVerifyMode(rv.Mode, rv.Percent))
		}
	}

	if res.Errors > 0 {
		return errors.Errorf("%d of %d failed to read back", res.Errors, res.Files)
	}

	if res.Interrupted > 0 {
		// nothing confirmed bad, but part of this snapshot was never actually read -- a failure like any
		// other, so the retry-tier burst (docs/retry-tiers.md) picks it up and retries it the same way it
		// would any other failed Verify, instead of a separate requeue mechanism just for this one.
		return errors.Errorf("%d of %d reads interrupted by a connection problem; not confirmed bad, will retry", res.Interrupted, res.Files)
	}

	if hv := s.currentVerifier(id); hv != nil {
		hv.clearIfVerified(ctx)
	}

	return nil
}

// verifyNewData runs this source's AfterSnapshotVerify policy after a snapshot attempt, in the mode the
// policy names, when it asks for one. Unlike the independent periodic verify schedule
// (VerifySchedulingPolicy), this runs right after every snapshot attempt of this source, scheduled or manual
// alike -- including one that found nothing changed and skipped saving (RetentionPolicy.
// IgnoreIdenticalSnapshots): the caller passes the existing snapshot to verify instead and saved=false, since
// there is still real value in re-confirming the existing stored data is intact, for a source that rarely or
// never changes. AfterSnapshotVerifyNew follows the same rule: when this run found nothing new, it re-checks
// the most recent snapshot's own window (m.StartTime/EndTime) instead of skipping. That's cheap and bounded
// -- the window is fixed to whatever that snapshot actually added, not the whole repository, so it doesn't
// grow just because the source goes a long time without changing -- and it means a save whose own verify
// never got to run (see the saved/snapshotErr handling below) is picked up again by the very next attempt,
// with no separate retry bookkeeping needed: it's the same manifest, re-offered, until something confirms it.
//
// snapshotErr only disqualifies a run when nothing was actually saved (saved=false): a later step of the
// same run -- applying the retention policy, say -- can still fail or be canceled (e.g. a storage stall)
// after the manifest itself was already durably saved. That failure is still reported as the run's own
// error (the task shows CANCELED/FAILED, and it may be retried), but the saved data is real, and if new, it
// still deserves the same automatic verify a clean run would get. m's own completeness
// (ID/IncompleteReason/RootEntry) is what actually says whether there is a trustworthy manifest to check.
func (s *Server) verifyNewData(ctx context.Context, id string, rep repo.Repository, m *snapshot.Manifest, saved bool, snapshotErr error) {
	if (snapshotErr != nil && !saved) || m == nil || m.ID == "" || m.IncompleteReason != "" || m.RootEntry == nil {
		return
	}

	if rep == nil {
		return
	}

	tree, err := policy.TreeForSource(ctx, rep, m.Source)
	if err != nil {
		userLog(ctx).Errorf("unable to load policy for %v: %v", m.Source, err)
		return
	}

	sp := tree.EffectivePolicy().SchedulingPolicy

	var (
		mode           string
		percent        = 100.0
		cachedListings bool
	)

	switch sp.AfterSnapshotVerify {
	case policy.AfterSnapshotVerifyNew:
		mode = taskstore.VerifyModeNew
	case policy.AfterSnapshotVerifyFull:
		mode = taskstore.VerifyModeFull
	case policy.AfterSnapshotVerifySample:
		mode, percent = taskstore.VerifyModeSample, sp.EffectiveAfterSnapshotVerifyPercent()
	case "":
		// Nothing configured: spot-check a small fixed amount of the snapshot's data -- the same few MB however
		// big the source is -- so every source gets a continuous integrity check without a setting to tune. A
		// scheduled Verify is how someone wants more.
		mode, percent = taskstore.VerifyModeSample, spotCheckPercent(m)
		cachedListings = true
	default: // AfterSnapshotVerifyOff: explicitly opted out
		return
	}

	// the manifest is shared with the notification code after this returns
	cp := *m

	if !saved && mode == taskstore.VerifyModeNew && s.alreadyVerifiedNew(id, &cp) {
		return
	}

	s.startVerify(ctx, id, rep, &cp, mode, percent, cachedListings, true)
}

// alreadyVerifiedNew reports whether the data snapshot m added was already read back without a problem. Reading
// it again would find the same thing: it is the same snapshot, so it added the same data.
func (s *Server) alreadyVerifiedNew(id string, m *snapshot.Manifest) bool {
	if s.options.TaskHistory == nil {
		return false
	}

	vs, err := s.options.TaskHistory.LatestVerifications([]string{string(m.ID)})
	if err != nil {
		return false
	}

	for _, v := range vs {
		if v.RepoID == id && v.OK && v.InterruptedCount == 0 && (v.Mode == taskstore.VerifyModeNew || v.Mode == taskstore.VerifyModeFull) {
			return true
		}
	}

	return false
}

// spotCheckBytes is how much of a snapshot's data the automatic spot check reads back per run.
const spotCheckBytes = 5 << 20

// spotCheckPercent is the sample percent whose expected read is about spotCheckBytes of m's data: the sample
// picks files at random, so the expected bytes read is that share of the snapshot's total size. A snapshot
// smaller than the budget is read in full.
func spotCheckPercent(m *snapshot.Manifest) float64 {
	if m == nil || m.RootEntry == nil || m.RootEntry.DirSummary == nil || m.RootEntry.DirSummary.TotalFileSize <= spotCheckBytes {
		return 100
	}

	return 100 * float64(spotCheckBytes) / float64(m.RootEntry.DirSummary.TotalFileSize)
}
