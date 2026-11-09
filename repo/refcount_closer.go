package repo

import (
	"context"
	stderrors "errors"
	"sync"
)

// closeFunc is a function to invoke when the last repository reference is closed.
type closeFunc func(ctx context.Context) error

// errAlreadyClosed is returned by addRef when the resource has already been fully closed. This is a benign,
// expected outcome of ordinary concurrency -- e.g. a new request can legitimately race with the last
// release, such as a request arriving right as the server shuts down -- so it must fail cleanly for just
// that one caller, never panic the whole process.
var errAlreadyClosed = stderrors.New("repository is already closed")

type refCountedCloser struct {
	// mu guards refCount and closed together so that addRef (check closed, then increment) and Close
	// (decrement, then check-and-set closed) can never interleave: without a single lock covering both
	// steps, addRef could observe closed==false and then increment after Close has already committed to
	// tearing the resource down, resurrecting a reference on something mid-shutdown.
	mu       sync.Mutex
	refCount int32
	closed   bool

	closers []closeFunc
}

// Close decrements reference counter and invokes cleanup functions after last reference has been released.
func (c *refCountedCloser) Close(ctx context.Context) error {
	shouldClose := false

	c.mu.Lock()
	c.refCount--

	if c.refCount == 0 {
		if c.closed {
			c.mu.Unlock()
			panic("already closed") // Close() firing twice on the same resource is an internal bug, not a benign race.
		}

		c.closed = true
		shouldClose = true
	}
	c.mu.Unlock()

	if !shouldClose {
		return nil
	}

	var errors []error

	for _, closer := range c.closers {
		errors = append(errors, closer(ctx))
	}

	return stderrors.Join(errors...)
}

// addRef adds a reference, or returns errAlreadyClosed if the resource has already been closed -- see
// errAlreadyClosed's doc comment. Every caller already returns an error from its own enclosing function, so
// this propagates cleanly with no further signature changes needed up the stack.
func (c *refCountedCloser) addRef() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return errAlreadyClosed
	}

	c.refCount++

	return nil
}

func (c *refCountedCloser) registerEarlyCloseFunc(f closeFunc) {
	c.closers = append(c.closers, append([]closeFunc(nil), f)...)
}

func newRefCountedCloser(f ...closeFunc) *refCountedCloser {
	rcc := &refCountedCloser{
		closers: f,
	}

	// cannot fail: rcc has no other reference yet, so it cannot possibly already be closed.
	_ = rcc.addRef()

	return rcc
}
