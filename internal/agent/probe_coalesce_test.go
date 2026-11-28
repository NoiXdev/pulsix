package agent

// Probe rounds coalesced into fuller messages (backlog 3.139), at the
// loop: many small rounds over a slow acknowledgement round trip reach the
// manager's admitted rate, and rounds queued at a stream that fails are
// replayed on the next one, each result exactly once and in order.

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// smallRound is round i's n results, items "r<i>-<j>" in order.
func smallRound(i, n int, at time.Time) []probes.Result {
	out := make([]probes.Result, n)
	for j := range out {
		out[j] = probes.Result{TargetHostID: probeTarget, CheckKey: "web", Item: fmt.Sprintf("r%d-%d", i, j),
			Metric: "tcp.up", Value: floatPtr(1), At: at}
	}
	return out
}

// deliveredProbeItems is every probe result item streams received, in the
// order sent.
func deliveredProbeItems(streams ...*fakeStream) []string {
	var out []string
	for _, s := range streams {
		for _, m := range probeResultMessages(s) {
			for _, r := range m.GetResults() {
				out = append(out, r.GetItem())
			}
		}
	}
	return out
}

// checkEachRoundOnceInOrder fails unless items holds every result of
// rounds rounds of n exactly once, each round's in order.
func checkEachRoundOnceInOrder(t *testing.T, items []string, rounds, n int) {
	t.Helper()
	seen := map[string]bool{}
	next := make([]int, rounds)
	for _, it := range items {
		if seen[it] {
			t.Fatalf("result %s delivered twice", it)
		}
		seen[it] = true
		var i, j int
		if _, err := fmt.Sscanf(it, "r%d-%d", &i, &j); err != nil || i >= rounds {
			t.Fatalf("unexpected result %q", it)
		}
		if j != next[i] {
			t.Fatalf("round %d's result %d delivered before its result %d", i, j, next[i])
		}
		next[i]++
	}
	if len(seen) != rounds*n {
		t.Fatalf("%d results delivered, want %d", len(seen), rounds*n)
	}
}

// probeOutboxQueued is how many results wait in the live probe sender's
// outbox (none while no sender is live).
func probeOutboxQueued(l *Loop) int {
	l.probeRoute.mu.Lock()
	s := l.probeRoute.sender
	l.probeRoute.mu.Unlock()
	if s == nil || s.outbox == nil {
		return 0
	}
	return s.outbox.queuedNow()
}

func probeRouteLive(l *Loop) bool {
	l.probeRoute.mu.Lock()
	defer l.probeRoute.mu.Unlock()
	return l.probeRoute.sender != nil
}

// TestSmallProbeRoundsReachTheAdmittedRateOverASlowRoundTrip: 400 rounds of
// five results — 200 slots of a small probe — wait while the manager
// acknowledges one round trip at a time. The window lets two messages out
// per round trip; one message per round delivered 10 results a round
// trip, far below the 409.6 a second the manager admits at a 1 s round
// trip. Coalesced, each round trip carries two full messages, 400 results,
// so the 2 000 go out in five round trips, every result once, each
// round's in order.
func TestSmallProbeRoundsReachTheAdmittedRateOverASlowRoundTrip(t *testing.T) {
	lt := newLoopTest(t)
	lt.withIdentity()
	stream := newFakeStream()
	stream.holdAcks = true
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	l := lt.newLoop()
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	waitFor(t, routeWait, func() bool { return heartbeatCount(stream) == 1 && probeRouteLive(l) })

	const rounds, perRound, perTrip = 400, 5, 2 * maxResultsPerMessage
	const total = rounds * perRound
	for i := range rounds {
		go l.handleProbeResults(smallRound(i, perRound, lt.now()))
	}

	acked, trips := 0, 0
	for len(deliveredProbeItems(stream)) < total {
		if trips == 8 {
			t.Fatalf("%d of %d results delivered after %d round trips, want all within %d",
				len(deliveredProbeItems(stream)), total, trips, total/perTrip)
		}
		// Before the round trip ends, the outbox holds as many results as
		// the next two messages carry (review N2: its own state, not a
		// deadline; routeWait only guards against a hang).
		want := min(perTrip, total-len(deliveredProbeItems(stream)))
		waitFor(t, routeWait, func() bool { return probeOutboxQueued(l) >= want })
		before := len(probeResultMessages(stream))
		for ; acked < len(stream.sentMessages()); acked++ {
			stream.pushManagerMessage(ackMsg())
		}
		trips++
		messages := min(probeAckWindow, (want+maxResultsPerMessage-1)/maxResultsPerMessage)
		waitFor(t, routeWait, func() bool { return len(probeResultMessages(stream)) >= before+messages })
	}
	if trips > total/perTrip {
		t.Errorf("%d round trips for %d results, want %d (two full messages each)", trips, total, total/perTrip)
	}
	for i, m := range probeResultMessages(stream) {
		if n := len(m.GetResults()); n > maxResultsPerMessage {
			t.Fatalf("probe message %d carries %d results, over %d", i, n, maxResultsPerMessage)
		}
	}
	checkEachRoundOnceInOrder(t, deliveredProbeItems(stream), rounds, perRound)
}

// TestProbeResultsQueuedAtAFailedStreamAreReplayedOnce: rounds queued
// while the window is shut, on a stream that then fails, go into the
// probe ring and are replayed on the next stream: every result reaches the
// manager exactly once, each round's in order.
func TestProbeResultsQueuedAtAFailedStreamAreReplayedOnce(t *testing.T) {
	lt := newLoopTest(t)
	lt.withIdentity()
	first, second := newFakeStream(), newFakeStream()
	first.holdAcks = true
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{first, second}}
	l := lt.newLoop()
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	waitFor(t, routeWait, func() bool { return heartbeatCount(first) == 1 && probeRouteLive(l) })

	const rounds, perRound = 60, 5
	var returned atomic.Int64
	for i := range rounds {
		go func() {
			l.handleProbeResults(smallRound(i, perRound, lt.now()))
			returned.Add(1)
		}()
	}
	// Every round is queued (300 results fit the outbox); one round trip
	// lets two messages out, and the rest waits.
	waitFor(t, routeWait, func() bool { return int(returned.Load()) == rounds })
	for range len(first.sentMessages()) {
		first.pushManagerMessage(ackMsg())
	}
	waitFor(t, routeWait, func() bool { return len(probeResultMessages(first)) == probeAckWindow })
	first.failRecv(errors.New("connection reset"))

	waitFor(t, routeWait, func() bool {
		return int(returned.Load()) == rounds && len(deliveredProbeItems(first, second)) == rounds*perRound
	})
	checkEachRoundOnceInOrder(t, deliveredProbeItems(first, second), rounds, perRound)
}

func ackMsg() *agentpb.ManagerMessage { return &agentpb.ManagerMessage{Ack: true} }
