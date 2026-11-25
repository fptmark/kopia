//go:build !no_extra_providers

package sftp

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/pkg/errors"
	"github.com/stretchr/testify/require"
)

// pipe returns two ends of a real loopback TCP connection (not net.Pipe -- its unbuffered Read/Write
// don't behave like a real socket's SetDeadline).
func pipe(t *testing.T) (client, server net.Conn) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck

	accepted := make(chan net.Conn, 1)

	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()

	client, err = net.Dial("tcp", ln.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() }) //nolint:errcheck

	server = <-accepted
	t.Cleanup(func() { server.Close() }) //nolint:errcheck

	return client, server
}

func TestDeadlineConnTimesOutAReadThatMakesNoProgress(t *testing.T) {
	client, _ := pipe(t)

	wrapped := deadlineConn{Conn: client, timeout: 20 * time.Millisecond}

	started := time.Now()

	_, err := wrapped.Read(make([]byte, 16))
	require.Error(t, err, "a read with nothing ever sent must eventually time out, not block forever")

	var ne net.Error

	require.True(t, errors.As(err, &ne) && ne.Timeout(), "must surface as a net.Error with Timeout() true: %v", err)
	require.WithinDuration(t, started.Add(20*time.Millisecond), time.Now(), 200*time.Millisecond,
		"must time out close to the configured deadline, not the OS's own much longer default")
}

func TestDeadlineConnStaysOpenAsLongAsSomethingKeepsArriving(t *testing.T) {
	client, server := pipe(t)

	wrapped := deadlineConn{Conn: client, timeout: 40 * time.Millisecond}

	// server writes one byte every 15ms -- well inside the 40ms deadline -- for several multiples of
	// the deadline. If each Read truly refreshed the deadline, none of these should time out.
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 6 {
			time.Sleep(15 * time.Millisecond)

			if _, err := server.Write([]byte{1}); err != nil {
				return
			}
		}
	}()

	buf := make([]byte, 1)

	for range 6 {
		_, err := wrapped.Read(buf)
		require.NoError(t, err, "a steady trickle of bytes, each inside the deadline, must never time out")
	}

	<-done
}

func TestDeadlineConnWriteAlsoTimesOut(t *testing.T) {
	client, server := pipe(t)
	defer server.Close() //nolint:errcheck

	wrapped := deadlineConn{Conn: client, timeout: 20 * time.Millisecond}

	// fill the OS send/receive buffers so Write genuinely blocks instead of just buffering locally
	// and returning immediately -- nobody ever reads from server, so this eventually backs up.
	big := make([]byte, 1<<20)

	var lastErr error

	for i := 0; i < 64; i++ {
		if _, lastErr = wrapped.Write(big); lastErr != nil {
			break
		}
	}

	require.Error(t, lastErr, "a write that can never drain must eventually time out, not block forever")

	var ne net.Error

	require.True(t, errors.As(lastErr, &ne) && ne.Timeout(), "must surface as a net.Error with Timeout() true: %v", lastErr)
}

func TestIsConnectionClosedErrorRecognizesAProgressTimeout(t *testing.T) {
	client, _ := pipe(t)
	defer client.Close() //nolint:errcheck

	wrapped := deadlineConn{Conn: client, timeout: 5 * time.Millisecond}

	_, err := wrapped.Read(make([]byte, 1))
	require.Error(t, err)

	impl := &sftpImpl{}
	require.True(t, impl.IsConnectionClosedError(err),
		"a deadlineConn timeout must be treated the same as any other closed/lost connection, so it gets retried")
}

func TestIsConnectionClosedErrorStillRecognizesExistingCases(t *testing.T) {
	impl := &sftpImpl{}

	require.True(t, impl.IsConnectionClosedError(io.EOF))
	require.False(t, impl.IsConnectionClosedError(errors.New("some unrelated error")))
}
