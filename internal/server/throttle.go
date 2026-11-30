package server

import (
	"sync/atomic"
	"time"

	"github.com/kopia/kopia/internal/clock"
)

// throttle bounds how often fn actually runs, for a caller that may trigger it as often as it likes (once
// per file in an upload, once per object in a verify) without that turning into one UI/task-store write per
// item. The same at-most-once-per-interval idiom used to be implemented separately for upload progress
// (uitaskProgress.maybeReport, source_manager.go) and verify progress (snapVerify.report,
// snapshot_verify.go) -- this is the one shared version both now use. Zero value is ready to use (fires on
// its first Trigger).
type throttle struct {
	interval time.Duration
	next     atomic.Int64 // unix nanos; Trigger only runs fn once this has passed
}

func newThrottle(interval time.Duration) *throttle {
	return &throttle{interval: interval}
}

// Trigger runs fn, but at most once per interval. Concurrent callers only ever run fn once per interval
// between them -- the ones that lose the race just return.
func (t *throttle) Trigger(fn func()) {
	n := clock.Now().UnixNano()

	next := t.next.Load()
	if n < next || !t.next.CompareAndSwap(next, n+t.interval.Nanoseconds()) {
		return
	}

	fn()
}
