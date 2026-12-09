package testdb

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"time"

	"github.com/testcontainers/testcontainers-go"
)

// Backlog 3.170: the packages of one `go test` invocation share a
// testcontainers session and its ryuk reaper, which removes the session's
// containers once no package has been connected for ten seconds, and then
// exits. A package that starts in that window finds the reaper still
// running, and on Docker Desktop the port forwarder accepts the connection
// even though ryuk no longer answers. testcontainers then only logs
// "Reaper handshake failed" from a goroutine and goes on without a reaper,
// so the container outlives the binary. Go has no at-exit hook outside
// TestMain, so whatever removes the container after the binary ended has to
// live outside the process; that is the reaper. keepReaped makes sure one
// acknowledged a filter for this binary's container, synchronously.

const (
	// guardLabel carries a random id per test binary on its database
	// container. The filter registered with the reaper matches it, so it
	// can only ever remove that one container.
	guardLabel = "dev.noix.pulsix.testdb"

	// reaperWait is how long start waits for a reaper to acknowledge the
	// filter, retrying every reaperPoll. The reaper met first may be
	// shutting down: it refuses every handshake while it removes the
	// session's containers one by one, which in the full suite can be dozens
	// of databases and well over 30 s. It is still progress, so only
	// reaperWait bounds it, far below the 900 s package timeout. A reaper that
	// appeared after that, and so cannot be pruning, gets freshReaperWait,
	// which also covers testcontainers' own 20 s backoff to start it. The
	// waits are checked between attempts; one attempt (a NewReaper call) can
	// run past them by its own backoff.
	reaperWait      = 5 * time.Minute
	freshReaperWait = 30 * time.Second
	reaperPoll      = 500 * time.Millisecond
	// reaperLogEvery spaces the log lines of a long wait.
	reaperLogEvery = 10 * time.Second
	// handshakeWait bounds one dial plus filter plus acknowledgement.
	handshakeWait = 5 * time.Second
)

// reaperConn keeps the acknowledged reaper connection referenced for the
// rest of the binary. It is never closed: the process exit closes it, which
// is the reaper's cue to remove the container. A net.Conn that becomes
// unreachable would be closed by the garbage collector.
var reaperConn net.Conn

// newGuardID returns the random id start labels its container with.
func newGuardID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	return hex.EncodeToString(b[:])
}

// reaperFilter is the ryuk filter that matches only the container labelled
// id. ryuk acknowledges a line even when it cannot parse it as a filter, so
// this exact format (pinned by TestHandshakeRegistersTheFilter) is the only
// guarantee that the filter was registered.
func reaperFilter(id string) string {
	return "label=" + guardLabel + "=" + id
}

// handshake registers filter with the reaper listening at endpoint and
// waits for its acknowledgement, all under handshakeWait. The returned
// connection keeps the filter registered while it stays open. A reaper that
// is shutting down closes the connection without acknowledging.
func handshake(ctx context.Context, endpoint, filter string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, handshakeWait)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return nil, fmt.Errorf("dial reaper %s: %w", endpoint, err)
	}
	deadline, _ := ctx.Deadline()
	if err := shake(conn, filter, deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("reaper %s: %w", endpoint, err)
	}
	return conn, nil
}

// shake writes filter and reads the acknowledgement before deadline, then
// lifts the deadline again for the connection's long life.
func shake(conn net.Conn, filter string, deadline time.Time) error {
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("set deadline: %w", err)
	}
	if _, err := io.WriteString(conn, filter+"\n"); err != nil {
		return fmt.Errorf("write filter: %w", err)
	}
	ack, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return fmt.Errorf("read ack: %w", err)
	}
	if ack != "ACK\n" {
		return fmt.Errorf("unexpected reaper reply %q", ack)
	}
	return conn.SetDeadline(time.Time{})
}

// reapWait holds keepReaped's timing: the overall wait, the wait for a
// reaper that appeared after the first one refused, the poll interval and
// the spacing of the log lines.
type reapWait struct {
	total, fresh, poll, logEvery time.Duration
}

// keepReaped registers this binary's filter with the session's reaper:
// endpoint returns the reaper's address (a new reaper once the old one is
// gone), register does the handshake. A failure of either is retried every
// w.poll, logged on the first miss and then every w.logEvery. The first
// reaper that refuses may be pruning, so only w.total bounds it; each later
// one cannot be and gets w.fresh from its first refusal. The error names
// the wait that ran out and the last failure.
func keepReaped(ctx context.Context, endpoint func(context.Context) (string, error), register func(context.Context, string) (net.Conn, error), logf func(string, ...any), w reapWait) (net.Conn, error) {
	waitCtx, cancel := context.WithTimeout(ctx, w.total)
	defer cancel()
	var refused string     // the endpoint that refused last
	var freshEnd time.Time // zero while only the first reaper refused
	var logged time.Time
	for {
		ep, err := endpoint(waitCtx)
		if err == nil {
			var conn net.Conn
			if conn, err = register(waitCtx, ep); err == nil {
				return conn, nil
			}
			if ep != refused {
				if refused != "" {
					freshEnd = time.Now().Add(w.fresh)
				}
				refused = ep
			}
		}
		if !freshEnd.IsZero() && time.Now().After(freshEnd) {
			return nil, fmt.Errorf("a new reaper did not acknowledge the test database within %v: %w", w.fresh, err)
		}
		if time.Since(logged) >= w.logEvery {
			logf("testdb: no reaper acknowledged the test database yet, retrying: %v", err)
			logged = time.Now()
		}
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("no reaper acknowledged the test database within %v: %w", w.total, err)
		case <-time.After(w.poll):
		}
	}
}

// sessionReaper returns the endpoint of the session's reaper, through
// testcontainers: it reuses the reaper while that runs and starts the next
// one once it is gone. NewReaper is deprecated but kept (the compose module
// uses it) and is the only public way to that endpoint. provider is never
// closed: testcontainers keeps the reaper it creates, with its provider,
// for the binary's later containers.
func sessionReaper(sessionID string, provider testcontainers.ReaperProvider) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		r, err := testcontainers.NewReaper(ctx, sessionID, provider, "") //nolint:staticcheck // backlog 3.170: the only public way to the reaper's endpoint
		if err != nil {
			return "", err
		}
		return r.Endpoint, nil
	}
}

// guardContainer registers the filter for the container labelled guardID
// with the session's reaper and keeps the connection in reaperConn. With the
// reaper disabled by configuration (disabled) nothing is removed, by the
// user's choice.
//
// NewReaper gets ctx without the provider's docker host, which testcontainers
// itself adds when it starts a reaper. The provider resolves its host from
// the same sources (properties, environment, default socket), so the socket
// the next reaper mounts is the same unless a host is set only by a
// provider option, which testdb never does.
func guardContainer(ctx context.Context, disabled bool, sessionID, guardID string) error {
	if disabled {
		return nil
	}
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return fmt.Errorf("guard test database: %w", err)
	}
	filter := reaperFilter(guardID)
	reaperConn, err = keepReaped(ctx, sessionReaper(sessionID, provider), func(ctx context.Context, ep string) (net.Conn, error) {
		return handshake(ctx, ep, filter)
	}, log.Printf, reapWait{total: reaperWait, fresh: freshReaperWait, poll: reaperPoll, logEvery: reaperLogEvery})
	return err
}
