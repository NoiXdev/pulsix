package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// manualTimer is an ackTimer the test fires by hand.
type manualTimer struct {
	mu sync.Mutex
	c  chan time.Time
	n  int
}

func (m *manualTimer) start(time.Duration) (<-chan time.Time, func() bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.n++
	m.c = make(chan time.Time, 1)
	return m.c, func() bool { return true }
}

// starts reports how many timers were started.
func (m *manualTimer) starts() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.n
}

func (m *manualTimer) fire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.c <- time.Time{}
}

// windowedSender is a sender over stream with the ack window on, its
// timer driven by the test.
func windowedSender(stream Stream, timer *manualTimer, log *slog.Logger) *streamSender {
	s := newStreamSender(stream)
	s.windowProbes(newAckWindow(timer.start, log))
	return s
}

// awaitWaiting waits until n probe sends wait for the window.
func awaitWaiting(t *testing.T, s *streamSender, n int) {
	t.Helper()
	waitFor(t, routeWait, func() bool { return s.window.waiting() == n })
}

func heartbeatMsg() *agentpb.AgentMessage {
	return &agentpb.AgentMessage{Body: &agentpb.AgentMessage_Heartbeat{Heartbeat: &agentpb.Heartbeat{}}}
}

// TestProbeResultsWaitForTheAckWindowButOthersDoNot (backlog 3.136, steady
// probe debt): with two messages unacknowledged a probe results message
// waits, so probe messages never pile up on the stream ahead of check
// results; check results and heartbeats go out at once regardless, and
// an acknowledgement releases the probe message.
func TestProbeResultsWaitForTheAckWindowButOthersDoNot(t *testing.T) {
	stream := &chunkingStream{}
	timer := &manualTimer{}
	s := windowedSender(stream, timer, slog.New(slog.DiscardHandler))
	now := time.Now()
	if _, err := s.sendProbeResultsChunked(manyProbeResults(1, now)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sendProbeResultsChunked(manyProbeResults(1, now)); err != nil {
		t.Fatal(err)
	}
	third := make(chan error, 1)
	go func() {
		_, err := s.sendProbeResultsChunked(manyProbeResults(1, now))
		third <- err
	}()
	awaitWaiting(t, s, 1)

	if _, err := s.sendResultsChunked(manyResults(3, now)); err != nil {
		t.Fatal(err)
	}
	if err := s.send(heartbeatMsg()); err != nil {
		t.Fatal(err)
	}
	if got := len(stream.sentMessages()); got != 4 {
		t.Fatalf("sent %d messages, want 2 probe + check results + heartbeat with the third probe waiting", got)
	}
	if got := len(probeResultMessages(stream)); got != 2 {
		t.Fatalf("%d probe messages went out with the window full, want 2", got)
	}

	// Four unacknowledged now; the probe goes once fewer than two are.
	for range 2 {
		s.acked()
	}
	awaitWaiting(t, s, 1)
	if got := len(probeResultMessages(stream)); got != 2 {
		t.Fatalf("the probe went out with two messages still unacknowledged (%d probe messages)", got)
	}
	s.acked()
	select {
	case err := <-third:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(routeWait):
		t.Fatal("an acknowledgement did not release the waiting probe message")
	}
	if got := len(probeResultMessages(stream)); got != 3 {
		t.Fatalf("probe messages = %d, want 3", got)
	}
}

// TestAckWindowResyncsAfterItsWait (backlog 3.136, R8): a window that does
// not open within its wait takes its count as drifted, resets it and lets
// the probe message go, logging that once.
func TestAckWindowResyncsAfterItsWait(t *testing.T) {
	stream := &chunkingStream{}
	timer := &manualTimer{}
	var logs bytes.Buffer
	s := windowedSender(stream, timer, slog.New(slog.NewTextHandler(&logs, nil)))
	for range probeAckWindow {
		if err := s.send(heartbeatMsg()); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.sendProbeResultsChunked(manyProbeResults(1, time.Now()))
		done <- err
	}()
	awaitWaiting(t, s, 1)
	timer.fire()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(routeWait):
		t.Fatal("the window's wait ran out and the probe message still waits")
	}
	if !strings.Contains(logs.String(), "acknowledgement") {
		t.Fatalf("the resync was not logged:\n%s", logs.String())
	}
	// The count restarted from the probe message itself.
	if err := s.send(heartbeatMsg()); err != nil {
		t.Fatal(err)
	}
	if got := s.window.unackedNow(); got != 2 {
		t.Fatalf("unacknowledged after the resync = %d, want 2", got)
	}
}

// TestAWaitingProbeMessageEndsWithTheStream: a probe message waiting for
// the window fails when the stream's context ends, so a session's teardown
// never waits on it; the sink buffers it like any failed send.
func TestAWaitingProbeMessageEndsWithTheStream(t *testing.T) {
	stream := newFakeStream()
	stream.recvC = nil // no auto-acks: the window stays full
	ctx, cancel := context.WithCancel(t.Context())
	stream.ctx = ctx
	s := windowedSender(stream, &manualTimer{}, slog.New(slog.DiscardHandler))
	for range probeAckWindow {
		if err := s.send(heartbeatMsg()); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.sendProbeResultsChunked(manyProbeResults(1, time.Now()))
		done <- err
	}()
	awaitWaiting(t, s, 1)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a probe message waiting on an ended stream reported success")
		}
	case <-time.After(routeWait):
		t.Fatal("ending the stream did not end the wait")
	}
}

// TestManagerAcknowledgementsOpenTheWindow: the session's receive side
// counts every acknowledgement into the window (consumeManagerMessages).
func TestManagerAcknowledgementsOpenTheWindow(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	stream := newFakeStream() // acknowledges every message it is sent
	stream.ctx = t.Context()
	s := windowedSender(stream, &manualTimer{}, slog.New(slog.DiscardHandler))
	go func() { _ = l.consumeManagerMessages(stream, s) }()
	t.Cleanup(stream.closeRecv)
	results := manyProbeResults(5*maxResultsPerMessage, lt.now())
	sent := make(chan error, 1)
	go func() {
		_, err := s.sendProbeResultsChunked(results)
		sent <- err
	}()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(routeWait):
		t.Fatal("acknowledged probe messages did not open the window")
	}
	if got := len(stream.sentMessages()); got != 5 {
		t.Fatalf("sent %d probe messages, want 5", got)
	}
}
