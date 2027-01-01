package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDeferralReasonForMatchesKeepAwakeSurvivability checks deferralReasonFor against every combination in
// Table 1 of the design discussion: a scheduled attempt should be deferred in exactly the situations where
// keepAwake (keepawake.go) could not have held the system awake for a running one anyway. Lid open always
// survives (idle-sleep prevention alone covers it, on either power source or preference mode), so only the
// lid-closed rows can defer.
func TestDeferralReasonForMatchesKeepAwakeSurvivability(t *testing.T) {
	cases := []struct {
		name          string
		lidClosed     bool
		onAC          bool
		keepAwakeMode string
		wantDeferred  bool
	}{
		{"lid open, AC, idle mode", false, true, "idle", false},
		{"lid open, battery, idle mode", false, false, "idle", false},
		{"lid open, AC, ac mode", false, true, "ac", false},
		{"lid open, battery, ac mode", false, false, "ac", false},
		{"lid closed, AC, ac mode -- the one preference that actually survives", true, true, "ac", false},
		{"lid closed, AC, idle mode -- -i never blocks lid-close sleep", true, true, "idle", true},
		{"lid closed, battery, ac mode -- -s is inert off AC", true, false, "ac", true},
		{"lid closed, battery, idle mode", true, false, "idle", true},
		{"lid closed, AC, empty preference -- keepAwake's own mode != \"ac\" => \"idle\"", true, true, "", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reason := deferralReasonFor(c.lidClosed, c.onAC, c.keepAwakeMode)
			if c.wantDeferred {
				require.NotEmpty(t, reason, "expected a deferral reason")
			} else {
				require.Empty(t, reason, "expected no deferral, got: %v", reason)
			}
		})
	}
}

// TestDeferralReasonForNamesACWhenOnACAndNotACMode confirms the two deferred messages actually differ by
// power source, so the UI (and the person reading it) is told the right fix: pick a different preference on
// AC, or wait/plug in on battery.
func TestDeferralReasonForNamesACWhenOnACAndNotACMode(t *testing.T) {
	onACReason := deferralReasonFor(true, true, "idle")
	onBatteryReason := deferralReasonFor(true, false, "idle")

	require.Contains(t, onACReason, "Prevent idle sleep")
	require.NotEqual(t, onACReason, onBatteryReason)
}

// TestStableDeferralReasonReturnsImmediatelyWhenAlreadyDeferred confirms an already-deferred reading
// short-circuits: no reason to wait and recheck when the first read already says "don't start."
func TestStableDeferralReasonReturnsImmediatelyWhenAlreadyDeferred(t *testing.T) {
	reason := stableDeferralReasonUsing(
		func() string { return "Lid closed on battery" },
		func(time.Duration) { t.Fatal("sleep should not be called when already deferred") },
	)

	require.Equal(t, "Lid closed on battery", reason)
}

// TestStableDeferralReasonRechecksAClearReading is the fix for the bug confirmed live 2026-11-29: a
// power-nap DarkWake blip can report "clear" for a moment before the system sleeps again. An initially
// clear reading must not be trusted alone -- it's rechecked once, after stabilityCheckDelay, and the
// second, now-deferred answer must win.
func TestStableDeferralReasonRechecksAClearReading(t *testing.T) {
	calls := 0
	sleepCalls := 0

	reason := stableDeferralReasonUsing(
		func() string {
			calls++
			if calls == 1 {
				return ""
			}

			return "Lid closed on battery"
		},
		func(d time.Duration) {
			sleepCalls++
			require.Equal(t, stabilityCheckDelay, d)
		},
	)

	require.Equal(t, "Lid closed on battery", reason)
	require.Equal(t, 2, calls)
	require.Equal(t, 1, sleepCalls)
}

// TestStableDeferralReasonConfirmsAGenuinelyStableReading confirms a reading that's clear both times --
// the normal, lid-open case -- is reported clear, not held back forever just because it's checked twice.
func TestStableDeferralReasonConfirmsAGenuinelyStableReading(t *testing.T) {
	reason := stableDeferralReasonUsing(
		func() string { return "" },
		func(time.Duration) {},
	)

	require.Empty(t, reason)
}

// TestCurrentPowerStateCachesWithinTTL confirms lidIsClosed/onACPower (each a subprocess call) are not
// re-run on every request -- only after powerStateCacheTTL has elapsed. Checked via powerStateCheckedAt
// itself rather than mocking the OS calls: a second call within the TTL must leave it untouched.
func TestCurrentPowerStateCachesWithinTTL(t *testing.T) {
	origTTL := powerStateCacheTTL
	t.Cleanup(func() { powerStateCacheTTL = origTTL })
	powerStateCacheTTL = time.Hour // long enough that this test's own runtime can't cross it

	currentPowerState() // ensure at least one real check has happened, populating powerStateCheckedAt

	powerStateMu.Lock()
	firstCheckedAt := powerStateCheckedAt
	powerStateMu.Unlock()

	currentPowerState()

	powerStateMu.Lock()
	secondCheckedAt := powerStateCheckedAt
	powerStateMu.Unlock()

	require.Equal(t, firstCheckedAt, secondCheckedAt, "a second call within the TTL must not re-check")
}

// TestCurrentPowerStateKeepsLastGoodValueOnError confirms a failed lidIsClosedFunc/onACPowerFunc read
// (ok == false, e.g. a transient ioreg/pmset failure around a sleep/wake transition) leaves the
// previously cached value alone rather than silently flipping it to the old false-on-error default --
// an inconclusive read must never look identical to a confirmed "lid open."
func TestCurrentPowerStateKeepsLastGoodValueOnError(t *testing.T) {
	origLid, origAC := lidIsClosedFunc, onACPowerFunc
	origTTL := powerStateCacheTTL

	t.Cleanup(func() {
		lidIsClosedFunc, onACPowerFunc = origLid, origAC
		powerStateCacheTTL = origTTL

		powerStateMu.Lock()
		powerStateCheckedAt = time.Time{}
		powerStateMu.Unlock()
	})

	powerStateCacheTTL = 0 // force a refresh on every call

	lidIsClosedFunc = func() (bool, bool) { return true, true }
	onACPowerFunc = func() (bool, bool) { return false, true }

	lidClosed, onAC := currentPowerState()
	require.True(t, lidClosed)
	require.False(t, onAC)

	// A later read fails -- must not clobber the confirmed "lid closed, on battery" state above.
	lidIsClosedFunc = func() (bool, bool) { return false, false }
	onACPowerFunc = func() (bool, bool) { return true, false }

	lidClosed, onAC = currentPowerState()
	require.True(t, lidClosed, "a failed read must not overwrite the last known-good lid state")
	require.False(t, onAC, "a failed read must not overwrite the last known-good power-source state")
}

// TestStableDeferralReasonDefersWhenTheSystemSleptDuringTheWait is the gap seen live 2026-01-01: the wait
// began in one DarkWake and the Mac slept for minutes before it ended. The monotonic clock skipped the nap,
// so the second reading came moments after the next wake and agreed with the first. Timed on the wall clock,
// a wait that took far longer than asked is treated as "the system slept" and is not trusted.
func TestStableDeferralReasonDefersWhenTheSystemSleptDuringTheWait(t *testing.T) {
	orig := wallNow
	t.Cleanup(func() { wallNow = orig })

	now := time.Date(2027, 1, 1, 7, 2, 20, 0, time.UTC)
	wallNow = func() time.Time { return now }

	reason := stableDeferralReasonUsing(
		func() string { return "" },
		func(d time.Duration) { now = now.Add(d + 5*time.Minute) }, // the wait spanned a five-minute sleep
	)

	require.Contains(t, reason, "went to sleep")
}

// TestStableDeferralReasonTrustsAWaitThatTookAboutAsLongAsAsked confirms ordinary scheduling delay is not
// mistaken for a sleep.
func TestStableDeferralReasonTrustsAWaitThatTookAboutAsLongAsAsked(t *testing.T) {
	orig := wallNow
	t.Cleanup(func() { wallNow = orig })

	now := time.Date(2027, 1, 1, 7, 2, 20, 0, time.UTC)
	wallNow = func() time.Time { return now }

	reason := stableDeferralReasonUsing(
		func() string { return "" },
		func(d time.Duration) { now = now.Add(d + time.Second) },
	)

	require.Empty(t, reason)
}

// TestCurrentPowerStateIsStaleAfterASleep confirms the power-state cache ages on the wall clock: a reading
// taken before a nap is not "a few seconds old" just because the monotonic clock stood still.
func TestCurrentPowerStateIsStaleAfterASleep(t *testing.T) {
	origWall, origLid, origAC := wallNow, lidIsClosedFunc, onACPowerFunc
	t.Cleanup(func() {
		wallNow, lidIsClosedFunc, onACPowerFunc = origWall, origLid, origAC
		powerStateMu.Lock()
		powerStateCheckedAt = time.Time{}
		powerStateMu.Unlock()
	})

	now := time.Date(2027, 1, 1, 7, 2, 20, 0, time.UTC)
	wallNow = func() time.Time { return now }
	lidClosed := false
	lidIsClosedFunc = func() (bool, bool) { return lidClosed, true }
	onACPowerFunc = func() (bool, bool) { return false, true }

	powerStateMu.Lock()
	powerStateCheckedAt = time.Time{}
	powerStateMu.Unlock()

	got, _ := currentPowerState()
	require.False(t, got)

	lidClosed = true
	now = now.Add(2 * time.Second)

	got, _ = currentPowerState()
	require.False(t, got, "within the TTL the cached reading is used")

	now = now.Add(5 * time.Minute) // a sleep: wall time moved on, and a fresh read must follow

	got, _ = currentPowerState()
	require.True(t, got)
}

// TestShouldRunDeepCheckWaitsForTheGate confirms the daily health check is held back exactly when the
// power/lid gate defers, and that the gate is not consulted at all when the check isn't due.
func TestShouldRunDeepCheckWaitsForTheGate(t *testing.T) {
	never := func() string { t.Fatal("the gate must not be asked when nothing is due"); return "" }

	require.False(t, shouldRunDeepCheck(false, never))
	require.True(t, shouldRunDeepCheck(true, func() string { return "" }))
	require.False(t, shouldRunDeepCheck(true, func() string { return "Lid closed on battery" }))
}
