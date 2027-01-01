package server

import (
	"sync"
	"time"
)

// powerStateCacheTTL bounds how often lidIsClosed/onACPower actually run -- each spawns a subprocess, and
// every source's scheduler refresh and every Status() call would otherwise ask again on its own. Var, not
// const, so a test can shorten it.
var powerStateCacheTTL = 5 * time.Second

var (
	powerStateMu        sync.Mutex
	powerStateCheckedAt time.Time
	powerStateLidClosed bool
	powerStateOnAC      bool
)

// wallNow is the wall clock with Go's monotonic reading stripped. The monotonic clock does not advance while
// the Mac is asleep, so a time.Since or time.Sleep measured on it silently leaves out every nap -- a "30 second"
// wait can span minutes of real sleep and end the moment the system wakes, and a cache "refreshed 2 seconds
// ago" can be a reading taken before the whole night. Var so a test can script it.
var wallNow = func() time.Time { return time.Now().Round(0) }

// lidIsClosedFunc/onACPowerFunc indirect to the real, platform-specific lidIsClosed/onACPower so
// power_test.go can substitute a scripted answer (including ok == false) without shelling out.
var (
	lidIsClosedFunc = lidIsClosed
	onACPowerFunc   = onACPower
)

// currentPowerState returns whether the lid is closed and whether the system is on AC power, refreshing at
// most once per powerStateCacheTTL rather than on every caller's own request. A refresh that can't get a
// real answer (lidIsClosedFunc/onACPowerFunc's ok == false, e.g. a transient ioreg/pmset failure around a
// sleep/wake transition) keeps the last known-good value instead of overwriting it with a wrong default --
// an inconclusive read must never look identical to a confirmed "lid open."
func currentPowerState() (lidClosed, onAC bool) {
	powerStateMu.Lock()
	defer powerStateMu.Unlock()

	if wallNow().Sub(powerStateCheckedAt) > powerStateCacheTTL {
		if lc, ok := lidIsClosedFunc(); ok {
			powerStateLidClosed = lc
		}

		if ac, ok := onACPowerFunc(); ok {
			powerStateOnAC = ac
		}

		powerStateCheckedAt = wallNow()
	}

	return powerStateLidClosed, powerStateOnAC
}

// deferralReason reports why a scheduled snapshot or verify that is otherwise due right now should instead
// be held back, given the current power/lid state and the KeepAwake preference -- exactly the combinations
// in which keepAwake (keepawake.go) cannot actually hold the system awake for the attempt's duration: lid
// closed, and not (AC power with the "ac" mode, the only one that also blocks lid-close sleep, and only on
// AC). Empty when there is nothing to defer for. Never affects a manually-triggered run.
func (s *Server) deferralReason() string {
	lidClosed, onAC := currentPowerState()

	p, err := getUIPreferencesOrEmpty(s)
	keepAwakeMode := ""

	if err == nil {
		keepAwakeMode = p.KeepAwake
	}

	return deferralReasonFor(lidClosed, onAC, keepAwakeMode)
}

// deferralReasonFor is deferralReason's pure decision logic, factored out so it can be tested directly
// against every combination without shelling out to pmset/ioreg or reading real preferences -- see
// power_test.go. Mirrors keepAwake's own mode-selection exactly (mode != "ac" => "idle"), so this is never a
// second, independently-arrived-at answer to "would the system stay awake," just that same logic checked
// earlier, before a doomed attempt starts rather than after it's already stuck.
func deferralReasonFor(lidClosed, onAC bool, keepAwakeMode string) string {
	if !lidClosed {
		return ""
	}

	if keepAwakeMode == "ac" && onAC {
		return ""
	}

	if onAC {
		return `Lid closed -- "Prevent idle sleep" doesn't keep the system awake with the lid closed; switch the Power preference to "Also prevent lid-close sleep on AC power" to avoid this.`
	}

	return "Lid closed on battery -- macOS won't stay awake in this state no matter what the preference says; deferred until the lid opens or it's plugged in."
}

// stabilityCheckDelay is how long stableDeferralReason waits before re-checking an initially-clear
// reading, so a power-nap DarkWake blip -- a few seconds awake, sandwiched between long sleeps -- can't
// pass this check moments before the system sleeps again and stalls whatever just started. Confirmed live
// 2026-11-29: a 2+ hour cycle of ~2-21s DarkWake windows separated by 200-900s of real sleep, each started
// Snapshot/Maintenance run landing in one of those windows. Comfortably longer than the longest observed
// window and longer than powerStateCacheTTL, so the recheck is a genuinely fresh read, not the same cached
// answer. Scheduled triggers aren't latency-sensitive (a manual run never goes through this path at all),
// so the added wait costs nothing real. Var, not const, so a test can shorten it.
var stabilityCheckDelay = 30 * time.Second

// stableDeferralReason is deferralReason, but used only at the moment a scheduled task is actually about
// to start -- not for Status() or due-time display (deferIfDue), where a quick, possibly-stale answer is
// harmless because this check runs again before anything really begins, and a manual run never goes
// through either path at all. A single instantaneous "clear" reading isn't trusted alone: if the first
// check already defers, that's returned immediately; otherwise it waits stabilityCheckDelay and checks
// once more, reporting "clear to proceed" only if both agree.
//
// Called from exactly one place now: taskScheduler.Execute (task_scheduler.go), immediately before
// run(), and only for Origin == OriginScheduled tasks -- a manual request or an AfterSnapshotVerify
// follow-up never goes through this check, matching every old call site (scheduleAutomaticSnapshot/
// scheduleAutomaticVerify in source_manager.go, srvMaintenance.trigger, both since deleted) exactly: each
// was the scheduler's own automatic trigger, never a manual one. It's needed there because the scheduler
// (internal/scheduler) arms a timer for a due time computed potentially minutes or hours earlier and fires
// it unconditionally, with no recheck of its own. deferIfDue, consulted only while computing that due time
// (now inside taskScheduler.GetFutureTasks), could see the lid open then; if it closes before the timer
// fires, nothing re-evaluates until this call. Deferring there instead of proceeding anyway costs nothing:
// GetFutureTasks's own next period recomputes regardless, and by then the due time is in the past, so
// deferIfDue correctly pushes it out deferRecheckInterval from now.
func (s *Server) stableDeferralReason() string {
	return stableDeferralReasonUsing(s.deferralReason, time.Sleep)
}

// stableDeferralReasonUsing is stableDeferralReason's logic, parameterized so power_test.go can drive it
// with a scripted reasonFunc and a no-op sleep instead of a real clock and a real wait -- same pattern
// deferralReasonFor already uses to stay testable without shelling out.
//
// The wait is timed on the wall clock (wallNow). time.Sleep runs on the monotonic clock, which stands still
// while the Mac sleeps, so a DarkWake blip that starts this wait and then sleeps for minutes would resume it on
// the next wake, with only the few seconds left, and the "second reading" would be taken moments after a
// wake -- the very moment this check exists to distrust. Confirmed 2026-01-01 from the server log: the gate
// began at 07:02:20, the Mac slept until 07:07:18, and the task started 23 seconds after that wake. If the
// wall clock shows the wait took much longer than asked, the system slept in the middle of it, so it is
// reported as deferred and tried again later.
func stableDeferralReasonUsing(reasonFunc func() string, sleep func(time.Duration)) string {
	if reason := reasonFunc(); reason != "" {
		return reason
	}

	started := wallNow()

	sleep(stabilityCheckDelay)

	if wallNow().Sub(started) > stabilityCheckDelay+stabilitySleepSlack {
		return "The system went to sleep while checking that it was staying awake -- deferred until it is stable."
	}

	return reasonFunc()
}

// stabilitySleepSlack is how much longer than stabilityCheckDelay the wait may take on the wall clock before
// it is taken to have spanned a sleep rather than an ordinary scheduling delay. Var so a test can change it.
var stabilitySleepSlack = 10 * time.Second

// shouldRunDeepCheck reports whether the daily health check may start now. It is a long read of the whole
// repository, so like a scheduled snapshot it must not start while the system is about to sleep and stall it:
// the check is held back (and tried again at the next tick) whenever the power/lid gate says so. Nothing is
// asked of the gate unless the check is due.
func shouldRunDeepCheck(due bool, stableReason func() string) bool {
	return due && stableReason() == ""
}
