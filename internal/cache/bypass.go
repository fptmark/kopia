package cache

import "context"

type bypassKey struct{}

// bypassScope says which caches a context's reads skip.
type bypassScope int

const (
	bypassNone bypassScope = iota
	bypassFileData
	bypassAll
)

// WithBypass returns a context whose content reads go straight to the repository's storage: they neither
// look in the cache nor leave anything in it, for file data and folder listings alike. A read-back that has to
// prove what the target really holds (a verify) must use it, or a copy already on this machine's disk answers
// instead of the target.
func WithBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassKey{}, bypassAll)
}

// WithBypassFileData is WithBypass for file data only: folder listings (the metadata cache) are still served from
// and kept in the cache. A read that touches each piece of file data once (a restore, a download, maintenance
// rewriting packs) gains nothing from a copy on this machine's disk, but walking the folders is what the metadata
// cache is for.
func WithBypassFileData(ctx context.Context) context.Context {
	if scope(ctx) == bypassAll {
		return ctx
	}

	return context.WithValue(ctx, bypassKey{}, bypassFileData)
}

func scope(ctx context.Context) bypassScope {
	s, _ := ctx.Value(bypassKey{}).(bypassScope)

	return s
}

// Bypassed reports whether ctx came from WithBypass, which skips every cache.
func Bypassed(ctx context.Context) bool {
	return scope(ctx) == bypassAll
}

// bypassedBy reports whether a read through a cache that fetches whole blobs (the metadata cache, when
// wholeBlobs is true) or content ranges (the file data cache) must skip it.
func bypassedBy(ctx context.Context, wholeBlobs bool) bool {
	switch scope(ctx) {
	case bypassAll:
		return true
	case bypassFileData:
		return !wholeBlobs
	default:
		return false
	}
}
