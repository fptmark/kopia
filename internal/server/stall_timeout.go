package server

import (
	"context"
	"time"

	"github.com/kopia/kopia/internal/clock"
)

// defaultStorageStallTimeout is used when the StorageStallTimeoutSeconds UI preference is unset (0): the
// same 30s default uitask.Manager itself falls back to, spelled out here so a bad/negative stored value
// degrades to the same safe default rather than disabling the watchdog outright.
const defaultStorageStallTimeout = 30 * time.Second

// storageStallTimeout is read fresh for every running task (see uitask.Manager.StallTimeout), so changing
// the preference in the GUI takes effect on the very next Snapshot/Verify/Maintenance without a server
// restart.
func (s *Server) storageStallTimeout() time.Duration {
	p, err := getUIPreferencesOrEmpty(s)
	if err != nil || p.StorageStallTimeoutSeconds <= 0 {
		return defaultStorageStallTimeout
	}

	return time.Duration(p.StorageStallTimeoutSeconds) * time.Second
}

// defaultWakeGrace is used when the WakeGraceSeconds UI preference is unset (0) or invalid, and whenever s is
// nil (a verifier built without a Server, as some tests do). Replaces a previous hardcoded 90-minute
// constant that was never measured against how long a connection actually takes to settle after a real
// sleep/wake -- 5 minutes is a deliberately conservative interim value pending that measurement, not a
// considered final answer.
const defaultWakeGrace = 5 * time.Minute

// wakeGraceDuration is how long, after watchForSleep detects a gap consistent with the machine having just
// woken from sleep, background work stays deferred and stale-snapshot reporting and snapshot-failure
// notifications stay quiet. Read fresh on every detected gap, so changing the preference in the GUI takes
// effect on the next wake without a server restart.
func (s *Server) wakeGraceDuration() time.Duration {
	if s == nil {
		return defaultWakeGrace
	}

	p, err := getUIPreferencesOrEmpty(s)
	if err != nil || p.WakeGraceSeconds <= 0 {
		return defaultWakeGrace
	}

	return time.Duration(p.WakeGraceSeconds) * time.Second
}

// wakeHeartbeat is how often watchForSleep checks for a gap in wall-clock continuity -- much finer than the
// health check's own 10-minute quick tick, so a snapshot that fails in the first minute after a real wake
// is still covered by justWokeFromSleep, not just whatever the health check's own next tick happens to
// notice first.
const wakeHeartbeat = 60 * time.Second

// wakeSleepGap is how much later than scheduled a heartbeat has to land before it's treated as "the process
// was probably asleep or suspended," scaled to wakeHeartbeat the same way the health check used to scale its
// own threshold to its slower tick.
const wakeSleepGap = 3 * wakeHeartbeat

// watchForSleep is the one place that notices the process has resumed from a gap in wall-clock continuity
// wide enough that work scheduled during it could not have run. It runs for the server's whole lifetime
// (stopped only by ctx, same as the scheduler and the notification hub's summaries). A fresh start gets the
// same grace period as a detected wake: either way, anything due during the downtime couldn't have run.
func (s *Server) watchForSleep(ctx context.Context) {
	now := clock.Now()

	s.wakeMu.Lock()
	s.wakeLastTick = now
	s.wakeGraceUntil = now.Add(s.wakeGraceDuration())
	s.wakeMu.Unlock()

	ticker := time.NewTicker(wakeHeartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		now := clock.Now()

		s.wakeMu.Lock()
		if gap := now.Sub(s.wakeLastTick); gap > wakeSleepGap {
			s.wakeGraceUntil = now.Add(s.wakeGraceDuration())
		}
		s.wakeLastTick = now
		s.wakeMu.Unlock()
	}
}

// wokeUntil is when the current wake grace period (if any) ends -- zero when none is active. Exposed
// separately from justWokeFromSleep so a caller can say when normal reporting resumes, the way the health
// check's "not checked yet" message does.
func (s *Server) wokeUntil() time.Time {
	if s == nil {
		return time.Time{}
	}

	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()

	return s.wakeGraceUntil
}

// justWokeFromSleep reports whether the process is still inside a just-woken grace period: see
// watchForSleep. A nil Server (some verifier tests build one without one) is never treated as having just
// woken, same as wakeGraceDuration's own nil handling.
func (s *Server) justWokeFromSleep() bool {
	return clock.Now().Before(s.wokeUntil())
}
