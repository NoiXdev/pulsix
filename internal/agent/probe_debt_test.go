package agent

// Probe rounds while their results wait (backlog 3.138): under steady
// probe debt the ack window stays shut, during a reconnect's replay the
// probe route's lock is held, and in both the probe runner must stop
// starting rounds once probes.MaxRounds of them wait — not keep one round
// per slot per interval waiting behind the sink.

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/probe"
	"github.com/noixdev/pulsix/internal/probeconfig"
)

// countingProbes answers every probe with perRound observations (one when
// zero) and counts the rounds started.
type countingProbes struct {
	perRound int
	n        atomic.Int64
}

func (c *countingProbes) registry() probe.Registry {
	return probe.Registry{"tcp": func(context.Context, *probe.Guard, map[string]any, string, map[string]string) []probe.Observation {
		c.n.Add(1)
		out := make([]probe.Observation, max(c.perRound, 1))
		for i := range out {
			out[i] = probe.Observation{Metric: "tcp.up", Item: "live", Value: floatPtr(1)}
		}
		return out
	}}
}

func (c *countingProbes) calls() int { return int(c.n.Load()) }

// debtSpecs is n slots on n targets, each probing every 10 s.
func debtSpecs(n int) []probeconfig.Spec {
	out := make([]probeconfig.Spec, n)
	for i := range out {
		out[i] = probeconfig.Spec{
			TargetHostID: uuid.MustParse(fmt.Sprintf("0198a0b0-0000-7000-8000-%012d", i+1)), CheckKey: "web",
			Plugin: "tcp", ParamsJSON: `{"port":443}`, IntervalSeconds: 10, Address: "192.0.2.7",
		}
	}
	return out
}

// debtLoop is a loop over a stream that acknowledges nothing until the
// test does, probing with cp on a probe ticker and clock the test drives.
type debtLoop struct {
	lt     *loopTest
	l      *Loop
	stream *fakeStream
	cp     *countingProbes
	clock  *settableClock
	ticks  *fakeTickers
}

func newDebtLoop(t *testing.T, perRound int) *debtLoop {
	t.Helper()
	lt := newLoopTest(t)
	// The certificate first, the clock after it (TestProbeRoundReachesTheStreamInChunks).
	lt.withIdentity()
	clock := &settableClock{now: time.Now()}
	lt.setNow(clock.Now)
	stream := newFakeStream()
	stream.holdAcks = true
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	cp := &countingProbes{perRound: perRound}
	ticks := &fakeTickers{}
	l := NewLoop(lt.cfg, lt.dialer, lt.facts, append(lt.options(),
		withProbeRegistry(cp.registry()), withProbeTicker(ticks.factory()))...)
	return &debtLoop{lt: lt, l: l, stream: stream, cp: cp, clock: clock, ticks: ticks}
}

// probeForIntervals assigns 20 slots and lets eleven of their intervals
// pass while nothing is acknowledged, returning once want rounds started
// and the runner has seen every tick.
func (d *debtLoop) probeForIntervals(t *testing.T, want int) {
	t.Helper()
	d.stream.pushManagerMessage(&agentpb.ManagerMessage{ProbeConfig: probeconfig.ToProto(debtSpecs(20))})
	waitFor(t, routeWait, func() bool { _, ts := d.ticks.recorded(); return len(ts) == 1 })
	_, ts := d.ticks.recorded()
	tk := ts[0]
	d.clock.advance(10 * time.Second)
	tk.c <- d.clock.Now()
	waitFor(t, routeWait, func() bool { return d.cp.calls() >= want })
	for range 10 {
		d.clock.advance(10 * time.Second)
		tk.c <- d.clock.Now()
	}
	// The runner takes a tick only after it dispatched for the one before.
	tk.c <- d.clock.Now()
}

// ackUntil acknowledges every message sent until cond holds.
func (d *debtLoop) ackUntil(t *testing.T, cond func() bool) {
	t.Helper()
	acked := 0
	waitFor(t, routeWait, func() bool {
		for ; acked < len(d.stream.sentMessages()); acked++ {
			d.stream.pushManagerMessage(&agentpb.ManagerMessage{Ack: true})
		}
		return cond()
	})
}

// probeWindowWaiting is how many probe messages wait for the live probe
// sender's ack window.
func probeWindowWaiting(l *Loop) int {
	l.probeRoute.mu.Lock()
	s := l.probeRoute.sender
	l.probeRoute.mu.Unlock()
	if s == nil || s.window == nil {
		return 0
	}
	return s.window.waiting()
}

// TestProbeRoundsStayBoundedUnderSteadyDebt: with the ack window shut (the
// manager pacing probe results it admits more slowly than they come),
// eleven intervals of 20 slots of 50 observations start as many rounds as
// the probe outbox queues (backlog 3.139) plus probes.MaxRounds held
// waiting for its room — not 220; a check result does not wait, and once
// the manager acknowledges, the rounds go out.
func TestProbeRoundsStayBoundedUnderSteadyDebt(t *testing.T) {
	const perRound = 50
	want := probes.MaxRounds + probeOutboxCap/perRound
	d := newDebtLoop(t, perRound)
	cancel, done := runLoop(t, d.l)
	defer stopLoop(t, cancel, done)
	// The facts and the first heartbeat, unacknowledged, shut the window.
	waitFor(t, routeWait, func() bool { return heartbeatCount(d.stream) == 1 })

	d.probeForIntervals(t, want)
	if n := d.cp.calls(); n != want {
		t.Errorf("%d probe rounds started while their results waited, want %d", n, want)
	}
	if n := probeWindowWaiting(d.l); n > 1 {
		t.Errorf("%d probe messages wait for the ack window, want at most the outbox's one", n)
	}
	if n := len(probeResultMessages(d.stream)); n != 0 {
		t.Errorf("%d probe messages went out with the window shut", n)
	}
	d.l.handleResults(manyResults(1, d.lt.now()))
	if n := len(checkResultMessages(d.stream)); n != 1 {
		t.Fatalf("a check result waited behind the held probe rounds (%d sent)", n)
	}

	d.ackUntil(t, func() bool { return len(deliveredProbeItems(d.stream)) >= want*perRound })
}

// TestProbeRoundsStayBoundedDuringAReplay: while a reconnect's probe
// replay waits for acknowledgements under the probe route's lock, eleven
// intervals of 20 slots start probes.MaxRounds rounds, not 220 (they wait
// for the route, ahead of the outbox); once the manager acknowledges, the
// replayed messages go out first and the live rounds after them.
func TestProbeRoundsStayBoundedDuringAReplay(t *testing.T) {
	d := newDebtLoop(t, 1)
	const replayed = 5
	d.l.handleProbeResults(manyProbeResults(replayed*maxResultsPerMessage, d.lt.now()))
	cancel, done := runLoop(t, d.l)
	defer stopLoop(t, cancel, done)
	waitFor(t, routeWait, func() bool { return heartbeatCount(d.stream) == 1 })

	d.probeForIntervals(t, probes.MaxRounds)
	if n := d.cp.calls(); n != probes.MaxRounds {
		t.Errorf("%d probe rounds started during the replay, want %d", n, probes.MaxRounds)
	}
	if n := len(probeResultMessages(d.stream)); n > 1 {
		t.Errorf("%d probe messages went out with nothing acknowledged, want at most 1", n)
	}

	d.ackUntil(t, func() bool {
		return len(deliveredProbeItems(d.stream)) >= replayed*maxResultsPerMessage+probes.MaxRounds
	})
	msgs := probeResultMessages(d.stream)
	for i, m := range msgs {
		live := m.GetResults()[0].GetItem() == "live"
		if live != (i >= replayed) {
			t.Fatalf("probe message %d (live %v) out of order: the replayed messages go first", i, live)
		}
	}
}
