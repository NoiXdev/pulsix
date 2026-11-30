package redis

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
)

// errCertRejected marks a connection a TLS 1.3 server dropped before its
// first reply after asking for a client certificate. TLS 1.3 sends the
// client's certificate after the client considers the handshake done, so a
// server that rejects it answers the first command with an alert and hangs
// up; on Windows the reset that follows can discard the alert before the
// agent reads it, leaving only a reset or end of file.
var errCertRejected = errors.New("client certificate rejected")

// client is one open connection to a server. Its deadline is the round's,
// and the caller's context ending closes it, so no read or write outlives
// the round.
type client struct {
	conn net.Conn
	r    *bufio.Reader
	stop func() bool
	// certPending is true from a TLS 1.3 handshake in which the server
	// asked for a client certificate until the first command is answered:
	// the server has not said yet whether it accepts the certificate.
	certPending bool
	// read counts the bytes the server sent after the handshake.
	read *countingReader
}

// countingReader counts what passes through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// dial connects under ctx, wraps the connection in TLS when s carries a
// tls.Config (settings.withTLS), and puts ctx's deadline on the connection.
func dial(ctx context.Context, s settings) (*client, error) {
	var d net.Dialer
	raw, err := d.DialContext(ctx, s.network, s.addr)
	if err != nil {
		return nil, err
	}
	conn := raw
	if dl, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(dl)
	}
	// A cancelled context closes the raw connection, which fails whatever
	// read, write or handshake is in progress.
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	certPending := false
	if s.tlsConfig != nil {
		cfg, asked := noteCertRequest(s.tlsConfig)
		tc := tls.Client(raw, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			stop()
			_ = raw.Close()
			return nil, err
		}
		conn = tc
		certPending = *asked && tc.ConnectionState().Version == tls.VersionTLS13
	}
	read := &countingReader{r: conn}
	return &client{conn: conn, r: bufio.NewReaderSize(read, maxLine), stop: stop, certPending: certPending, read: read}, nil
}

// noteCertRequest returns a copy of cfg that sets *asked when the server
// requests a client certificate. It picks the certificate as crypto/tls does
// without a GetClientCertificate: the first of cfg.Certificates the request
// accepts, or none. The handshake calls it on the dialing goroutine.
func noteCertRequest(cfg *tls.Config) (*tls.Config, *bool) {
	asked := new(bool)
	c := cfg.Clone()
	certs := cfg.Certificates
	c.GetClientCertificate = func(cri *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		*asked = true
		for i := range certs {
			if cri.SupportsCertificate(&certs[i]) == nil {
				return &certs[i], nil
			}
		}
		return new(tls.Certificate), nil
	}
	return c, asked
}

// Close ends the connection, then stops the cancellation watcher. The
// watcher stays armed during the close so a caller's cancel still closes the
// raw connection under a TLS close_notify (which sets its own 5 s write
// deadline); the round's deadline on the connection bounds it as well.
func (c *client) Close() {
	_ = c.conn.Close()
	c.stop()
}

// do sends one command and reads its reply. While the server's verdict on
// the client certificate is pending, a connection lost before the server
// sent a byte is marked errCertRejected; a timeout is not.
func (c *client) do(args ...string) (reply, error) {
	rep, err := c.exchange(args...)
	if err != nil && c.certPending && c.read.n == 0 && lost(err) {
		err = fmt.Errorf("%w: %w", errCertRejected, err)
	}
	c.certPending = false
	return rep, err
}

func (c *client) exchange(args ...string) (reply, error) {
	if err := writeCommand(c.conn, args...); err != nil {
		return reply{}, err
	}
	return readReply(c.r)
}

// lost reports a transport error that is neither a timeout nor the
// cancellation watcher's close.
func lost(err error) bool {
	var ne net.Error
	timeout := errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
	return !timeout && !errors.Is(err, net.ErrClosed)
}

// auth logs in with AUTH [user] password.
func (c *client) auth(user, password string) error {
	args := []string{"AUTH"}
	if user != "" {
		args = append(args, user)
	}
	rep, err := c.do(append(args, password)...)
	if err != nil {
		return err
	}
	if rep.kind != '+' {
		return errProtocol
	}
	return nil
}

// info runs INFO without sections, the form every version from 5 on takes
// (the multi-section form is Redis 7), and parses its key:value lines.
func (c *client) info() (map[string]string, error) {
	rep, err := c.do("INFO")
	if err != nil {
		return nil, err
	}
	if rep.kind != '$' || rep.null {
		return nil, errProtocol
	}
	return parseInfo(rep.bulk), nil
}

// parseInfo reads INFO's text: key:value lines, with # section headers and
// blank lines skipped. A repeated key keeps its last value.
func parseInfo(text string) map[string]string {
	out := make(map[string]string)
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || line[0] == '#' {
			continue
		}
		if k, v, ok := strings.Cut(line, ":"); ok && k != "" {
			out[k] = v
		}
	}
	return out
}
