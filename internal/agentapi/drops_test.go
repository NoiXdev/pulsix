package agentapi

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// TestDropsInputOf: the heartbeat's result drops (backlog 3.27) reach the
// agents service as sent; an older agent's heartbeat (no report) is no
// report, never zero, and an unset or invalid timestamp is a zero time,
// which the service treats as not sent.
func TestDropsInputOf(t *testing.T) {
	since := time.Date(2026, 11, 28, 8, 0, 0, 5, time.UTC)
	if got := dropsInputOf(nil); got != nil {
		t.Fatalf("no report = %+v, want nil", got)
	}
	got := dropsInputOf(&agentpb.ResultDrops{Since: timestamppb.New(since), CheckResults: 9, ProbeResults: 2,
		LastCheckLoss: &agentpb.ResultLoss{Count: 9, Oldest: timestamppb.New(since.Add(time.Hour)), Newest: timestamppb.New(since.Add(2 * time.Hour))}})
	if got == nil || !got.Since.Equal(since) || got.CheckResults != 9 || got.ProbeResults != 2 || got.LastCheckLoss == nil ||
		got.LastCheckLoss.Count != 9 || !got.LastCheckLoss.Oldest.Equal(since.Add(time.Hour)) || !got.LastCheckLoss.Newest.Equal(since.Add(2*time.Hour)) {
		t.Fatalf("report = %+v", got)
	}
	got = dropsInputOf(&agentpb.ResultDrops{CheckResults: 1, LastCheckLoss: &agentpb.ResultLoss{Count: 1, Oldest: &timestamppb.Timestamp{Nanos: -1}}})
	if got == nil || !got.Since.IsZero() || !got.LastCheckLoss.Oldest.IsZero() || !got.LastCheckLoss.Newest.IsZero() {
		t.Fatalf("unset and invalid timestamps = %+v, want zero times", got)
	}
}

// TestHeartbeatStoresResultDrops: a heartbeat's result drops are stored
// with the rest of it; an older agent's heartbeat stores no totals.
func TestHeartbeatStoresResultDrops(t *testing.T) {
	h := newHarness(t)
	resp, client := enrollAnAgent(t, h, "drops-1")
	hostID := uuid.MustParse(resp.GetHostId())
	stream, err := (*client).AgentStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stored := func() agents.Agent {
		t.Helper()
		h.store.mu.Lock()
		defer h.store.mu.Unlock()
		for _, a := range h.store.agentsR {
			if a.HostID == hostID {
				return a
			}
		}
		t.Fatal("no agent row")
		return agents.Agent{}
	}
	since := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	sendAndAck(t, stream, &agentpb.AgentMessage{Body: &agentpb.AgentMessage_Heartbeat{Heartbeat: &agentpb.Heartbeat{
		Version: "v1", ResultDrops: &agentpb.ResultDrops{Since: timestamppb.New(since), CheckResults: 4,
			LastCheckLoss: &agentpb.ResultLoss{Count: 4, Oldest: timestamppb.New(since), Newest: timestamppb.New(since)}},
	}}})
	if a := stored(); a.Drops == nil || a.Drops.CheckResults != 4 || a.LastCheckLoss == nil || a.LastCheckLoss.Count != 4 {
		t.Fatalf("stored %+v, %+v", a.Drops, a.LastCheckLoss)
	}
	sendAndAck(t, stream, heartbeat("v1", ""))
	if a := stored(); a.Drops != nil || a.LastCheckLoss == nil {
		t.Fatalf("an older agent's heartbeat stored %+v, %+v; want no totals and the loss kept", a.Drops, a.LastCheckLoss)
	}
}
