package testdb

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
)

// silent makes the fake reaper read the filter and never answer.
const silent = "\x00silent"

// fakeReaper listens on loopback and answers every connection with reply
// after reading one line. It reports each line it read on lines and whether
// the connection was closed afterwards on closed.
type fakeReaper struct {
	addr   string
	lines  chan string
	closed chan bool
}

func startFakeReaper(t *testing.T, reply string) *fakeReaper {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeReaper{addr: ln.Addr().String(), lines: make(chan string, 8), closed: make(chan bool, 8)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err != nil {
					return
				}
				f.lines <- line
				switch reply {
				case "": // a reaper shutting down: hang up without ACK
					return
				case silent:
					_, _ = conn.Read(make([]byte, 1)) // until the client gives up
					return
				}
				_, _ = io.WriteString(conn, reply)
				// Report whether the client closes its end within a moment.
				_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
				_, err = conn.Read(make([]byte, 1))
				f.closed <- !errors.Is(err, os.ErrDeadlineExceeded)
			}()
		}
	}()
	return f
}

func TestHandshakeRegistersTheFilter(t *testing.T) {
	f := startFakeReaper(t, "ACK\n")
	conn, err := handshake(context.Background(), f.addr, reaperFilter("abc123"))
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if got, want := <-f.lines, "label=dev.noix.pulsix.testdb=abc123\n"; got != want {
		t.Errorf("filter line = %q, want %q", got, want)
	}
	// The connection is what keeps the filter registered: it must stay open.
	if <-f.closed {
		t.Error("the acknowledged connection was closed; it must stay open until the process exits")
	}
}

func TestHandshakeFailsWithoutAck(t *testing.T) {
	for _, tc := range []struct{ name, reply, want string }{
		{"hang up (reaper shutting down)", "", "read ack"},
		{"other reply", "NOPE\n", "unexpected reaper reply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startFakeReaper(t, tc.reply)
			conn, err := handshake(context.Background(), f.addr, reaperFilter("x"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if conn != nil {
				t.Error("a failed handshake returned a connection")
			}
		})
	}
}

func TestHandshakeFailsWhenNothingListens(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if _, err := handshake(context.Background(), addr, reaperFilter("x")); err == nil || !strings.Contains(err.Error(), "dial reaper") {
		t.Fatalf("err = %v, want a dial error", err)
	}
}

// fakeConn is a net.Conn the keepReaped tests hand back; only identity matters.
type fakeConn struct{ net.Conn }

func TestKeepReapedRetriesUntilAReaperAcknowledges(t *testing.T) {
	endpoints := []string{"dying:1", "dying:1", "fresh:2"}
	var asked, shaken []string
	var logs []string
	want := &fakeConn{}
	conn, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		ep := endpoints[len(asked)]
		asked = append(asked, ep)
		return ep, nil
	}, func(_ context.Context, ep string) (net.Conn, error) {
		shaken = append(shaken, ep)
		if ep == "dying:1" {
			return nil, errors.New("read ack: EOF")
		}
		return want, nil
	}, func(format string, args ...any) {
		logs = append(logs, format)
	}, reapWait{total: time.Minute, fresh: time.Minute, poll: time.Millisecond})
	if err != nil || conn != want {
		t.Fatalf("got %v, %v; want the fresh reaper's connection", conn, err)
	}
	if strings.Join(shaken, ",") != "dying:1,dying:1,fresh:2" {
		t.Errorf("handshakes = %v", shaken)
	}
	if len(logs) != 2 {
		t.Errorf("logged %d misses, want 2", len(logs))
	}
}

func TestKeepReapedRetriesAFailedLookup(t *testing.T) {
	calls := 0
	want := &fakeConn{}
	conn, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("reaper: container not healthy")
		}
		return "fresh:2", nil
	}, func(context.Context, string) (net.Conn, error) {
		return want, nil
	}, func(string, ...any) {}, reapWait{total: time.Minute, fresh: time.Minute, poll: time.Millisecond})
	if err != nil || conn != want || calls != 2 {
		t.Fatalf("got %v, %v after %d lookups; want the connection after 2", conn, err, calls)
	}
}

func TestKeepReapedGivesUpAfterTheWait(t *testing.T) {
	_, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		return "dying:1", nil
	}, func(context.Context, string) (net.Conn, error) {
		return nil, errors.New("read ack: connection reset by peer")
	}, func(string, ...any) {}, reapWait{total: 20 * time.Millisecond, fresh: time.Minute, poll: time.Millisecond})
	if err == nil {
		t.Fatal("want an error when no reaper acknowledges")
	}
	for _, part := range []string{"no reaper acknowledged", "20ms", "connection reset by peer"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("err = %q, want it to contain %q", err, part)
		}
	}
}

// TestKeepReapedWaitsOutADyingReaper: the reaper first met may be pruning a
// whole session's containers, refusing every handshake until it exits, for
// longer than a fresh reaper is given (I1 of the 3.170 review). Only the
// overall wait bounds it, and the misses are logged once per interval.
func TestKeepReapedWaitsOutADyingReaper(t *testing.T) {
	const misses = 60 // 60 polls of 1 ms outlast the 20 ms fresh wait
	calls := 0
	var logs int
	want := &fakeConn{}
	start := time.Now()
	conn, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		calls++
		if calls <= misses {
			return "dying:1", nil
		}
		return "fresh:2", nil
	}, func(_ context.Context, ep string) (net.Conn, error) {
		if ep == "dying:1" {
			return nil, errors.New("read ack: EOF")
		}
		return want, nil
	}, func(string, ...any) { logs++ }, reapWait{total: time.Minute, fresh: 20 * time.Millisecond, poll: time.Millisecond, logEvery: time.Hour})
	if err != nil || conn != want {
		t.Fatalf("got %v, %v; want the fresh reaper's connection", conn, err)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("the dying reaper refused for only %v; the test must outlast the fresh wait", elapsed)
	}
	if logs != 1 {
		t.Errorf("logged %d misses, want 1 (the first, then one per hour)", logs)
	}
}

// TestKeepReapedGivesUpOnAFreshReaperThatRefuses: a reaper that appeared
// after the first one refused cannot be pruning, so it gets the short wait.
func TestKeepReapedGivesUpOnAFreshReaperThatRefuses(t *testing.T) {
	calls := 0
	start := time.Now()
	_, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		calls++
		if calls <= 3 {
			return "dying:1", nil
		}
		return "fresh:2", nil
	}, func(context.Context, string) (net.Conn, error) {
		return nil, errors.New("read ack: EOF")
	}, func(string, ...any) {}, reapWait{total: time.Minute, fresh: 20 * time.Millisecond, poll: time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "a new reaper did not acknowledge the test database within 20ms") {
		t.Fatalf("err = %v, want the fresh reaper's wait", err)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Errorf("gave up after %v; the fresh wait, not the overall one, must end it", elapsed)
	}
}

// TestKeepReapedGivesEachNewReaperItsOwnWait: when a fresh reaper goes away
// in turn, the next one starts a fresh wait of its own.
func TestKeepReapedGivesEachNewReaperItsOwnWait(t *testing.T) {
	calls := 0
	want := &fakeConn{}
	conn, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		calls++
		switch {
		case calls == 1:
			return "dying:1", nil
		case calls <= 40: // 40 ms: past fresh:2's own 20 ms
			return "fresh:2", nil
		}
		return "fresh:3", nil
	}, func(_ context.Context, ep string) (net.Conn, error) {
		if ep == "fresh:3" {
			return want, nil
		}
		return nil, errors.New("read ack: EOF")
	}, func(string, ...any) {}, reapWait{total: time.Minute, fresh: 30 * time.Second, poll: time.Millisecond})
	if err != nil || conn != want {
		t.Fatalf("got %v, %v; want fresh:3's connection", conn, err)
	}
}

func TestHandshakeTimesOutOnASilentReaper(t *testing.T) {
	f := startFakeReaper(t, silent)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := handshake(ctx, f.addr, reaperFilter("x"))
	if !errors.Is(err, os.ErrDeadlineExceeded) || !strings.Contains(err.Error(), "read ack") {
		t.Fatalf("err = %v, want the ack read to time out", err)
	}
	if elapsed := time.Since(start); elapsed >= handshakeWait {
		t.Errorf("took %v; the caller's shorter deadline must apply", elapsed)
	}
}

func TestGuardContainerSkipsADisabledReaper(t *testing.T) {
	before := reaperConn
	if err := guardContainer(context.Background(), true, "session", "guard"); err != nil {
		t.Fatalf("guardContainer with the reaper disabled: %v", err)
	}
	if reaperConn != before {
		t.Error("a disabled reaper must not be dialled")
	}
}

func TestNewGuardIDIsRandomHex(t *testing.T) {
	a, b := newGuardID(), newGuardID()
	if len(a) != 32 || a == b || strings.Trim(a, "0123456789abcdef") != "" {
		t.Errorf("guard ids %q, %q: want two different 32-digit hex strings", a, b)
	}
}

func TestOpenKeepsTheDatabaseReaped(t *testing.T) {
	Open(t)
	if testcontainers.ReadConfig().RyukDisabled {
		t.Skip("the reaper is disabled by configuration")
	}
	if reaperConn == nil {
		t.Fatal("start registered no reaper filter for the test database")
	}
}
