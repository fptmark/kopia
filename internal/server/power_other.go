//go:build !darwin

package server

// lidIsClosed is a no-op on platforms with no lid or no simple way to ask: never holds back a schedule.
// This is a confirmed answer (ok == true), not an unknown one -- it deliberately always reports "open".
func lidIsClosed() (closed, ok bool) { return false, true }

// onACPower is a no-op on platforms with no simple way to ask; see lidIsClosed.
func onACPower() (onAC, ok bool) { return false, true }
