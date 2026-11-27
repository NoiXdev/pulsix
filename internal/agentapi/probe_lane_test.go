// The probe lane (backlog 3.136): probe results are paced and stored beside
// the receive loop, so a probe batch waiting for its ingest budget does not
// hold up the check results and heartbeats behind it on the stream.
package agentapi

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// heldSleeps replaces the harness's pacing with waits the test releases one
// at a time. entered receives once per wait that began; each value sent on
// release ends one wait, which then moves the clock by its duration like
// the default sleep. A wait also ends with its context.
type heldSleeps struct {
	entered chan time.Duration
	release chan struct{}
}

func holdSleeps(h *harness) *heldSleeps {
	hs := &heldSleeps{entered: make(chan time.Duration, 64), release: make(chan struct{}, 64)}
	h.mu.Lock()
	h.sleepHook = func(ctx context.Context, d time.Duration) error {
		hs.entered <- d
		select {
		case <-hs.release:
		case <-ctx.Done():
			return ctx.Err()
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.slept += d
		h.now = h.now.Add(d)
		return nil
	}
	h.mu.Unlock()
	return hs
}

// awaitWait waits for a paced wait to begin, failing after recvTimeout.
func (hs *heldSleeps) awaitWait(t *testing.T) {
	t.Helper()
	select {
	case <-hs.entered:
	case <-time.After(recvTimeout):
		t.Fatal("the over-budget probe batch was not paced")
	}
}

// waitedYet reports whether a paced wait has begun, without waiting.
func (hs *heldSleeps) waitedYet() bool {
	select {
	case <-hs.entered:
		return true
	default:
		return false
	}
}

// fullProbeBatch is one ProbeResults message at the batch bound, every
// result carrying marker as its value.
func fullProbeBatch(at time.Time, marker float64) *agentpb.AgentMessage {
	rs := make([]*agentpb.ProbeResult, checks.MaxObservationsPerBatch)
	for i := range rs {
		rs[i] = probeValue(targetA, "web", "", "http.up", at, marker)
	}
	return probeResultsMsg(rs...)
}

// probeBurst is how many full probe batches the burst admits unpaced.
const probeBurst = ingestBurst / checks.MaxObservationsPerBatch

// awaitCondition polls cond until it holds, failing after recvTimeout — a
// hang guard, not a pacing clock.
func awaitCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(recvTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestCheckResultsAndHeartbeatsPassAPacedProbeBatch (3.136, steady debt): a
// probe batch over its spent budget waits for the refill, and a check
// results batch and a heartbeat sent after it are stored and acknowledged
// while it waits. The probe batch is stored and acknowledged once its wait
// ends.
func TestCheckResultsAndHeartbeatsPassAPacedProbeBatch(t *testing.T) {
	h, agentHost, stream := probeAgent(t)
	h.probes.setAssignments(agentHost, httpSlot(agentHost, targetA))
	h.checks.knownHosts = map[uuid.UUID]bool{agentHost: true}
	for i := range probeBurst {
		sendAndAck(t, stream, fullProbeBatch(h.clock(), float64(i)))
	}
	hs := holdSleeps(h)
	if err := stream.Send(fullProbeBatch(h.clock(), probeBurst)); err != nil {
		t.Fatal(err)
	}
	hs.awaitWait(t)

	sendResultsBatch(t, stream, 10, h.clock())
	sendAndAck(t, stream, probeHeartbeat(true, ""))
	if got := len(h.checks.observations()); got != 10 {
		t.Fatalf("stored %d check observations behind the paced probe batch, want 10", got)
	}
	if got := len(h.probes.vantageCalls()); got != probeBurst {
		t.Fatalf("stored %d probe batches, want %d: the paced one is still waiting", got, probeBurst)
	}

	hs.release <- struct{}{}
	if msg, err := recvWithin(t, stream, recvTimeout); err != nil || !msg.GetAck() {
		t.Fatalf("paced probe batch ack = %+v, %v", msg, err)
	}
	if got := len(h.probes.vantageCalls()); got != probeBurst+1 {
		t.Fatalf("stored %d probe batches after the wait, want %d", got, probeBurst+1)
	}
}

// TestAProbeReplayBeyondTheBurstLeavesCheckResultsUnheld (3.136, replay): a
// reconnect replays a probe ring far beyond the burst, as a current agent
// sends it — at most two messages unacknowledged — with live check results
// in between. Every check batch is stored while the probe batch before it
// is still waiting for its budget, and the whole replay is stored, in
// order.
func TestAProbeReplayBeyondTheBurstLeavesCheckResultsUnheld(t *testing.T) {
	h, agentHost, stream := probeAgent(t)
	h.probes.setAssignments(agentHost, httpSlot(agentHost, targetA))
	h.checks.knownHosts = map[uuid.UUID]bool{agentHost: true}
	hs := holdSleeps(h)
	const replay, checkBatch = 3 * probeBurst, 10
	paced := 0
	for i := range replay {
		if err := stream.Send(fullProbeBatch(h.clock(), float64(i))); err != nil {
			t.Fatal(err)
		}
		if err := stream.Send(resultsBatch(checkBatch, h.clock())); err != nil {
			t.Fatal(err)
		}
		awaitCondition(t, "the check batch behind the probe batch", func() bool {
			return len(h.checks.observations()) == (i+1)*checkBatch
		})
		// The probe batch is either stored already (within the burst) or
		// waiting for its budget; never stored after the check batch
		// because it held the stream.
		awaitCondition(t, "the probe batch to be stored or paced", func() bool {
			return len(h.probes.vantageCalls()) == i+1 || hs.waitedYet()
		})
		if len(h.probes.vantageCalls()) == i {
			paced++
			hs.release <- struct{}{}
		}
		for range 2 {
			if msg, err := recvWithin(t, stream, recvTimeout); err != nil || !msg.GetAck() {
				t.Fatalf("ack = %+v, %v", msg, err)
			}
		}
	}
	if paced < replay-probeBurst-2 {
		t.Fatalf("%d of %d probe batches were paced, want every one beyond the burst", paced, replay)
	}
	calls := h.probes.vantageCalls()
	if len(calls) != replay {
		t.Fatalf("stored %d probe batches, want the whole replay of %d", len(calls), replay)
	}
	for i, c := range calls {
		if got := *c.obs[0].Value; got != float64(i) {
			t.Fatalf("probe batch %d stored as %v: out of order", i, got)
		}
	}
}

// TestProbeBatchesAreStoredInTheOrderSent: paced or not, probe batches are
// stored in the order the agent sent them — a probe's current reading is
// replaced by whichever batch is stored last.
func TestProbeBatchesAreStoredInTheOrderSent(t *testing.T) {
	h, agentHost, stream := probeAgent(t)
	h.probes.setAssignments(agentHost, httpSlot(agentHost, targetA))
	const n = probeBurst + 4
	for i := range n {
		if err := stream.Send(fullProbeBatch(h.clock(), float64(i))); err != nil {
			t.Fatal(err)
		}
	}
	for range n {
		if msg, err := recvWithin(t, stream, recvTimeout); err != nil || !msg.GetAck() {
			t.Fatalf("ack = %+v, %v", msg, err)
		}
	}
	calls := h.probes.vantageCalls()
	if len(calls) != n {
		t.Fatalf("stored %d probe batches, want %d", len(calls), n)
	}
	for i, c := range calls {
		if got := *c.obs[0].Value; got != float64(i) {
			t.Fatalf("probe batch %d stored as %v: out of order", i, got)
		}
	}
	if h.sleptTotal() == 0 {
		t.Fatal("no batch was paced; the test does not cover the lane's wait")
	}
}

// TestProbeBatchesQueuedAtTheStreamEndAreStored: an agent that closes its
// side while probe batches are still waiting for their budget gets them
// stored before the stream ends, as the inline receive loop did.
func TestProbeBatchesQueuedAtTheStreamEndAreStored(t *testing.T) {
	h := newHarnessWithProbes(t)
	agent := testIdentity()
	h.probes.setAssignments(agent.HostID, httpSlot(agent.HostID, targetA))
	eof := make(chan struct{})
	h.mu.Lock()
	h.sleepHook = func(ctx context.Context, d time.Duration) error {
		// The wait outlasts the agent's half-close; a receive loop that
		// waits here itself never reads it, which fails instead of
		// hanging.
		select {
		case <-eof:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(recvTimeout):
			return errors.New("the stream's end was not read while a probe batch waited")
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.now = h.now.Add(d)
		return nil
	}
	h.mu.Unlock()
	const n = probeBurst + 2
	var recv []func() (*agentpb.AgentMessage, error)
	for i := range n {
		msg := fullProbeBatch(h.clock(), float64(i))
		recv = append(recv, func() (*agentpb.AgentMessage, error) { return msg, nil })
	}
	recv = append(recv, func() (*agentpb.AgentMessage, error) {
		close(eof)
		return nil, io.EOF
	})
	stream := &scriptedAgentStream{ctx: t.Context(), recv: recv}
	if err := h.svc.receiveMessages(t.Context(), agent, stream, &trackedStream{revoked: make(chan struct{})}); err != nil {
		t.Fatalf("receive = %v, want a clean end", err)
	}
	if got := len(h.probes.vantageCalls()); got != n {
		t.Fatalf("stored %d probe batches by the stream's end, want all %d", got, n)
	}
}

// TestRevokingDuringAPacedProbeBatchStoresNothing: a revocation while a
// probe batch waits for its budget ends the stream, and the batch is not
// stored.
func TestRevokingDuringAPacedProbeBatchStoresNothing(t *testing.T) {
	h, agentHost, stream := probeAgent(t)
	h.probes.setAssignments(agentHost, httpSlot(agentHost, targetA))
	for i := range probeBurst {
		sendAndAck(t, stream, fullProbeBatch(h.clock(), float64(i)))
	}
	var once sync.Once
	entered := make(chan struct{})
	h.mu.Lock()
	h.sleepHook = func(ctx context.Context, _ time.Duration) error {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return ctx.Err()
	}
	h.mu.Unlock()
	if err := stream.Send(fullProbeBatch(h.clock(), probeBurst)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(recvTimeout):
		t.Fatal("the over-budget probe batch was not paced")
	}
	if n := h.svc.Streams().CloseHost(agentHost); n != 1 {
		t.Fatalf("closed %d streams, want 1", n)
	}
	if _, err := recvWithin(t, stream, recvTimeout); err == nil {
		t.Fatal("the revoked stream did not end")
	}
	if got := len(h.probes.vantageCalls()); got != probeBurst {
		t.Fatalf("stored %d probe batches, want %d: the paced one was revoked", got, probeBurst)
	}
}
