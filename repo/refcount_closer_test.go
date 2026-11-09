package repo

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRefCountedCloser_AddRefAfterFullyClosedReturnsError(t *testing.T) {
	rcc := newRefCountedCloser()

	require.NoError(t, rcc.Close(context.Background()))

	require.ErrorIs(t, rcc.addRef(), errAlreadyClosed)
}

func TestRefCountedCloser_AddRefKeepsResourceAliveAcrossConcurrentClose(t *testing.T) {
	closed := false

	rcc := newRefCountedCloser(func(context.Context) error {
		closed = true
		return nil
	})

	require.NoError(t, rcc.addRef())

	// drop the base ref -- one ref (ours) is still outstanding, so the real close must not run yet.
	require.NoError(t, rcc.Close(context.Background()))
	require.False(t, closed)

	require.NoError(t, rcc.Close(context.Background()))
	require.True(t, closed)
}

// TestRefCountedCloser_ConcurrentAddRefAndCloseNeverPanics is a regression test for the race behind a real
// crash: a new caller's addRef() racing against the last Close() must always resolve cleanly one way or the
// other (the new ref either keeps the resource alive, or is cleanly rejected with errAlreadyClosed) and must
// never panic, no matter which goroutine the scheduler happens to run first.
func TestRefCountedCloser_ConcurrentAddRefAndCloseNeverPanics(t *testing.T) {
	for range 500 {
		rcc := newRefCountedCloser()

		var wg sync.WaitGroup

		wg.Add(2)

		go func() {
			defer wg.Done()

			defer func() {
				if r := recover(); r != nil {
					t.Errorf("addRef panicked: %v", r)
				}
			}()

			if rcc.addRef() == nil {
				_ = rcc.Close(context.Background())
			}
		}()

		go func() {
			defer wg.Done()

			defer func() {
				if r := recover(); r != nil {
					t.Errorf("Close panicked: %v", r)
				}
			}()

			_ = rcc.Close(context.Background())
		}()

		wg.Wait()
	}
}
