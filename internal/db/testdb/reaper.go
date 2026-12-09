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

	// reaperWait bounds how long start waits for a reaper to acknowledge
	// the filter, retrying every reaperPoll. It covers the old reaper's
	// prune and exit and testcontainers' own 20 s backoff for the next one.
	reaperWait = 30 * time.Second
	reaperPoll = 500 * time.Millisecond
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

// reaperFilter is the ryuk filter that matches only the container labelled id.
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

// keepReaped registers this binary's filter with the session's reaper:
// endpoint returns the reaper's address (a new reaper once the old one is
// gone), register does the handshake. A failure of either is logged and
// retried every poll for at most wait; the error then names the last one.
func keepReaped(ctx context.Context, endpoint func(context.Context) (string, error), register func(context.Context, string) (net.Conn, error), logf func(string, ...any), wait, poll time.Duration) (net.Conn, error) {
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		ep, err := endpoint(waitCtx)
		if err == nil {
			var conn net.Conn
			if conn, err = register(waitCtx, ep); err == nil {
				return conn, nil
			}
		}
		logf("testdb: no reaper acknowledged the test database yet, retrying: %v", err)
		select {
		case <-waitCtx.Done():
			return nil, fmt.Errorf("no reaper acknowledged the test database within %v: %w", wait, err)
		case <-time.After(poll):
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
// reaper disabled by configuration nothing is removed, by the user's choice.
func guardContainer(ctx context.Context, sessionID, guardID string) error {
	if testcontainers.ReadConfig().RyukDisabled {
		return nil
	}
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return fmt.Errorf("guard test database: %w", err)
	}
	filter := reaperFilter(guardID)
	reaperConn, err = keepReaped(ctx, sessionReaper(sessionID, provider), func(ctx context.Context, ep string) (net.Conn, error) {
		return handshake(ctx, ep, filter)
	}, log.Printf, reaperWait, reaperPoll)
	return err
}
