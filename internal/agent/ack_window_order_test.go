package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// fakeClock is an ackTimer source on injected time: a timer fires when the
// test advances the clock past its deadline, and a stopped one never does.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Duration
	timers []*fakeTimer
}

type fakeTimer struct {
	at      time.Duration
	c       chan time.Time
	stopped bool
	fired   bool
}

func (f *fakeClock) start(d time.Duration) (<-chan time.Time, func() bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := &fakeTimer{at: f.now + d, c: make(chan time.Time, 1)}
	f.timers = append(f.timers, t)
	return t.c, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		t.stopped = true
		return !t.fired
	}
}

func (f *fakeClock) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now += d
	live := f.timers[:0]
	for _, t := range f.timers {
		if t.stopped || t.fired {
			continue
		}
		if t.at <= f.now {
			t.fired = true
			t.c <- time.Time{}
			continue
		}
		live = append(live, t)
	}
	f.timers = live
}

// TestAnAcknowledgementRestartsTheWindowsWait (review B2): the safety net
// fires after probeAckWait without any acknowledgement, not probeAckWait
// after a probe message began to wait. An acknowledgement that does not
// grant a waiter (the window stays full) still restarts its wait.
func TestAnAcknowledgementRestartsTheWindowsWait(t *testing.T) {
	timer := &manualTimer{}
	w := newAckWindow(timer.start, slog.New(slog.DiscardHandler))
	w.sent()
	w.sent()
	done := make(chan error, 1)
	go func() { done <- w.reserve(context.Background()) }()
	waitFor(t, routeWait, func() bool { return w.waiting() == 1 })
	w.sent() // a check result: three unacknowledged
	before := timer.starts()
	w.acked() // two: the window stays full
	waitFor(t, routeWait, func() bool { return timer.starts() > before })
	if w.waiting() != 1 {
		t.Fatal("the probe message went out with the window full")
	}
	w.acked()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestSteadyProbeDebtKeepsTheAckWindow (backlog 3.136 case (a), review
// B2): forty probe senders wait for a window that the manager opens once a
// second, for five minutes of injected time — every sender waits far
// longer than probeAckWait, but acknowledgements keep arriving, so the
// window never resyncs, never has more than two probe messages out, and
// check results never wait.
func TestSteadyProbeDebtKeepsTheAckWindow(t *testing.T) {
	const senders = 40
	clock := &fakeClock{}
	logs := &syncWriter{w: &bytes.Buffer{}}
	stream := &chunkingStream{}
	s := newStreamSender(stream)
	s.windowProbes(newAckWindow(clock.start, slog.New(slog.NewTextHandler(logs, nil))))
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() {
		cancel()
		for range senders {
			s.acked()
		}
		wg.Wait()
	}()
	for i := range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				if err := s.window.reserve(ctx); err != nil {
					return
				}
				if err := s.sendNow(probeMsg(strconv.Itoa(i))); err != nil {
					return
				}
			}
		}()
	}
	steady := func() bool { return s.window.waiting() == senders && s.window.unackedNow() == probeAckWindow }
	waitFor(t, routeWait, steady)
	const seconds = 300
	for range seconds {
		if _, err := s.sendResultsChunked(manyResults(1, time.Now())); err != nil {
			t.Fatal(err)
		}
		s.acked() // the check result's
		s.acked() // one probe batch stored
		waitFor(t, routeWait, steady)
		clock.advance(time.Second)
	}
	if strings.Contains(logs.String(), "acknowledgement") || s.window.resyncCount() != 0 {
		t.Fatalf("the window resynced under steady acknowledgements:\n%s", logs.String())
	}
	if got := len(probeResultMessages(stream)); got != probeAckWindow+seconds {
		t.Fatalf("%d probe messages went out, want %d: one per acknowledgement after the first two", got, probeAckWindow+seconds)
	}
	if got := len(stream.batches()); got != seconds {
		t.Fatalf("%d check results messages went out, want every one (%d)", got, seconds)
	}
}

// TestProbeMessagesGoOutInTheOrderTheyWaited (review I1): the window is
// granted in arrival order, so rounds of one probe slot that wait together
// reach the manager in the order they were produced.
func TestProbeMessagesGoOutInTheOrderTheyWaited(t *testing.T) {
	stream := &chunkingStream{}
	s := windowedSender(stream, &manualTimer{}, slog.New(slog.DiscardHandler))
	for range probeAckWindow {
		if err := s.send(heartbeatMsg()); err != nil {
			t.Fatal(err)
		}
	}
	const waiters = 8
	for i := range waiters {
		go func() { _ = s.sendProbe(probeMsg(strconv.Itoa(i))) }()
		awaitWaiting(t, s, i+1)
	}
	for i := range waiters {
		s.acked()
		waitFor(t, routeWait, func() bool { return len(probeResultMessages(stream)) == i+1 })
	}
	for i, m := range probeResultMessages(stream) {
		if got := m.GetResults()[0].GetItem(); got != strconv.Itoa(i) {
			t.Fatalf("probe message %d carries round %s: the window was not granted in arrival order", i, got)
		}
	}
}

// TestACancelledWaiterGivesItsTurnAway: a probe message whose stream ended
// while it waited leaves the queue, and the next acknowledgement grants the
// one behind it.
func TestACancelledWaiterGivesItsTurnAway(t *testing.T) {
	timer := &manualTimer{}
	w := newAckWindow(timer.start, slog.New(slog.DiscardHandler))
	w.sent()
	w.sent()
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { first <- w.reserve(ctx) }()
	waitFor(t, routeWait, func() bool { return w.waiting() == 1 })
	second := make(chan error, 1)
	go func() { second <- w.reserve(context.Background()) }()
	waitFor(t, routeWait, func() bool { return w.waiting() == 2 })
	cancel()
	if err := <-first; err == nil {
		t.Fatal("a cancelled waiter reported success")
	}
	w.acked()
	select {
	case err := <-second:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(routeWait):
		t.Fatal("the acknowledgement did not reach the waiter behind a cancelled one")
	}
	if got := w.unackedNow(); got != probeAckWindow {
		t.Fatalf("unacknowledged = %d, want %d", got, probeAckWindow)
	}
}

// probeMsg is a ProbeResults message of one result whose item is item.
func probeMsg(item string) *agentpb.AgentMessage {
	return &agentpb.AgentMessage{Body: &agentpb.AgentMessage_ProbeResults{ProbeResults: &agentpb.ProbeResults{
		Results: []*agentpb.ProbeResult{{CheckKey: "web", Item: item, Metric: "tcp.up"}},
	}}}
}

// syncWriter serialises writes into w; the window logs from its waiters'
// goroutines.
type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.String()
}

// TestAStalledWindowPausesOnceForAllItsWaiters (backlog 3.136 re-review
// R1-N1): when acknowledgements stop altogether, the safety net is one
// window-wide wait, as R8 says — each probeAckWait without an
// acknowledgement frees the window once, letting probeAckWindow messages
// through, not one resync per waiting message.
func TestAStalledWindowPausesOnceForAllItsWaiters(t *testing.T) {
	const waiters = 6
	clock := &fakeClock{}
	w := newAckWindow(clock.start, slog.New(slog.DiscardHandler))
	w.sent()
	w.sent()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range waiters {
		go func() { _ = w.reserve(ctx) }()
	}
	waitFor(t, routeWait, func() bool { return w.waiting() == waiters })
	for round := 1; round <= 2; round++ {
		clock.advance(probeAckWait)
		want := waiters - round*probeAckWindow
		waitFor(t, routeWait, func() bool { return w.resyncCount() >= round && w.waiting() <= want })
		if got := w.waiting(); got != want {
			t.Fatalf("after %d stalled waits %d messages still wait, want %d: each wait must free the window once", round, got, want)
		}
		if got := w.resyncCount(); got != round {
			t.Fatalf("resyncs after %d stalled waits = %d, want %d", round, got, round)
		}
	}
}
