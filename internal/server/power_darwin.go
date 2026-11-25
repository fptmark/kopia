//go:build darwin

package server

import (
	"os/exec"
	"strings"
)

// lidIsClosed reports whether ioreg says the lid (clamshell) is currently closed.
func lidIsClosed() bool {
	out, err := exec.Command("ioreg", "-r", "-k", "AppleClamshellState", "-d", "4").Output() //nolint:gosec,noctx
	if err != nil {
		return false
	}

	return strings.Contains(string(out), `"AppleClamshellState" = Yes`)
}

// onACPower reports whether pmset says the system is currently drawing from AC power.
func onACPower() bool {
	out, err := exec.Command("pmset", "-g", "batt").Output() //nolint:gosec,noctx
	if err != nil {
		return false
	}

	return strings.Contains(string(out), "AC Power")
}
