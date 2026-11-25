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

// currentPowerState returns whether the lid is closed and whether the system is on AC power, refreshing at
// most once per powerStateCacheTTL rather than on every caller's own request.
func currentPowerState() (lidClosed, onAC bool) {
	powerStateMu.Lock()
	defer powerStateMu.Unlock()

	if time.Since(powerStateCheckedAt) > powerStateCacheTTL {
		powerStateLidClosed = lidIsClosed()
		powerStateOnAC = onACPower()
		powerStateCheckedAt = time.Now()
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
