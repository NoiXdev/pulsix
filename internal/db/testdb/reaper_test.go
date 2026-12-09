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
				if reply == "" { // a reaper shutting down: hang up without ACK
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
	}, time.Minute, time.Millisecond)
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
	}, func(string, ...any) {}, time.Minute, time.Millisecond)
	if err != nil || conn != want || calls != 2 {
		t.Fatalf("got %v, %v after %d lookups; want the connection after 2", conn, err, calls)
	}
}

func TestKeepReapedGivesUpAfterTheWait(t *testing.T) {
	_, err := keepReaped(context.Background(), func(context.Context) (string, error) {
		return "dying:1", nil
	}, func(context.Context, string) (net.Conn, error) {
		return nil, errors.New("read ack: connection reset by peer")
	}, func(string, ...any) {}, 20*time.Millisecond, time.Millisecond)
	if err == nil {
		t.Fatal("want an error when no reaper acknowledges")
	}
	for _, part := range []string{"no reaper acknowledged", "20ms", "connection reset by peer"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("err = %q, want it to contain %q", err, part)
		}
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
