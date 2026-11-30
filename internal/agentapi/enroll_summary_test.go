package agentapi

import (
	"net/netip"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
)

func TestEnrollSummaryNamesTheRolloutLink(t *testing.T) {
	host := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	ip := netip.MustParseAddr("192.0.2.7")
	plain := enrollSummary("web-1", agents.ClaimResult{HostID: host}, ip)
	if plain != "agent web-1 enrolled on host "+host.String()+" from 192.0.2.7" {
		t.Fatalf("plain = %q", plain)
	}
	waiting := enrollSummary("mac", agents.ClaimResult{HostID: host, Rollout: &agents.RolloutDevice{LinkName: "staff", Waiting: true}}, ip)
	if waiting != "agent mac enrolled on host "+host.String()+" through rollout link staff (waiting for approval) from 192.0.2.7" {
		t.Fatalf("waiting = %q", waiting)
	}
}
