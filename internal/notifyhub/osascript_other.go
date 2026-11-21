//go:build !darwin

package notifyhub

// SystemProviders has no senders outside macOS: mac notifications and iMessage have no portable equivalent.
// Email (BuiltinProviders) works the same on every platform.
func SystemProviders() map[string]Provider { return nil }
