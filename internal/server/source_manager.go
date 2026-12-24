package server

import (
	"context"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/fs/localfs"
	"github.com/kopia/kopia/internal/serverapi"
	"github.com/kopia/kopia/internal/uitask"
	"github.com/kopia/kopia/notification/notifydata"
	"github.com/kopia/kopia/repo"
	"github.com/kopia/kopia/snapshot"
	"github.com/kopia/kopia/snapshot/policy"
	"github.com/kopia/kopia/snapshot/upload"
)

const (
	refreshTimeout = 30 * time.Second // max amount of time to refresh a single source
)

// sourceManagerServerInterface is sourceManager's view of *Server: scheduling the actual attempts and
// their due-time math live in taskScheduler now (task_scheduler.go) -- sourceManager keeps only pause
// state, status reporting, and the policy/last-complete-snapshot reads taskScheduler's run/GetFutureTasks
// resolve fresh at execution/admission time (see Server.runTask, Server.futureSourceInputsLocked).
type sourceManagerServerInterface interface {
	refreshScheduler(reason string)
	// deferralReason reports why a scheduled snapshot/verify that is otherwise due right now should
	// instead be held back -- see power.go. Empty when there is nothing to defer for.
	deferralReason() string
	// nextTaskTime returns repo+source+typ's next-execution time from taskScheduler's own queue, for
	// Status() to surface -- see taskScheduler.NextTaskTime's doc comment.
	nextTaskTime(repo, source string, typ TaskType) (time.Time, bool)
	// requestManualSnapshot is the UI-triggered "Snapshot now" path -- taskScheduler.RequestManual for
	// TaskSnapshot, with this source's current paused state supplied by the caller (sourceManager, not
	// taskScheduler, is what tracks it).
	requestManualSnapshot(id string, src snapshot.SourceInfo, paused bool)
}

// sourceManager manages the state machine of each source
// Possible states:
//
// - INITIALIZING - fetching configuration from repository
// - READY - waiting for next snapshot
// - PAUSED - inactive
// - FAILED - inactive
// - UPLOADING - uploading a snapshot.
type sourceManager struct {
	upload.NullUploadProgress

	server sourceManagerServerInterface

	id     string // the connected-repo id this source manager belongs to (see Server.runTask)
	src    snapshot.SourceInfo
	rep    repo.Repository
	closed chan struct{}
	wg     sync.WaitGroup

	sourceMutex sync.RWMutex
	// +checklocks:sourceMutex
	uploader *upload.Uploader
	// +checklocks:sourceMutex
	pol policy.SchedulingPolicy
	// +checklocks:sourceMutex
	verifyPol policy.VerifySchedulingPolicy
	// +checklocks:sourceMutex
	state string
	// +checklocks:sourceMutex
	lastSnapshot *snapshot.Manifest
	// +checklocks:sourceMutex
	lastCompleteSnapshot *snapshot.Manifest
	// +checklocks:sourceMutex
	manifestsSinceLastCompleteSnapshot []*snapshot.Manifest
	// +checklocks:sourceMutex
	paused bool
	// +checklocks:sourceMutex
	currentTask string
	// +checklocks:sourceMutex
	isReadOnly bool
	// +checklocks:sourceMutex
	// lastRunAt is when a snapshot attempt last finished successfully, whether or not it saved a new
	// manifest -- IgnoreIdenticalSnapshots (see snapshotInternal) can finish a run without one. The health
	// check's freshness test uses this (lastRun) instead of the newest manifest alone, so a source that is
	// running on schedule and correctly finding nothing new to capture is never mistaken for stale. Set by
	// Server.runTask after a successful TaskSnapshot -- the one place that still advances it now that
	// runAttempt (which used to) is gone.
	lastRunAt time.Time
	// +checklocks:sourceMutex
	// lastRunUnchanged records whether THAT run (lastRunAt) finished without saving a new manifest. It is
	// the only reliable way to tell "ran again, found nothing new" from "this is the same run that just
	// produced the current LastSnapshot" -- lastRunAt is stamped at clock.Now() after every successful run
	// including ones that DID save, so comparing timestamps alone (lastRunAt vs LastSnapshot.StartTime) is
	// always true right after any snapshot and can't distinguish the two cases.
	lastRunUnchanged bool

	progress *upload.CountingUploadProgress
}

// lastRun is when a snapshot attempt for this source last finished successfully (saved or not), and whether
// that attempt found nothing new to save. Zero/false if no attempt has finished yet.
func (s *sourceManager) lastRun() (time.Time, bool) {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.lastRunAt, s.lastRunUnchanged
}

// knownHistory is what this source already did before this process asked: when its last snapshot attempt
// finished successfully (saved or not) and its newest complete snapshot. The scheduler is seeded from it so a
// restart does not make a source that ran minutes ago look like it never ran.
func (s *sourceManager) knownHistory() (lastRun time.Time, complete *snapshot.Manifest) {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.lastRunAt, s.lastCompleteSnapshot
}

// setLastRunAt records that a snapshot attempt for this source just finished successfully, and whether it
// found nothing new to save -- see lastRunAt's own doc comment. Called by Server.runTask.
func (s *sourceManager) setLastRunAt(t time.Time, unchanged bool) {
	s.sourceMutex.Lock()
	defer s.sourceMutex.Unlock()

	s.lastRunAt = t
	s.lastRunUnchanged = unchanged
}

// Status reports this source's current state. NextSnapshotTime/DeferredReason are a passive read of
// taskScheduler's own queue (Server.nextTaskTime/taskScheduler.NextTaskTime) rather than a second
// computation of their own -- the "Future tab is a passive view over queue" principle applied to this one
// pre-existing field too. DeferredReason reflects the current, live power/lid state whenever there's a
// next time to report at all, not whether this specific queued time happened to be computed under a
// deferral (deferIfDue always resolves to a future time by construction, so that distinction can't be
// recovered from the stored time alone).
func (s *sourceManager) Status() *serverapi.SourceStatus {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	st := &serverapi.SourceStatus{
		Source:           s.src,
		Status:           s.state,
		SchedulingPolicy: s.pol,
		LastSnapshot:     s.lastSnapshot,
	}

	if t, ok := s.server.nextTaskTime(s.id, s.src.String(), TaskSnapshot); ok {
		st.NextSnapshotTime = &t

		if reason := s.server.deferralReason(); reason != "" {
			st.DeferredReason = reason
		}
	}

	if st.Status == "UPLOADING" {
		c := s.progress.Snapshot()

		st.UploadCounters = &c

		st.CurrentTask = s.currentTask
	}

	return st
}

func (s *sourceManager) setStatus(stat string) {
	s.sourceMutex.Lock()
	defer s.sourceMutex.Unlock()

	s.state = stat
}

func (s *sourceManager) isPaused() bool {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.paused
}

func (s *sourceManager) setCurrentTaskID(taskID string) {
	s.sourceMutex.Lock()
	defer s.sourceMutex.Unlock()

	s.currentTask = taskID
}

func (s *sourceManager) currentUploader() *upload.Uploader {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.uploader
}

func (s *sourceManager) setUploader(u *upload.Uploader) {
	s.sourceMutex.Lock()
	defer s.sourceMutex.Unlock()

	s.uploader = u
}

func (s *sourceManager) start(ctx context.Context, isLocal bool) {
	s.refreshStatus(ctx)

	go s.run(ctx, isLocal)
}

// run no longer executes scheduled attempts itself -- taskScheduler does that centrally now, resolving
// this sourceManager fresh at execution time (Server.runTask). This just reports status and blocks until
// stopped, the same shape the old runReadOnly already had for a non-local source.
func (s *sourceManager) run(ctx context.Context, isLocal bool) {
	s.wg.Add(1)
	defer s.wg.Done()

	if isLocal {
		if s.isPaused() {
			s.setStatus("PAUSED")
		} else {
			s.setStatus("IDLE")
		}
	} else {
		s.sourceMutex.Lock()
		s.isReadOnly = true
		s.sourceMutex.Unlock()
		s.setStatus("REMOTE")
	}

	<-s.closed

	s.setStatus("STOPPED")
}

func (s *sourceManager) isRunningReadOnly() bool {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.isReadOnly
}

// scheduleSnapshotNow is the UI-triggered "Snapshot now" path: an explicit, manual snapshot request,
// never auto-retried on failure (taskScheduler.RequestManual zeroes a manual task's retry budget via
// classify).
func (s *sourceManager) scheduleSnapshotNow() {
	s.server.requestManualSnapshot(s.id, s.src, s.isPaused())
}

func (s *sourceManager) upload(ctx context.Context) serverapi.SourceActionResponse {
	userLog(ctx).Infof("upload triggered via API: %v", s.src)
	s.scheduleSnapshotNow()

	return serverapi.SourceActionResponse{Success: true}
}

func (s *sourceManager) cancel(ctx context.Context) serverapi.SourceActionResponse {
	userLog(ctx).Debugw("cancel triggered via API", "source", s.src)

	if u := s.currentUploader(); u != nil {
		userLog(ctx).Info("canceling current upload")
		u.Cancel()
	}

	return serverapi.SourceActionResponse{Success: true}
}

func (s *sourceManager) pause(ctx context.Context) serverapi.SourceActionResponse {
	userLog(ctx).Debugw("pause triggered via API", "source", s.src)

	s.sourceMutex.Lock()
	s.paused = true
	s.sourceMutex.Unlock()
	s.setStatus("PAUSED") // no more polling loop to pick this up on its own; set it directly

	if u := s.currentUploader(); u != nil {
		userLog(ctx).Info("canceling current upload")
		u.Cancel()
	}

	s.server.refreshScheduler("source paused")

	return serverapi.SourceActionResponse{Success: true}
}

func (s *sourceManager) resume(ctx context.Context) serverapi.SourceActionResponse {
	userLog(ctx).Debugw("resume triggered via API", "source", s.src)

	s.sourceMutex.Lock()
	s.paused = false
	s.sourceMutex.Unlock()
	s.setStatus("IDLE")

	s.server.refreshScheduler("source unpaused")

	return serverapi.SourceActionResponse{Success: true}
}

func (s *sourceManager) stop(ctx context.Context) {
	if u := s.currentUploader(); u != nil {
		userLog(ctx).Infow("canceling current upload", "src", s.src)
		u.Cancel()
	}

	close(s.closed)
}

func (s *sourceManager) waitUntilStopped() {
	s.wg.Wait()
}

func (s *sourceManager) snapshotInternal(ctx context.Context, ctrl uitask.Controller, result *notifydata.ManifestWithError) error {
	s.setStatus("UPLOADING")

	s.setCurrentTaskID(ctrl.CurrentTaskID())
	defer s.setCurrentTaskID("")

	// check if we got closed while waiting on semaphore
	select {
	case <-s.closed:
		userLog(ctx).Infof("not snapshotting %v because source manager is shutting down", s.src)
		return nil

	default:
	}

	localEntry, err := localfs.NewEntry(s.src.Path)
	if err != nil {
		return errors.Wrap(err, "unable to create local filesystem")
	}

	onUpload := func(int64) {}

	s.sourceMutex.Lock()
	manifestsSinceLastCompleteSnapshot := append([]*snapshot.Manifest(nil), s.manifestsSinceLastCompleteSnapshot...)
	s.sourceMutex.Unlock()

	if len(manifestsSinceLastCompleteSnapshot) > 0 {
		result.Previous = manifestsSinceLastCompleteSnapshot[0]
	}

	//nolint:wrapcheck
	return repo.WriteSession(ctx, s.rep, repo.WriteSessionOptions{
		Purpose: "Source Manager Uploader",
		OnUpload: func(numBytes int64) {
			// extra indirection to allow changing onUpload function later
			// once we have the uploader
			onUpload(numBytes)
		},
	}, func(ctx context.Context, w repo.RepositoryWriter) error {
		userLog(ctx).Debugf("uploading %v", s.src)

		u := upload.NewUploader(w)

		ctrl.OnCancel(u.Cancel)

		policyTree, err := policy.TreeForSource(ctx, w, s.src)
		if err != nil {
			return errors.Wrap(err, "unable to create policy getter")
		}

		// set up progress that will keep counters and report to the uitask.
		prog := &uitaskProgress{
			reportThrottle: throttle{interval: time.Second},
			p:              s.progress,
			ctrl:           ctrl,
		}
		u.Progress = prog
		onUpload = func(numBytes int64) {
			u.Progress.UploadedBytes(numBytes)
		}

		userLog(ctx).Debugf("starting upload of %v", s.src)
		s.setUploader(u)

		manifest, err := u.Upload(ctx, localEntry, policyTree, s.src, manifestsSinceLastCompleteSnapshot...)

		prog.report(true)
		s.setUploader(nil)

		if err != nil {
			return errors.Wrap(err, "upload error")
		}

		result.Manifest = *manifest

		// A run that finds the same root hash as the previous complete snapshot has nothing new to keep: saving it
		// would only add an identical snapshot (and use up a retention slot). The run is still recorded, as an
		// unchanged check of that snapshot (see Server.recordUnchangedCheck).
		if manifest.IncompleteReason == "" && len(manifestsSinceLastCompleteSnapshot) > 0 &&
			manifestsSinceLastCompleteSnapshot[0].RootObjectID() == manifest.RootObjectID() {
			userLog(ctx).Debug("Not saving snapshot because no files have been changed since previous snapshot")

			// flag this for the UI -- without it, a skipped snapshot looks identical to a saved one in
			// the task history (see splitCounters/taskWhat on the GUI side).
			counters := prog.p.UITaskCounters(true)
			counters["No changes"] = uitask.NoticeCounter(1)
			ctrl.ReportCounters(counters)

			result.Unchanged = true

			return nil
		}

		snapshotID, err := snapshot.SaveSnapshot(ctx, w, manifest)
		if err != nil {
			return errors.Wrap(err, "unable to save snapshot")
		}

		// Record the save as soon as it's real (result.Manifest was copied before the save assigned the ID),
		// before applying retention -- a stall or cancellation during retention cleanup must not make an
		// already-durably-saved snapshot look unsaved to callers. In particular, verifyNewData (server.go)
		// uses result.Saved to decide whether this run's new data deserves an AfterSnapshotVerifyNew check;
		// losing that signal here would silently leave genuinely new, already-committed data unverified,
		// with nothing to ever retrigger it since the next attempt would correctly find "no changes".
		result.Manifest.ID = snapshotID
		result.Saved = true

		if _, err := policy.ApplyRetentionPolicy(ctx, w, s.src, true); err != nil {
			return errors.Wrap(err, "unable to apply retention policy")
		}

		userLog(ctx).Debugf("created snapshot %v", snapshotID)

		// manifest.IncompleteReason set (canceled mid-upload, or any other reason the uploader stopped
		// early) means u.Upload only got as far as a checkpoint, not a finished snapshot -- it still
		// returns (manifest, nil error) so a long upload's progress isn't lost on cancellation, but that
		// must not read as a successful run. Returning an error here (instead of falling through to the
		// plain "return nil" below) is what makes the task end CANCELED/FAILED rather than SUCCESS, so
		// emitSnapshotSuccess doesn't fire, lastAttemptFailed and the health checks pick it up, and
		// lastCompleteSnapshot (not this checkpoint) stays what the GUI and Verify key off of.
		if manifest.IncompleteReason != "" {
			return errors.Errorf("snapshot did not complete (%s)", manifest.IncompleteReason)
		}

		return nil
	})
}

// schedulingInputs reads this source's current policy and paused state, fresh -- Server.
// futureSourceInputsLocked's per-source input to taskScheduler.GetFutureTasks.
func (s *sourceManager) schedulingInputs() (pol policy.SchedulingPolicy, verifyPol policy.VerifySchedulingPolicy, paused bool) {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	return s.pol, s.verifyPol, s.paused
}

// verifyInputs reads this source's current last-complete snapshot and effective verify mode/percent,
// fresh -- Server.runTask's TaskVerify dispatch, replacing runScheduledVerify's old inline read. ok is
// false when there's nothing to verify yet.
func (s *sourceManager) verifyInputs() (m *snapshot.Manifest, mode string, percent float64, ok bool) {
	s.sourceMutex.RLock()
	defer s.sourceMutex.RUnlock()

	if s.lastCompleteSnapshot == nil {
		return nil, "", 0, false
	}

	return s.lastCompleteSnapshot, s.verifyPol.EffectiveMode(), s.verifyPol.EffectivePercent(), true
}

func (s *sourceManager) refreshStatus(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	pol, _, _, err := policy.GetEffectivePolicy(ctx, s.rep, s.src)
	if err != nil {
		s.setStatus("FAILED")
		return
	}

	snapshots, err := snapshot.ListSnapshots(ctx, s.rep, s.src)
	if err != nil {
		s.setStatus("FAILED")
		return
	}

	s.sourceMutex.Lock()
	defer s.sourceMutex.Unlock()

	s.pol = pol.SchedulingPolicy
	s.verifyPol = pol.VerifySchedulingPolicy
	s.manifestsSinceLastCompleteSnapshot = nil
	s.lastCompleteSnapshot = nil

	snaps := snapshot.SortByTime(snapshots, true)
	if len(snaps) > 0 {
		s.lastSnapshot = snaps[0]
		for _, sn := range snaps {
			s.manifestsSinceLastCompleteSnapshot = append(s.manifestsSinceLastCompleteSnapshot, sn)

			// complete snapshot, end here
			if sn.IncompleteReason == "" {
				s.lastCompleteSnapshot = sn
				break
			}
		}
	} else {
		s.lastSnapshot = nil
	}
}

type uitaskProgress struct {
	reportThrottle throttle
	p              *upload.CountingUploadProgress
	ctrl           uitask.Controller
}

// report reports the current progress to UITask.
func (t *uitaskProgress) report(final bool) {
	t.ctrl.ReportCounters(t.p.UITaskCounters(final))
}

// maybeReport occasionally reports current progress to UI task.
func (t *uitaskProgress) maybeReport() {
	t.reportThrottle.Trigger(func() { t.report(false) })
}

// Enabled implements UploadProgress, always returns true.
func (t *uitaskProgress) Enabled() bool {
	return true
}

// UploadStarted is emitted once at the start of an upload.
func (t *uitaskProgress) UploadStarted() {
	t.p.UploadStarted()
	t.maybeReport()
}

// UploadFinished is emitted once at the end of an upload.
func (t *uitaskProgress) UploadFinished() {
	t.p.UploadFinished()
	t.maybeReport()
}

// CachedFile is emitted whenever uploader reuses previously uploaded entry without hashing the file.
func (t *uitaskProgress) CachedFile(path string, size int64) {
	t.p.CachedFile(path, size)
	t.maybeReport()
}

// HashingFile is emitted at the beginning of hashing of a given file.
func (t *uitaskProgress) HashingFile(fname string) {
	t.p.HashingFile(fname)
	t.maybeReport()
}

// FinishedHashingFile is emitted at the end of hashing of a given file.
func (t *uitaskProgress) FinishedHashingFile(fname string, numBytes int64) {
	t.p.FinishedHashingFile(fname, numBytes)
	t.maybeReport()
}

// FinishedFile is emitted when the system is done examining a file.
func (t *uitaskProgress) FinishedFile(fname string, err error) {
	t.p.FinishedFile(fname, err)
	t.maybeReport()
}

// HashedBytes is emitted while hashing any blocks of bytes.
func (t *uitaskProgress) HashedBytes(numBytes int64) {
	t.p.HashedBytes(numBytes)
	t.maybeReport()
}

// Error is emitted when an error is encountered.
func (t *uitaskProgress) Error(path string, err error, isIgnored bool) {
	t.p.Error(path, err, isIgnored)
	t.maybeReport()
}

// UploadedBytes is emitted whenever bytes are written to the blob storage.
func (t *uitaskProgress) UploadedBytes(numBytes int64) {
	t.p.UploadedBytes(numBytes)
	t.maybeReport()
}

// StartedDirectory is emitted whenever a directory starts being uploaded.
func (t *uitaskProgress) StartedDirectory(dirname string) {
	t.p.StartedDirectory(dirname)
	t.maybeReport()

	t.ctrl.ReportProgressInfo(dirname)
}

// FinishedDirectory is emitted whenever a directory is finished uploading.
func (t *uitaskProgress) FinishedDirectory(dirname string) {
	t.p.FinishedDirectory(dirname)
	t.maybeReport()
}

// ExcludedFile is emitted whenever a file is excluded.
func (t *uitaskProgress) ExcludedFile(fname string, numBytes int64) {
	t.p.ExcludedFile(fname, numBytes)
	t.maybeReport()
}

// ExcludedDir is emitted whenever a directory is excluded.
func (t *uitaskProgress) ExcludedDir(dirname string) {
	t.p.ExcludedDir(dirname)
	t.maybeReport()
}

// EstimatedDataSize is emitted whenever the size of upload is estimated.
func (t *uitaskProgress) EstimatedDataSize(fileCount, totalBytes int64) {
	t.p.EstimatedDataSize(fileCount, totalBytes)
	t.maybeReport()
}

// EstimationParameters returns parameters to be used for estimation.
func (t *uitaskProgress) EstimationParameters() upload.EstimationParameters {
	return t.p.EstimationParameters()
}

func newSourceManager(src snapshot.SourceInfo, server *Server, id string, rep repo.Repository) *sourceManager {
	m := &sourceManager{
		id:       id,
		src:      src,
		rep:      rep,
		server:   server,
		state:    "UNKNOWN",
		closed:   make(chan struct{}),
		progress: &upload.CountingUploadProgress{},
	}

	m.restoreLastRun(server)

	return m
}

// restoreLastRun picks up, from the task history, how this source's last snapshot task ended, so "checked,
// unchanged" survives a restart.
func (s *sourceManager) restoreLastRun(server *Server) {
	if server == nil || server.options.TaskHistory == nil {
		return
	}

	finished, unchanged, ok, err := server.options.TaskHistory.LastSnapshotRun(s.id, s.src.String())
	if err != nil || !ok {
		return
	}

	s.setLastRunAt(finished, unchanged)
}
