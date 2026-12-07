package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestAgentTokenBindingAndRefusals: a token bound to an existing host
// names it, a token without a lifetime lasts the default hour, and a zone
// or host the organization does not have is a 404 that mints nothing.
func TestAgentTokenBindingAndRefusals(t *testing.T) {
	f := newAgentFixture(t, "agent-token-paths")
	var created struct {
		Item struct {
			ID        string    `json:"id"`
			HostID    string    `json:"host_id"`
			ExpiresAt time.Time `json:"expires_at"`
		} `json:"token_record"`
	}
	start := time.Now()
	resp := postJSON(t, f.operator, f.base+"/agents/tokens", map[string]any{
		"zone_id": f.zone.String(), "host_id": f.host.ID.String(), "max_uses": 1,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bound token: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, resp, &created)
	if created.Item.HostID != f.host.ID.String() {
		t.Fatalf("token bound to %q, want %s", created.Item.HostID, f.host.ID)
	}
	if d := created.Item.ExpiresAt.Sub(start); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("default lifetime %v, want an hour", d)
	}

	for name, body := range map[string]map[string]any{
		"unknown zone": {"zone_id": uuid.NewString(), "max_uses": 1},
		"unknown host": {"zone_id": f.zone.String(), "host_id": uuid.NewString(), "max_uses": 1},
	} {
		if resp := postJSON(t, f.operator, f.base+"/agents/tokens", body); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d %s, want 404", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}

	var list struct {
		Tokens []struct {
			ID string `json:"id"`
		} `json:"tokens"`
	}
	decodeInto(t, requestJSON(t, f.operator, http.MethodGet, f.base+"/agents/tokens", nil), &list)
	if len(list.Tokens) != 1 || list.Tokens[0].ID != created.Item.ID {
		t.Fatalf("tokens after the refusals = %+v, want only the bound one", list.Tokens)
	}
}
