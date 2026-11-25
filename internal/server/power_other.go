//go:build !darwin

package server

// lidIsClosed is a no-op on platforms with no lid or no simple way to ask: never holds back a schedule.
func lidIsClosed() bool { return false }

// onACPower is a no-op on platforms with no simple way to ask; see lidIsClosed.
func onACPower() bool { return false }
