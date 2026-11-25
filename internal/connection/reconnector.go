// Package connection manages (abstract) connections with retrying and reconnection.
package connection

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/internal/retry"
	"github.com/kopia/kopia/repo/logging"
)

var log = logging.Module("connection")

// stallError marks an operation the Reconnector gave up waiting on (see Reconnector.OperationTimeout):
// not a real error from the connection itself, just this package's own note that it force-closed the
// active connection out from under a callback that hadn't returned in time, so UsingConnection's own
// retry loop always treats it as retriable, the same as a connection the ConnectorImpl itself reports
// closed -- it never needs to recognize this error, since it's forcing the very close that produces it.
type stallError struct {
	timeout time.Duration
}

func (e *stallError) Error() string {
	return fmt.Sprintf("operation did not complete within %v", e.timeout)
}

// Connection encapsulates a single connection.
type Connection interface {
	fmt.Stringer
	io.Closer
}

// ConnectorImpl provides a set of methods to manage connections.
type ConnectorImpl interface {
	NewConnection(ctx context.Context) (Connection, error)
	IsConnectionClosedError(err error) bool
}

// Reconnector manages active Connection with automatic retrying and reconnection.
type Reconnector struct {
	connector ConnectorImpl

	// OperationTimeout bounds how long a single UsingConnection callback may run before the active
	// connection is force-closed (unblocking whatever call was stuck) and the operation retried
	// against a fresh connection. Zero disables this.
	//
	// A connection can keep answering a lightweight liveness check (an SFTP keepalive ping, say) long
	// after it has stopped making any real progress: a link degraded enough to lose most data packets
	// can still carry that one small, independent control message through, round-tripping it well
	// inside any "is this connection still alive" deadline, while the actual operation waiting on a
	// reply over the connection's real data channel sits stuck far longer. So this measures whether
	// the operation itself returns at all -- not whether the connection still looks alive by some
	// other, lighter-weight measure.
	OperationTimeout time.Duration

	mu sync.Mutex
	// +checklocks:mu
	activeConnection Connection
}

// GetOrOpenConnection gets or establishes new connection and returns it.
func (r *Reconnector) GetOrOpenConnection(ctx context.Context) (Connection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.activeConnection == nil {
		log(ctx).Debug("establishing new connection...")

		conn, err := r.connector.NewConnection(ctx)
		if err != nil {
			return nil, errors.Wrap(err, "error establishing connecting")
		}

		r.activeConnection = conn
	}

	return r.activeConnection, nil
}

// UsingConnection invokes the provided callback for a Connection.
func UsingConnection[T any](ctx context.Context, r *Reconnector, desc string, cb func(cli Connection) (T, error)) (T, error) {
	var defaultT T

	return retry.WithExponentialBackoff(ctx, desc, func() (T, error) {
		conn, err := r.GetOrOpenConnection(ctx)
		if err != nil {
			if r.connector.IsConnectionClosedError(err) {
				log(ctx).Errorf("connection failed: %v, will retry", err)
			}

			r.CloseActiveConnection(ctx)

			return defaultT, errors.Wrap(err, "error opening connection")
		}

		v, err := runWithOperationTimeout(ctx, r, conn, cb)
		if err != nil {
			var se *stallError

			if errors.As(err, &se) || r.connector.IsConnectionClosedError(err) {
				log(ctx).Errorf("connection closed: %v, will retry", err)

				r.CloseActiveConnection(ctx)
			}
		}

		return v, err
	}, func(err error) bool {
		var se *stallError
		return errors.As(err, &se) || r.connector.IsConnectionClosedError(err)
	})
}

// runWithOperationTimeout runs cb(conn), but if it has not returned within r.OperationTimeout, force-closes
// the active connection (unblocking whatever read or write cb was stuck on, the same way the SFTP
// package's own keepalive already unblocks a connection that's stopped answering) and returns a
// *stallError instead of waiting for cb to notice. cb's own goroutine is left to finish on its own once
// that close unblocks it -- its result, whatever it turns out to be, is simply never read.
func runWithOperationTimeout[T any](ctx context.Context, r *Reconnector, conn Connection, cb func(cli Connection) (T, error)) (T, error) {
	var defaultT T

	if r.OperationTimeout <= 0 {
		return cb(conn)
	}

	type outcome struct {
		v   T
		err error
	}

	done := make(chan outcome, 1)

	go func() {
		v, err := cb(conn)
		done <- outcome{v, err}
	}()

	select {
	case o := <-done:
		return o.v, o.err
	case <-time.After(r.OperationTimeout):
		r.CloseActiveConnection(ctx)

		return defaultT, &stallError{timeout: r.OperationTimeout}
	}
}

// UsingConnectionNoResult invokes the provided callback for a Connection.
func (r *Reconnector) UsingConnectionNoResult(ctx context.Context, desc string, cb func(cli Connection) error) error {
	_, err := UsingConnection(ctx, r, desc, func(cli Connection) (bool, error) {
		return true, cb(cli)
	})

	return err
}

// CloseActiveConnection closes the active connection if any.
func (r *Reconnector) CloseActiveConnection(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()

	c := r.activeConnection
	r.activeConnection = nil

	if c != nil {
		log(ctx).Debug("closing active connection.")

		if err := c.Close(); err != nil {
			log(ctx).Errorf("error closing active connection: %v", err)
		}
	}
}

// NewReconnector creates a new Pool for a given connector.
func NewReconnector(conn ConnectorImpl) *Reconnector {
	return &Reconnector{
		connector: conn,
	}
}
