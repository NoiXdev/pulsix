package agent

import (
	"testing"

	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// TestProbeReplayDoesNotHoldTheHeartbeatOrCheckResults (backlog 3.136,
// replay after a long outage): a reconnect's probe replay waits for the
// manager's acknowledgements, as it does while the manager paces it; the
// session's first heartbeat and live check results go out meanwhile, and
// a probe result produced during the replay goes out after the replayed
// ones, never ahead of them.
func TestProbeReplayDoesNotHoldTheHeartbeatOrCheckResults(t *testing.T) {
	lt := newLoopTest(t)
	lt.withIdentity()
	stream := newFakeStream()
	stream.holdAcks = true
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	l := lt.newLoop()
	const replayed = 5
	l.handleProbeResults(manyProbeResults(replayed*maxResultsPerMessage, lt.now()))

	cancel, done := runLoop(t, l)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	}()

	// Two unacknowledged messages (the facts and a replayed probe message
	// or the heartbeat) fill the window: the replay waits for an
	// acknowledgement, and the heartbeat does not.
	waitFor(t, routeWait, func() bool { return heartbeatCount(stream) == 1 })
	if got := len(probeResultMessages(stream)); got > 1 {
		t.Fatalf("%d replayed probe messages went out with no acknowledgement, want at most 1", got)
	}
	l.handleResults(manyResults(1, lt.now()))
	if got := len(checkResultMessages(stream)); got != 1 {
		t.Fatalf("live check results waited behind the probe replay (%d messages sent)", got)
	}
	live := make(chan struct{})
	go func() {
		defer close(live)
		l.handleProbeResults([]probes.Result{{TargetHostID: probeTarget, CheckKey: "web", Item: "live",
			Metric: "tcp.up", Value: floatPtr(1), At: lt.now()}})
	}()

	// Acknowledge what has been sent, as the manager would once stored.
	acked := 0
	waitFor(t, routeWait, func() bool {
		for ; acked < len(stream.sentMessages()); acked++ {
			stream.pushManagerMessage(&agentpb.ManagerMessage{Ack: true})
		}
		return len(probeResultMessages(stream)) == replayed+1
	})
	<-live
	msgs := probeResultMessages(stream)
	for i, m := range msgs[:replayed] {
		if n := len(m.GetResults()); n != maxResultsPerMessage || m.GetResults()[0].GetItem() == "live" {
			t.Fatalf("probe message %d = %d results starting %q, want a replayed chunk", i, n, m.GetResults()[0].GetItem())
		}
	}
	if got := msgs[replayed].GetResults()[0].GetItem(); got != "live" {
		t.Fatalf("the last probe message starts %q, want the live result after the replay", got)
	}
}

func heartbeatCount(stream *fakeStream) int {
	n := 0
	for _, m := range stream.sentMessages() {
		if m.GetHeartbeat() != nil {
			n++
		}
	}
	return n
}
