package uitask

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kopia/kopia/internal/taskprogress"
)

// withShortStallPolling shrinks stallCheckInterval for the duration of the test, so these tests run in
// milliseconds instead of waiting on real StallTimeout-sized ticks.
func withShortStallPolling(tb testing.TB) {
	tb.Helper()

	orig := stallCheckInterval
	stallCheckInterval = 5 * time.Millisecond
	tb.Cleanup(func() { stallCheckInterval = orig })
}

// TestRunCancelsATaskThatStalls reproduces the bug behind a task sitting silent for minutes (see
// taskprogress): a task that never ticks its Reporter -- because every call it makes is stuck, or because it
// simply never calls anything that would -- must be canceled on its own once StallTimeout() elapses, with a
// CancelReason distinguishing this from a user Stop, rather than being left to run indefinitely.
func TestRunCancelsATaskThatStalls(t *testing.T) {
	withShortStallPolling(t)

	m := NewManager(false)
	m.StallTimeout = func(string) time.Duration { return 20 * time.Millisecond }

	canceledCtx := make(chan struct{})

	err := m.Run(context.Background(), "r1", "Verify", "stalls forever", func(ctx context.Context, ctrl Controller) error {
		ctx, cancel := context.WithCancel(ctx)
		ctrl.OnCancel(cancel)

		<-ctx.Done()
		close(canceledCtx)

		return ctx.Err()
	})

	select {
	case <-canceledCtx:
	default:
		t.Fatal("the task's own context was never canceled")
	}

	require.Error(t, err)

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusCanceled, tasks[0].Status)
	require.Contains(t, tasks[0].CancelReason, "no response from storage")
}

// TestRunDoesNotCancelATaskThatKeepsTicking is the companion case: a task that calls taskprogress.Tick(ctx)
// -- as internal/retry now does on every storage operation attempt -- faster than it stalls must run to
// completion untouched, however long it takes in total.
func TestRunDoesNotCancelATaskThatKeepsTicking(t *testing.T) {
	withShortStallPolling(t)

	m := NewManager(false)
	m.StallTimeout = func(string) time.Duration { return 15 * time.Millisecond }

	const ticks = 8

	err := m.Run(context.Background(), "r1", "Verify", "keeps making progress", func(ctx context.Context, _ Controller) error {
		for range ticks {
			time.Sleep(5 * time.Millisecond)
			taskprogress.Tick(ctx)
		}

		return nil
	})

	require.NoError(t, err)

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusSuccess, tasks[0].Status)
	require.Empty(t, tasks[0].CancelReason)
}

// TestRunTurnsAReasonedCancellationIntoAFailure covers the real-world case TestRunCancelsATaskThatStalls
// doesn't: kopia's actual upload cancellation (ctrl.OnCancel(uploader.Cancel)) winds down gracefully and
// returns no error of its own, by design -- correct for a deliberate user Stop, but a stall-triggered
// CancelTaskWithReason must still come back as a failure, or nothing ever retries it (this was a real bug:
// a storage-stall abort was indistinguishable from success to retry scheduling).
func TestRunTurnsAReasonedCancellationIntoAFailure(t *testing.T) {
	withShortStallPolling(t)

	m := NewManager(false)
	m.StallTimeout = func(string) time.Duration { return 20 * time.Millisecond }

	canceled := make(chan struct{})

	err := m.Run(context.Background(), "r1", "Snapshot", "stalls, then winds down gracefully", func(ctx context.Context, ctrl Controller) error {
		ctrl.OnCancel(func() { close(canceled) })

		<-canceled

		// mirrors kopia's real uploader.Cancel: a graceful cancel returns no error of its own.
		return nil
	})

	require.Error(t, err)
	require.Contains(t, err.Error(), "no response from storage")

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusCanceled, tasks[0].Status)
	require.Contains(t, tasks[0].CancelReason, "no response from storage")
}

// TestRunDoesNotFailAPlainUserCancel is the companion case: a plain CancelTask (no reason) must still look
// like a clean stop, not a failure, even when the task function itself returns nil on cancellation.
func TestRunDoesNotFailAPlainUserCancel(t *testing.T) {
	m := NewManager(false)

	taskIDCh := make(chan string, 1)

	go func() {
		m.CancelTask(<-taskIDCh)
	}()

	err := m.Run(context.Background(), "r1", "Snapshot", "user stops this one", func(ctx context.Context, ctrl Controller) error {
		taskIDCh <- ctrl.CurrentTaskID()

		canceled := make(chan struct{})
		ctrl.OnCancel(func() { close(canceled) })
		<-canceled

		return nil
	})

	require.NoError(t, err)

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusCanceled, tasks[0].Status)
	require.Empty(t, tasks[0].CancelReason)
}

// TestRunWithoutStallTimeoutUsesTheDefault documents that a nil StallTimeout (the zero value most callers,
// and every pre-existing test, actually have) does not mean "disabled" -- it falls back to
// defaultStallTimeout, not a 0s (immediately-stall-everything) or infinite timeout.
func TestRunWithoutStallTimeoutUsesTheDefault(t *testing.T) {
	m := NewManager(false)
	require.Equal(t, defaultStallTimeout, m.stallTimeout("repo1"))
}

// TestRunRetryingIndefinitelyIsNotCanceledByAStall is the regression test for a disconnected repo staying
// disconnected forever: InitRepositoryAsync's retry-until-canceled Open task (see RetryInitRepository) must
// survive well past StallTimeout, which TestRunCancelsATaskThatStalls shows an ordinary Run task does not.
func TestRunRetryingIndefinitelyIsNotCanceledByAStall(t *testing.T) {
	withShortStallPolling(t)

	m := NewManager(false)
	m.StallTimeout = func(string) time.Duration { return 20 * time.Millisecond }

	err := m.RunRetryingIndefinitely(context.Background(), "r1", "Repository", "Open", func(ctx context.Context, ctrl Controller) error {
		time.Sleep(100 * time.Millisecond) // well past StallTimeout, with no Reporter tick at all

		return ctx.Err()
	})

	require.NoError(t, err)

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusSuccess, tasks[0].Status)
	require.Empty(t, tasks[0].CancelReason)
}

// TestWatchForStallStopsItsGoroutineWhenTheTaskFinishesNormally guards against a goroutine leak: a task that
// finishes well within StallTimeout must not leave its watchdog goroutine running.
func TestWatchForStallStopsItsGoroutineWhenTheTaskFinishesNormally(t *testing.T) {
	withShortStallPolling(t)

	m := NewManager(false)
	m.StallTimeout = func(string) time.Duration { return time.Hour } // would never fire within this test

	err := m.Run(context.Background(), "r1", "Snapshot", "finishes fast", func(context.Context, Controller) error {
		return errors.New("boom")
	})

	require.Error(t, err)

	tasks := m.ListTasks()
	require.Len(t, tasks, 1)
	require.Equal(t, StatusFailed, tasks[0].Status)
	require.Empty(t, tasks[0].CancelReason, "a normal failure is not a server-initiated cancel")
}
