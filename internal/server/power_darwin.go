//go:build darwin

package server

import (
	"os/exec"
	"strings"
)

// lidIsClosed reports whether ioreg says the lid (clamshell) is currently closed. ok is false only when
// the ioreg call itself fails -- an inconclusive read, never to be treated as a confirmed "lid open" (see
// currentPowerState, which keeps the last known-good value instead of overwriting it on ok == false).
func lidIsClosed() (closed, ok bool) {
	out, err := exec.Command("ioreg", "-r", "-k", "AppleClamshellState", "-d", "4").Output() //nolint:gosec,noctx
	if err != nil {
		return false, false
	}

	return strings.Contains(string(out), `"AppleClamshellState" = Yes`), true
}

// onACPower reports whether pmset says the system is currently drawing from AC power. ok is false only
// when the pmset call itself fails; see lidIsClosed.
func onACPower() (onAC, ok bool) {
	out, err := exec.Command("pmset", "-g", "batt").Output() //nolint:gosec,noctx
	if err != nil {
		return false, false
	}

	return strings.Contains(string(out), "AC Power"), true
}
