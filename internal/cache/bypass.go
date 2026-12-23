package cache

import "context"

type bypassKey struct{}

// WithBypass returns a context whose content reads go straight to the repository's storage: they neither
// look in the cache nor leave anything in it. A read-back that has to prove what the target really holds
// (a verify) must use it, or a copy already on this machine's disk answers instead of the target; a restore
// uses it so a one-off read of the data does not fill the cache.
func WithBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassKey{}, true)
}

// Bypassed reports whether ctx came from WithBypass.
func Bypassed(ctx context.Context) bool {
	b, _ := ctx.Value(bypassKey{}).(bool)
	return b
}
