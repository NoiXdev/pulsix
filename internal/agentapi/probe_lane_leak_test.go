package agentapi

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// laneWorkers counts the running probe lane goroutines.
func laneWorkers() int {
	buf := make([]byte, 1<<22)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "(*probeLane).run")
}

// awaitNoLaneWorker polls until no lane goroutine runs, failing after
// recvTimeout: a hang guard, not a pacing clock.
func awaitNoLaneWorker(t *testing.T, what string) {
	t.Helper()
	deadline := time.Now().Add(recvTimeout)
	for laneWorkers() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d probe lane goroutines still run after %s (review B1)", laneWorkers(), what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestACancelledStreamLeavesNoLaneWorker (review B1): a stream that ends by
// its agent cancelling it — not by a clean half-close — after a probe
// batch leaves no probe lane goroutine behind.
func TestACancelledStreamLeavesNoLaneWorker(t *testing.T) {
	h := newHarnessWithProbes(t)
	resp, client := enrollAnAgent(t, h, "probe-cancel")
	agentHost := uuid.MustParse(resp.GetHostId())
	h.probes.setAssignments(agentHost, httpSlot(agentHost, targetA))
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := (*client).AgentStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sendAndAck(t, stream, fullProbeBatch(h.clock(), 1))
	if laneWorkers() == 0 {
		t.Fatal("no lane goroutine ran; the test does not cover the lane")
	}
	cancel()
	awaitNoLaneWorker(t, "the agent cancelled its stream")
}

// TestAFailedReceiveLeavesNoLaneWorker (review B1): a receive loop that
// ends on a transport error, its context still live, stops its lane too.
func TestAFailedReceiveLeavesNoLaneWorker(t *testing.T) {
	h := newHarnessWithProbes(t)
	agent := testIdentity()
	h.probes.setAssignments(agent.HostID, httpSlot(agent.HostID, targetA))
	gone := status.Error(codes.Unavailable, "transport gone")
	batch := fullProbeBatch(h.clock(), 1)
	stream := &scriptedAgentStream{ctx: t.Context(), recv: []func() (*agentpb.AgentMessage, error){
		func() (*agentpb.AgentMessage, error) { return batch, nil },
		func() (*agentpb.AgentMessage, error) { return nil, gone },
	}}
	err := h.svc.receiveMessages(t.Context(), agent, stream, &trackedStream{revoked: make(chan struct{})})
	if !errors.Is(err, gone) {
		t.Fatalf("receive = %v, want the transport error", err)
	}
	awaitNoLaneWorker(t, "the receive loop failed")
}
