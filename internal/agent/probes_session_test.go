// Tests for how the loop and stream session wire the probe runner in
// (backlog 3.13a): the heartbeat's probes_supported and
// probe_config_version, a pushed ProbeConfig reaching the runner (and an
// unreadable one not), a round's results reaching the stream as
// ProbeResults in chunks, and the disconnect ring's replay of probe results
// next to check results. The runner itself is pinned in
// internal/agent/probes.
package agent

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/probes"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/probe"
	"github.com/noixdev/pulsix/internal/probeconfig"
)

var probeTarget = uuid.MustParse("0198a0b0-0000-7000-8000-0000000000aa")

// settableClock is a wall clock a test moves.
type settableClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *settableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *settableClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func probeSpecs() []probeconfig.Spec {
	return []probeconfig.Spec{{
		TargetHostID: probeTarget, CheckKey: "web", Plugin: "tcp",
		ParamsJSON: `{"port":443}`, IntervalSeconds: 60, Address: "192.0.2.7",
	}}
}

// probeResultMessages returns every ProbeResults message sent so far.
func probeResultMessages(stream interface {
	sentMessages() []*agentpb.AgentMessage
},
) []*agentpb.ProbeResults {
	var out []*agentpb.ProbeResults
	for _, m := range stream.sentMessages() {
		if pr := m.GetProbeResults(); pr != nil {
			out = append(out, pr)
		}
	}
	return out
}

func TestHeartbeatReportsProbeSupportAndTheAppliedVersion(t *testing.T) {
	lt := newLoopTest(t)
	lt.withIdentity()
	stream := newFakeStream()
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	l := lt.newLoop()
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)

	waitFor(t, 2*time.Second, func() bool { return len(heartbeats(stream)) > 0 })
	first := heartbeats(stream)[0]
	if !first.GetProbesSupported() {
		t.Error("the heartbeat does not report probes_supported")
	}
	if v := first.GetProbeConfigVersion(); v != "" {
		t.Errorf("probe_config_version before any config = %q, want empty", v)
	}

	specs := probeSpecs()
	stream.pushManagerMessage(&agentpb.ManagerMessage{Ack: true, ProbeConfig: probeconfig.ToProto(specs)})
	want := probeconfig.Version(specs)
	waitFor(t, 2*time.Second, func() bool { return l.probes.Version() == want })

	_, tickers := lt.waitForTickers(1)
	before := len(heartbeats(stream))
	tickers[0].c <- time.Now()
	waitFor(t, 2*time.Second, func() bool { return len(heartbeats(stream)) > before })
	last := heartbeats(stream)[len(heartbeats(stream))-1]
	if v := last.GetProbeConfigVersion(); v != want {
		t.Errorf("probe_config_version after the config = %q, want %q", v, want)
	}

	// The empty set is a version of its own, not "".
	stream.pushManagerMessage(&agentpb.ManagerMessage{ProbeConfig: probeconfig.ToProto(nil)})
	waitFor(t, 2*time.Second, func() bool { return l.probes.Version() == probeconfig.Version(nil) })
}

func TestUnreadableProbeConfigKeepsTheRunningSet(t *testing.T) {
	lt := newLoopTest(t)
	lt.withIdentity()
	stream := newFakeStream()
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	logs := &lockedLog{}
	l := NewLoop(lt.cfg, lt.dialer, lt.facts, append(lt.options(), WithLogger(slog.New(slog.NewTextHandler(logs, nil))))...)
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)

	specs := probeSpecs()
	stream.pushManagerMessage(&agentpb.ManagerMessage{ProbeConfig: probeconfig.ToProto(specs)})
	want := probeconfig.Version(specs)
	waitFor(t, 2*time.Second, func() bool { return l.probes.Version() == want })

	bad := probeconfig.ToProto(nil)
	bad.Version = "other"
	bad.Probes = []*agentpb.ProbeSpec{{TargetHostId: "0198A0B0-0000-7000-8000-0000000000AA", CheckKey: "web", Plugin: "tcp"}}
	stream.pushManagerMessage(&agentpb.ManagerMessage{ProbeConfig: bad})
	waitFor(t, 2*time.Second, func() bool {
		return containsAll(logs.String(), "probe configuration", "not a canonical UUID")
	})
	if v := l.probes.Version(); v != want {
		t.Fatalf("version after an unreadable config = %q, want the running set's %q", v, want)
	}
}

// stopLoop cancels a loop started with runLoop and checks it ended cleanly.
func stopLoop(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
}

// lockedLog is a log sink safe to read while the loop writes to it.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (w *lockedLog) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedLog) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

// TestProbeRoundReachesTheStreamInChunks runs one round of a probe that
// reports 450 observations: they go out as ProbeResults of 200, 200 and
// 50, each naming the target and sharing the round's At.
func TestProbeRoundReachesTheStreamInChunks(t *testing.T) {
	lt := newLoopTest(t)
	// The certificate first, the clock after it: NotBefore is stored to
	// the second, so a clock read before issuing can fall a second boundary
	// short of it and the identity reads as not yet valid.
	lt.withIdentity()
	clock := &settableClock{now: time.Now()}
	lt.setNow(clock.Now)
	stream := newFakeStream()
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	const n = 2*maxResultsPerMessage + 50
	reg := probe.Registry{"tcp": func(context.Context, *probe.Guard, map[string]any, string, map[string]string) []probe.Observation {
		out := make([]probe.Observation, n)
		for i := range out {
			out[i] = probe.Observation{Metric: "tcp.up", Item: "i" + strconv.Itoa(i), Value: floatPtr(1)}
		}
		return out
	}}
	probeTicks := &fakeTickers{}
	l := NewLoop(lt.cfg, lt.dialer, lt.facts, append(lt.options(),
		withProbeRegistry(reg), withProbeTicker(probeTicks.factory()))...)
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	waitFor(t, 2*time.Second, func() bool { return len(heartbeats(stream)) > 0 })

	stream.pushManagerMessage(&agentpb.ManagerMessage{ProbeConfig: probeconfig.ToProto(probeSpecs())})
	waitFor(t, 2*time.Second, func() bool { _, ts := probeTicks.recorded(); return len(ts) == 1 })
	clock.advance(2 * time.Minute)
	_, ts := probeTicks.recorded()
	ts[0].c <- clock.Now()

	waitFor(t, 2*time.Second, func() bool { return len(probeResultMessages(stream)) == 3 })
	msgs := probeResultMessages(stream)
	var at time.Time
	for i, want := range []int{maxResultsPerMessage, maxResultsPerMessage, 50} {
		got := msgs[i].GetResults()
		if len(got) != want {
			t.Fatalf("message %d carries %d results, want %d", i, len(got), want)
		}
		for _, r := range got {
			if r.GetTargetHostId() != probeTarget.String() || r.GetCheckKey() != "web" || r.GetValue() != 1 {
				t.Fatalf("result %v does not carry its slot and value", r)
			}
			if at.IsZero() {
				at = r.GetAt().AsTime()
			}
			if !r.GetAt().AsTime().Equal(at) {
				t.Fatalf("results of one round carry different At: %s and %s", at, r.GetAt().AsTime())
			}
		}
	}
	if len(checkResultMessages(stream)) != 0 {
		t.Fatal("probe results went out as check results")
	}
}

// TestProbeResultsAreBufferedAndReplayedAfterCheckResults: while no
// stream is up, probe results land in their own 15-minute ring; the
// reconnect replays check results first, as before, and then probe
// results, in chunks.
func TestProbeResultsAreBufferedAndReplayedAfterCheckResults(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	now := lt.now()
	l.handleResults(manyResults(3, now))
	l.handleProbeResults(manyProbeResults(maxResultsPerMessage+1, now))

	stream := &chunkingStream{}
	if err := l.activateSender(newStreamSender(stream)); err != nil {
		t.Fatalf("activate: %v", err)
	}
	sent := stream.sentMessages()
	if len(sent) != 3 {
		t.Fatalf("replayed %d messages, want 1 check results + 2 probe results", len(sent))
	}
	if sent[0].GetCheckResults() == nil || len(sent[0].GetCheckResults().GetResults()) != 3 {
		t.Fatalf("first replayed message = %v, want the 3 check results", sent[0])
	}
	if n := len(sent[1].GetProbeResults().GetResults()); n != maxResultsPerMessage {
		t.Fatalf("second message carries %d probe results, want %d", n, maxResultsPerMessage)
	}
	if n := len(sent[2].GetProbeResults().GetResults()); n != 1 {
		t.Fatalf("third message carries %d probe results, want 1", n)
	}
	if len(l.probeBuffer.Drain()) != 0 || len(l.buffer.Drain()) != 0 {
		t.Fatal("a successful replay left results in a ring")
	}

	// Live: with the sender active, results go straight out.
	l.handleProbeResults(manyProbeResults(2, now))
	if got := len(probeResultMessages(stream)); got != 3 {
		t.Fatalf("probe results messages = %d, want 3", got)
	}
}

// TestFailedProbeReplayPutsBackOnlyTheUndelivered: the probe ring follows
// the check ring's no-duplicate rule — what went out before the stream
// died is not replayed again.
func TestFailedProbeReplayPutsBackOnlyTheUndelivered(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	n := 3 * maxResultsPerMessage
	l.handleProbeResults(manyProbeResults(n, lt.now()))

	stream := &chunkingStream{failAfter: 1}
	if err := l.activateSender(newStreamSender(stream)); err == nil {
		t.Fatal("a probe replay that hits a dead stream must fail the activation")
	}
	if l.checkRoute.sender != nil || l.probeRoute.sender != nil {
		t.Fatal("a failed activation must not install the sender")
	}
	left := l.probeBuffer.Drain()
	if len(left) != n-maxResultsPerMessage {
		t.Fatalf("probe ring holds %d, want the %d unreplayed", len(left), n-maxResultsPerMessage)
	}
	if left[0].Item != "i"+strconv.Itoa(maxResultsPerMessage) {
		t.Fatalf("probe ring starts at %q, want the first undelivered result", left[0].Item)
	}
}

func TestHandleProbeResultsBuffersOnlyTheUndeliveredRemainder(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	stream := &chunkingStream{failAfter: 1}
	setLive(l, newStreamSender(stream))
	n := 2 * maxResultsPerMessage
	l.handleProbeResults(manyProbeResults(n, lt.now()))
	if got := len(probeResultMessages(stream)); got != 1 {
		t.Fatalf("delivered %d messages before the stream died, want 1", got)
	}
	if left := l.probeBuffer.Drain(); len(left) != maxResultsPerMessage {
		t.Fatalf("buffered %d, want %d", len(left), maxResultsPerMessage)
	}
	if left := l.buffer.Drain(); len(left) != 0 {
		t.Fatalf("probe results leaked into the check ring: %d", len(left))
	}
}

func TestProbeResultsWithInvalidUTF8AreDroppedAndErrorsSanitised(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	stream := &chunkingStream{}
	setLive(l, newStreamSender(stream))
	bad := "\xff"
	res := manyProbeResults(3, lt.now())
	res[0].Label = &bad
	res[0].Value = nil
	res[1].Item = "x\xffy"
	res[2].Value = nil
	res[2].Err = "dial \xff failed"
	l.handleProbeResults(res)
	msgs := probeResultMessages(stream)
	if len(msgs) != 1 || len(msgs[0].GetResults()) != 1 {
		t.Fatalf("sent %v, want only the result whose error is sanitised", msgs)
	}
	if got := msgs[0].GetResults()[0].GetError(); got != "dial � failed" {
		t.Fatalf("error = %q, want it sanitised", got)
	}
}

func manyProbeResults(n int, at time.Time) []probes.Result {
	out := make([]probes.Result, n)
	for i := range out {
		out[i] = probes.Result{TargetHostID: probeTarget, CheckKey: "web", Item: "i" + strconv.Itoa(i),
			Metric: "tcp.up", Value: floatPtr(1), At: at}
	}
	return out
}

// TestProbeRingIsTheChecksWindow: the probe ring keeps the same 15
// minutes as the check ring.
func TestProbeRingIsTheChecksWindow(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()
	l.handleProbeResults(manyProbeResults(1, base))
	now = base.Add(bufferWindow + time.Second)
	l.handleProbeResults(manyProbeResults(1, now))
	if got := len(l.probeBuffer.Drain()); got != 1 {
		t.Fatalf("probe ring holds %d after the window passed, want 1", got)
	}
}

func (s *chunkingStream) sentMessages() []*agentpb.AgentMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*agentpb.AgentMessage(nil), s.sent...)
}

// TestProbeBufferStaysUnderItsCapDuringALongDisconnect: 200 slots at the
// shortest interval, five results a round, disconnected for the whole
// 15-minute window — 90 000 results, far over the cap. The ring keeps the
// newest results, never more than its cap's worth, and no round half.
func TestProbeBufferStaysUnderItsCapDuringALongDisconnect(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()

	const slots, perRound, interval = 200, 5, 10 * time.Second
	var last time.Time
	// Each slot's round has a timestamp of its own, as production dispatch
	// spreads slots over the interval, so the cap evicts round by round and
	// a cut inside a round would show.
	for tick := base; tick.Before(base.Add(bufferWindow)); tick = tick.Add(interval) {
		for s := range slots {
			now = tick.Add(time.Duration(s) * interval / slots)
			round := make([]probes.Result, perRound)
			for i := range round {
				round[i] = probes.Result{TargetHostID: probeTarget, CheckKey: "web" + strconv.Itoa(s),
					Metric: "http.m" + strconv.Itoa(i), Value: floatPtr(1), At: now}
			}
			l.handleProbeResults(round)
			last = now
		}
	}
	held := l.probeBuffer.Drain()
	cost := 0
	perRoundAt := map[string]int{}
	for _, r := range held {
		cost += probeResultCost(r)
		perRoundAt[r.CheckKey+r.At.String()]++
	}
	if cost > maxProbeBufferBytes {
		t.Fatalf("probe ring holds %d bytes, over its cap of %d", cost, maxProbeBufferBytes)
	}
	if total := slots * perRound * int(bufferWindow/interval); len(held) >= total || len(held) < total/10 {
		t.Fatalf("probe ring holds %d of %d results, want the cap to bite but keep a useful share", len(held), total)
	}
	if !held[len(held)-1].At.Equal(last) {
		t.Fatalf("newest held result is from %s, want the last round %s", held[len(held)-1].At, last)
	}
	for k, n := range perRoundAt {
		if n != perRound {
			t.Fatalf("round %s is held with %d of its %d results", k, n, perRound)
		}
	}
	if logs := lt.logOutput(); !strings.Contains(logs, "over_cap=") {
		t.Fatalf("the cap's drops were not logged as such:\n%s", logs)
	}
}

// TestProbeResultCostCountsTheVariableText: a result's cost grows with its
// error and label text, which a target's answer can make long.
func TestProbeResultCostCountsTheVariableText(t *testing.T) {
	short := probes.Result{Metric: "http.up", Err: "x"}
	long := short
	long.Err = strings.Repeat("x", 1000)
	label := "issuer"
	labelled := short
	labelled.Label = &label
	if probeResultCost(long)-probeResultCost(short) != 999 {
		t.Fatalf("cost of a 1000-byte error = %d, short = %d", probeResultCost(long), probeResultCost(short))
	}
	if probeResultCost(labelled) != probeResultCost(short)+len(label) {
		t.Fatal("a label's text is not counted")
	}
	if probeResultCost(short) < 120 {
		t.Fatalf("cost %d is below the result's own size", probeResultCost(short))
	}
}

// TestProbeOverflowWarningIsRateLimited: at its cap the probe ring evicts
// on almost every round, so the warning goes out at once and then at most
// once per probeEvictWarnEvery, each line carrying what was dropped since
// the previous one; a reconnect logs what was still pending.
func TestProbeOverflowWarningIsRateLimited(t *testing.T) {
	lt := newLoopTest(t)
	base := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	now := base
	lt.setNow(func() time.Time { return now })
	l := lt.newLoop()
	one := manyProbeResults(1, base)[0]
	l.probeBuffer = checks.NewCappedRing(bufferWindow, 10*probeResultCost(one), probeResultCost, l.now,
		func(r probes.Result) time.Time { return r.At })
	const msg = "probe result buffer overflowed"
	round := func() {
		now = now.Add(time.Second)
		l.handleProbeResults(manyProbeResults(1, now))
	}
	for range 10 { // fills the ring exactly
		round()
	}
	for range 30 { // each evicts one
		round()
	}
	logs := lt.logOutput()
	if n := strings.Count(logs, msg); n != 1 {
		t.Fatalf("overflow lines after 30 evicting rounds in 30 s = %d, want 1:\n%s", n, logs)
	}
	for range 31 { // the minute since the first line passes on the last of these
		round()
	}
	logs = lt.logOutput()
	if n := strings.Count(logs, msg); n != 2 {
		t.Fatalf("overflow lines after a minute = %d, want 2:\n%s", n, logs)
	}
	if !strings.Contains(logs, "over_cap=60 ") {
		t.Fatalf("the second line does not carry the drops since the first:\n%s", logs)
	}
	round()
	round()
	if err := l.activateSender(newStreamSender(&chunkingStream{})); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lt.logOutput(), "probe results dropped while disconnected") ||
		!strings.Contains(lt.logOutput(), "over_cap=2 ") {
		t.Fatalf("the reconnect did not log the drops still pending:\n%s", lt.logOutput())
	}
}
