//go:build !no_extra_providers

// Package sftp implements blob storage provided for SFTP/SSH.
package sftp

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/kopia/kopia/internal/connection"
	"github.com/kopia/kopia/internal/dirutil"
	"github.com/kopia/kopia/internal/gather"
	"github.com/kopia/kopia/internal/iocopy"
	"github.com/kopia/kopia/internal/ospath"
	"github.com/kopia/kopia/repo/blob"
	"github.com/kopia/kopia/repo/blob/retrying"
	"github.com/kopia/kopia/repo/blob/sharded"
	"github.com/kopia/kopia/repo/logging"
)

var log = logging.Module("sftp")

const (
	sftpStorageType         = "sftp"
	tempFileRandomSuffixLen = 8

	packetSize = 1 << 15

	// sshDialTimeout bounds the initial TCP+handshake, which otherwise has no timeout of its own and
	// can hang indefinitely against a host that never responds.
	sshDialTimeout = 30 * time.Second

)

// A read or write on this connection has no timeout of its own: pkg/sftp and the ssh transport
// below it just wait on the channel, so a connection that goes quiet without actually closing (the
// network drops packets with no reset, a sleeping machine's socket never torn down) leaves whatever
// call is in flight blocked forever, with nothing to retry or reconnect. These two vars drive a
// periodic keepalive that pings the connection on its own and closes it when a ping doesn't come
// back in time -- which unblocks any read or write stuck on it, surfacing as the same "connection
// closed" error the reconnector already retries against a fresh connection. Vars, not consts, so a
// test can shorten them instead of running for real minutes.
var (
	sshKeepaliveInterval = 30 * time.Second
	sshKeepaliveTimeout  = 15 * time.Second
)

// sftpProgressTimeout bounds how long a single Read or Write on the underlying TCP connection may go
// without making any progress at all, refreshed on every byte transferred in either direction. The
// keepalive above only proves the connection's own tiny, independent control messages still get replies --
// a connection degraded enough to lose most data packets (but not all of them) can keep answering those
// small pings just fine while a large upload or download sits essentially stalled, and nothing times that
// out on its own: the blocked read or write just waits on the OS's own TCP retransmission timeout, which is
// commonly many minutes, far longer than anything kopia's own stall-detection settings expect. Wrapping the
// raw connection (see deadlineConn) so every Read/Write resets a sliding deadline turns that silent,
// many-minutes stall into the same fast, already-retried "connection closed" error a dead connection gets.
// Var, not const, so a test can shorten it.
var sftpProgressTimeout = 60 * time.Second

// sftpOperationTimeout bounds how long a single blob operation (one PutBlobInPath, GetBlobFromPath, ...)
// may run before Reconnector force-closes the connection and retries it against a fresh one -- see
// connection.Reconnector.OperationTimeout. sftpProgressTimeout above only catches a connection gone
// completely silent at the raw socket; a connection degraded enough to lose most data packets can still
// answer the keepalive's own tiny ping/pong well inside that deadline (a successful reply resets it, same
// as any other incoming byte would, proving only that the control channel is alive) while the real SFTP
// request a blob operation is waiting on never gets its reply, leaving the call itself stuck far longer.
// This measures that call directly: one blob is well under a minute even on a slow-but-working link
// (pack blobs top out at 20MB), so 90s stays comfortably clear of ordinary slowness while still cutting
// the stalls this session actually saw (15-18 minutes, even after sftpProgressTimeout shipped) by an order
// of magnitude. Var, not const, so a test can shorten it.
var sftpOperationTimeout = 90 * time.Second

// deadlineConn wraps a net.Conn so every Read or Write call refreshes a sliding deadline on the
// underlying connection before delegating to it: as long as some bytes keep moving in either direction,
// the deadline keeps sliding forward and nothing happens; the moment a Read or Write call makes no
// progress for sftpProgressTimeout, the connection times that stuck call out on its own.
type deadlineConn struct {
	net.Conn
	timeout time.Duration
}

func (c deadlineConn) Read(b []byte) (int, error) {
	if err := c.Conn.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, errors.Wrap(err, "error setting read deadline")
	}

	return c.Conn.Read(b) //nolint:wrapcheck
}

func (c deadlineConn) Write(b []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, errors.Wrap(err, "error setting write deadline")
	}

	return c.Conn.Write(b) //nolint:wrapcheck
}

// sftpStorage implements blob.Storage on top of sftp.
type sftpStorage struct {
	sharded.Storage
	blob.DefaultProviderImplementation
}

type sftpImpl struct {
	Options

	rec *connection.Reconnector
}

type sftpConnection struct {
	closeFunc     func() error
	currentClient *sftp.Client
	closed        bool
	// stopKeepalive stops this connection's keepalive goroutine, if it has one (the internal SSH
	// client does; the external-SSH-subprocess one has no ssh.Client of its own to ping).
	stopKeepalive func()
}

func (c *sftpConnection) String() string {
	return "SFTP Connection"
}

func (c *sftpConnection) Close() error {
	if c.stopKeepalive != nil {
		c.stopKeepalive()
	}

	if err := c.currentClient.Close(); err != nil {
		return errors.Wrap(err, "error closing SFTP client")
	}

	if err := c.closeFunc(); err != nil {
		return errors.Wrap(err, "error closing SFTP connection")
	}

	c.closed = true

	return nil
}

func (s *sftpImpl) NewConnection(ctx context.Context) (connection.Connection, error) {
	conn, err := getSFTPClient(ctx, &s.Options)

	return conn, err
}

func (s *sftpImpl) IsConnectionClosedError(err error) bool {
	var operr *net.OpError

	if errors.As(err, &operr) {
		if operr.Op == "dial" {
			return true
		}

		// a Read or Write that timed out against deadlineConn's progress deadline (see
		// sftpProgressTimeout) means this connection has stopped making any progress -- treat it
		// exactly like a connection that closed outright: close it and retry against a fresh one.
		if operr.Timeout() {
			return true
		}
	}

	if errors.Is(err, sftp.ErrSshFxConnectionLost) {
		return true
	}

	if errors.Is(err, sftp.ErrSSHFxNoConnection) {
		return true
	}

	if errors.Is(err, io.EOF) {
		return true
	}

	return false
}

func (s *sftpStorage) GetCapacity(ctx context.Context) (blob.Capacity, error) {
	//nolint:forcetypeassert
	return connection.UsingConnection(ctx, s.Impl.(*sftpImpl).rec, "GetCapacity", func(conn connection.Connection) (blob.Capacity, error) {
		stat, err := sftpClientFromConnection(conn).StatVFS(s.RootPath)
		if err != nil {
			return blob.Capacity{}, errors.Wrap(err, "GetCapacity")
		}

		return blob.Capacity{
			SizeB: stat.Blocks * stat.Bsize,
			FreeB: stat.Bfree * stat.Bsize,
		}, err //nolint:wrapcheck
	})
}

func (s *sftpImpl) GetBlobFromPath(ctx context.Context, dirPath, fullPath string, offset, length int64, output blob.OutputBuffer) error {
	_ = dirPath

	//nolint:wrapcheck
	return s.rec.UsingConnectionNoResult(ctx, "GetBlobFromPath", func(conn connection.Connection) error {
		r, err := sftpClientFromConnection(conn).Open(fullPath)
		if isNotExist(err) {
			return blob.ErrBlobNotFound
		}

		if err != nil {
			return errors.Wrapf(err, "unrecognized error when opening SFTP file %v", fullPath)
		}

		defer r.Close() //nolint:errcheck

		if length < 0 {
			// read entire blob
			output.Reset()

			//nolint:wrapcheck
			return iocopy.JustCopy(output, r)
		}

		// partial read, seek to the provided offset and read given number of bytes.
		if _, err = r.Seek(offset, io.SeekStart); err != nil {
			return errors.Wrapf(blob.ErrInvalidRange, "seek error: %v", err)
		}

		// a retry (after a dropped connection) reuses this output buffer; without resetting it here,
		// bytes written by an earlier, interrupted attempt stay in the buffer and the retry's bytes
		// are appended on top, so EnsureLengthExactly below sees more bytes than requested.
		output.Reset()

		if err := iocopy.JustCopy(output, io.LimitReader(r, length)); err != nil {
			var se *sftp.StatusError

			if errors.As(err, &se) {
				return blob.ErrInvalidRange
			}

			if errors.Is(err, io.EOF) {
				return blob.ErrInvalidRange
			}

			return errors.Wrap(err, "read error")
		}

		//nolint:wrapcheck
		return blob.EnsureLengthExactly(output.Length(), length)
	})
}

func (s *sftpImpl) GetMetadataFromPath(ctx context.Context, dirPath, fullPath string) (blob.Metadata, error) {
	_ = dirPath

	return connection.UsingConnection(ctx, s.rec, "GetMetadataFromPath", func(conn connection.Connection) (blob.Metadata, error) {
		fi, err := sftpClientFromConnection(conn).Stat(fullPath)
		if isNotExist(err) {
			return blob.Metadata{}, blob.ErrBlobNotFound
		}

		if err != nil {
			return blob.Metadata{}, errors.Wrapf(err, "unrecognized error when calling stat() on SFTP file %v", fullPath)
		}

		return blob.Metadata{
			Length:    fi.Size(),
			Timestamp: fi.ModTime(),
		}, nil
	})
}

func (s *sftpImpl) PutBlobInPath(ctx context.Context, dirPath, fullPath string, data blob.Bytes, opts blob.PutOptions) error {
	_ = dirPath

	switch {
	case opts.HasRetentionOptions():
		return errors.Wrap(blob.ErrUnsupportedPutBlobOption, "blob-retention")
	case opts.DoNotRecreate:
		return errors.Wrap(blob.ErrUnsupportedPutBlobOption, "do-not-recreate")
	}

	// SFTP client Write() does not do any buffering leading to sub-optimal
	// performance of gather writes, so we copy the data to a contiguous
	// temporary buffer first.
	contig := gather.NewWriteBufferMaxContiguous()
	defer contig.Close()

	if _, err := data.WriteTo(contig); err != nil {
		return errors.Wrap(err, "can't write to contiguous buffer")
	}

	//nolint:wrapcheck
	return s.rec.UsingConnectionNoResult(ctx, "PutBlobInPath", func(conn connection.Connection) error {
		randSuffix := make([]byte, tempFileRandomSuffixLen)
		if _, err := rand.Read(randSuffix); err != nil {
			return errors.Wrap(err, "can't get random bytes")
		}

		tempFile := fmt.Sprintf("%s.tmp.%x", fullPath, randSuffix)

		f, err := s.createTempFileAndDir(sftpClientFromConnection(conn), tempFile)
		if err != nil {
			return errors.Wrap(err, "cannot create temporary file")
		}

		if _, err = contig.Bytes().WriteTo(f); err != nil {
			return errors.Wrap(err, "can't write temporary file")
		}

		if err = f.Close(); err != nil {
			return errors.Wrap(err, "can't close temporary file")
		}

		err = sftpClientFromConnection(conn).PosixRename(tempFile, fullPath)
		if err != nil {
			if removeErr := sftpClientFromConnection(conn).Remove(tempFile); removeErr != nil {
				log(ctx).Warnf("can't remove temp file: %v", removeErr)
			}

			return errors.Wrap(err, "unexpected error renaming file on SFTP")
		}

		if t := opts.SetModTime; !t.IsZero() {
			if chtimesErr := sftpClientFromConnection(conn).Chtimes(fullPath, t, t); chtimesErr != nil {
				return errors.Wrap(chtimesErr, "can't change file times")
			}
		}

		if t := opts.GetModTime; t != nil {
			fi, err := sftpClientFromConnection(conn).Stat(fullPath)
			if err != nil {
				return errors.Wrap(err, "can't get mod time")
			}

			*t = fi.ModTime()
		}

		return nil
	})
}

type osInterface struct {
	cli *sftp.Client
}

func (osInterface) IsExist(err error) bool {
	return errors.Is(err, os.ErrExist)
}

func (osInterface) IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}

func (osInterface) IsPathSeparator(c byte) bool {
	return c == '/'
}

func (osi osInterface) Mkdir(name string, perm os.FileMode) error {
	_ = perm

	//nolint:wrapcheck
	return osi.cli.Mkdir(name)
}

func (s *sftpImpl) createTempFileAndDir(cli *sftp.Client, tempFile string) (*sftp.File, error) {
	flags := os.O_CREATE | os.O_WRONLY | os.O_EXCL

	f, err := cli.OpenFile(tempFile, flags)
	if isNotExist(err) {
		parentDir := path.Dir(tempFile)
		if err = dirutil.MkSubdirAll(osInterface{cli}, s.Path, parentDir, 0); err != nil {
			return nil, errors.Wrap(err, "cannot create directory")
		}

		//nolint:wrapcheck
		return cli.OpenFile(tempFile, flags)
	}

	return f, errors.Wrapf(err, "unrecognized error when creating temp file on SFTP: %v", tempFile)
}

func isNotExist(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, os.ErrNotExist) {
		return true
	}

	return strings.Contains(err.Error(), "does not exist")
}

func (s *sftpImpl) DeleteBlobInPath(ctx context.Context, dirPath, fullPath string) error {
	_ = dirPath

	//nolint:wrapcheck
	return s.rec.UsingConnectionNoResult(ctx, "DeleteBlobInPath", func(conn connection.Connection) error {
		err := sftpClientFromConnection(conn).Remove(fullPath)
		if err == nil || isNotExist(err) {
			return nil
		}

		return errors.Wrapf(err, "error deleting SFTP file %v", fullPath)
	})
}

func (s *sftpImpl) ReadDir(ctx context.Context, dirname string) ([]os.FileInfo, error) {
	return connection.UsingConnection(ctx, s.rec, "ReadDir", func(conn connection.Connection) ([]os.FileInfo, error) {
		return sftpClientFromConnection(conn).ReadDir(dirname)
	})
}

func (s *sftpStorage) ConnectionInfo() blob.ConnectionInfo {
	return blob.ConnectionInfo{
		Type:   sftpStorageType,
		Config: &s.Impl.(*sftpImpl).Options, //nolint:forcetypeassert
	}
}

func (s *sftpStorage) DisplayName() string {
	o := s.Impl.(*sftpImpl).Options //nolint:forcetypeassert
	return fmt.Sprintf("SFTP %v@%v", o.Username, o.Host)
}

func (s *sftpStorage) Close(ctx context.Context) error {
	s.Impl.(*sftpImpl).rec.CloseActiveConnection(ctx) //nolint:forcetypeassert
	return nil
}

func writeKnownHostsDataStringToTempFile(data string) (string, error) {
	tf, err := os.CreateTemp("", "kopia-known-hosts")
	if err != nil {
		return "", errors.Wrap(err, "error creating temp file")
	}

	defer tf.Close() //nolint:errcheck

	if _, err := tf.WriteString(data); err != nil {
		return "", errors.Wrap(err, "error writing temporary file")
	}

	return tf.Name(), nil
}

// getHostKeyCallback returns a HostKeyCallback that validates the connected host based on KnownHostsFile or KnownHostsData.
func getHostKeyCallback(opt *Options) (ssh.HostKeyCallback, error) {
	if opt.KnownHostsData != "" {
		// if known hosts data is provided, it takes precedence of KnownHostsFile
		// We need to write to temporary file so we can parse, unfortunately knownhosts.New() only accepts
		// file names, but known_hosts data is not really sensitive so it can be briefly written to disk.
		tmpFile, err := writeKnownHostsDataStringToTempFile(opt.KnownHostsData)
		if err != nil {
			return nil, err
		}

		// this file is no longer needed after `knownhosts.New` returns, so we can delete it.
		defer os.Remove(tmpFile) //nolint:errcheck

		//nolint:wrapcheck
		return knownhosts.New(tmpFile)
	}

	if f := opt.knownHostsFile(); !ospath.IsAbs(f) {
		return nil, errors.New("known hosts path must be absolute")
	}

	//nolint:wrapcheck
	return knownhosts.New(opt.knownHostsFile())
}

// getSigner parses and returns a signer for the user-entered private key.
func getSigner(opt *Options) (ssh.Signer, error) {
	if opt.Keyfile == "" && opt.KeyData == "" {
		return nil, errors.New("must specify the location of the ssh server private key or the key data")
	}

	var privateKeyData []byte

	if opt.KeyData != "" {
		privateKeyData = []byte(opt.KeyData)
	} else {
		var err error

		if f := opt.Keyfile; !ospath.IsAbs(f) {
			return nil, errors.New("key file path must be absolute")
		}

		privateKeyData, err = os.ReadFile(opt.Keyfile)
		if err != nil {
			return nil, errors.Wrap(err, "error reading private key file")
		}
	}

	key, err := ssh.ParsePrivateKey(privateKeyData)
	if err != nil {
		return nil, errors.Wrap(err, "error parsing private key")
	}

	return key, nil
}

func createSSHConfig(ctx context.Context, opt *Options) (*ssh.ClientConfig, error) {
	log(ctx).Debug("using internal SSH client")

	hostKeyCallback, err := getHostKeyCallback(opt)
	if err != nil {
		return nil, errors.Wrapf(err, "unable to getHostKey: %s", opt.Host)
	}

	var auth []ssh.AuthMethod

	if opt.Password != "" {
		auth = append(auth, ssh.Password(opt.Password))
	} else {
		signer, err := getSigner(opt)
		if err != nil {
			return nil, errors.Wrapf(err, "unable to getSigner")
		}

		auth = append(auth, ssh.PublicKeys(signer))
	}

	return &ssh.ClientConfig{
		User:            opt.Username,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		Timeout:         sshDialTimeout,
	}, nil
}

// sshKeepalive pings conn every sshKeepaliveInterval and closes it if a ping doesn't come back
// within sshKeepaliveTimeout, so a connection that has gone quiet without actually closing doesn't
// leave a blocked read or write stuck on it forever. Stops when done is closed.
func sshKeepalive(conn *ssh.Client, done <-chan struct{}) {
	ticker := time.NewTicker(sshKeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return

		case <-ticker.C:
			// SendRequest itself has no timeout, so it runs on its own goroutine: if the connection
			// really is dead, this call may never return, but the select below still times out and
			// closes conn either way, which then unblocks SendRequest too.
			reply := make(chan error, 1)

			go func() {
				_, _, err := conn.SendRequest("keepalive@kopia.io", true, nil)
				reply <- err
			}()

			select {
			case err := <-reply:
				if err != nil {
					conn.Close() //nolint:errcheck

					return
				}
			case <-time.After(sshKeepaliveTimeout):
				conn.Close() //nolint:errcheck

				return
			case <-done:
				return
			}
		}
	}
}

func getSFTPClientExternal(ctx context.Context, opt *Options) (*sftpConnection, error) {
	var cmdArgs []string

	if opt.SSHArguments != "" {
		cmdArgs = append(cmdArgs, strings.Split(opt.SSHArguments, " ")...)
	}

	cmdArgs = append(
		cmdArgs,
		opt.Username+"@"+opt.Host,
		"-s", "sftp",
	)

	sshCommand := opt.SSHCommand
	if sshCommand == "" {
		sshCommand = "ssh"
	}

	log(ctx).Debugf("launching external SSH process %v %v", sshCommand, strings.Join(cmdArgs, " "))

	cmd := exec.CommandContext(ctx, sshCommand, cmdArgs...) //nolint:gosec

	// send errors from ssh to stderr
	cmd.Stderr = os.Stderr

	// get stdin and stdout
	wr, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.Wrap(err, "error opening SSH stdin pipe")
	}

	rd, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Wrap(err, "error opening SSH stdout pipe")
	}

	if err = cmd.Start(); err != nil {
		return nil, errors.Wrap(err, "error starting SSH")
	}

	closeFunc := func() error {
		p := cmd.Process
		if p != nil {
			p.Kill() //nolint:errcheck
		}

		return nil
	}

	// open the SFTP session
	c, err := sftp.NewClientPipe(rd, wr)
	if err != nil {
		closeFunc() //nolint:errcheck

		return nil, errors.Wrap(err, "error creating sftp client pipe")
	}

	return &sftpConnection{
		currentClient: c,
		closeFunc:     closeFunc,
	}, nil
}

func getSFTPClient(ctx context.Context, opt *Options) (*sftpConnection, error) {
	if opt.ExternalSSH {
		return getSFTPClientExternal(ctx, opt)
	}

	config, err := createSSHConfig(ctx, opt)
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(opt.Host, strconv.Itoa(opt.Port))

	// Same as ssh.Dial, done by hand so the raw connection can be wrapped in deadlineConn first --
	// ssh.Dial has no way to take an already-open (or already-wrapped) net.Conn.
	netConn, err := net.DialTimeout("tcp", addr, sshDialTimeout)
	if err != nil {
		return nil, errors.Wrapf(err, "unable to dial [%s]", addr)
	}

	sshConn, newChans, reqs, err := ssh.NewClientConn(deadlineConn{Conn: netConn, timeout: sftpProgressTimeout}, addr, config)
	if err != nil {
		netConn.Close() //nolint:errcheck
		return nil, errors.Wrapf(err, "unable to dial [%s]: %#v", addr, config)
	}

	conn := ssh.NewClient(sshConn, newChans, reqs)

	c, err := sftp.NewClient(conn,
		sftp.MaxPacket(packetSize),
		sftp.UseConcurrentWrites(true),
		sftp.UseConcurrentReads(true),
	)
	if err != nil {
		conn.Close() //nolint:errcheck
		return nil, errors.Wrapf(err, "unable to create sftp client")
	}

	done := make(chan struct{})
	go sshKeepalive(conn, done)

	return &sftpConnection{
		currentClient: c,
		closeFunc:     conn.Close,
		stopKeepalive: sync.OnceFunc(func() { close(done) }),
	}, nil
}

// New creates new ssh-backed storage in a specified host.
func New(ctx context.Context, opts *Options, isCreate bool) (blob.Storage, error) {
	impl := &sftpImpl{
		Options: *opts,
	}

	r := &sftpStorage{
		Storage: sharded.New(impl, opts.Path, opts.Options, isCreate),
	}

	impl.rec = connection.NewReconnector(impl)
	impl.rec.OperationTimeout = sftpOperationTimeout

	// removing cancelation from ctx since ctx is likely to be canceled after
	// New returns, causing the initial connection to be closed and not reused
	conn, err := impl.rec.GetOrOpenConnection(context.WithoutCancel(ctx))
	if err != nil {
		return nil, errors.Wrap(err, "unable to open SFTP storage")
	}

	if _, err := sftpClientFromConnection(conn).Stat(opts.Path); err != nil {
		if isNotExist(err) {
			if err = sftpClientFromConnection(conn).MkdirAll(opts.Path); err != nil {
				return nil, errors.Wrap(err, "cannot create path")
			}
		} else {
			return nil, errors.Wrapf(err, "path doesn't exist: %s", opts.Path)
		}
	}

	return retrying.NewWrapper(r), nil
}

func sftpClientFromConnection(conn connection.Connection) *sftp.Client {
	return conn.(*sftpConnection).currentClient //nolint:forcetypeassert
}

func init() {
	blob.AddSupportedStorage(sftpStorageType, Options{}, New)
}
