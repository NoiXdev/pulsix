package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/enrolltoken"
)

type noEntropy struct{}

func (noEntropy) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// TestServiceRefusesWhatItCannotDo: a token cannot be minted without
// entropy and nothing is stored; a claim needs a provisioner; a renewal
// names the serial it renews from; an empty serial authenticates nobody.
func TestServiceRefusesWhatItCannotDo(t *testing.T) {
	_, store, _, org, zone := newAgentWorld(t, "agent-svc-refusals")
	scoped := db.WithOrgScope(context.Background(), org)

	noRand := agents.NewService(store, agents.WithCA(pinnedCA{}), agents.WithRand(noEntropy{}))
	if _, err := noRand.CreateToken(scoped, org, agents.TokenInput{ZoneID: zone, MaxUses: 1, ExpiresAt: time.Now().Add(time.Hour)}); err == nil ||
		!strings.HasPrefix(err.Error(), "draw enrollment secret: ") {
		t.Fatalf("token without entropy = %v", err)
	}
	if toks, err := store.ListTokens(scoped, org, time.Now()); err != nil || len(toks) != 0 {
		t.Fatalf("tokens = %+v, %v; want none", toks, err)
	}

	bare := agents.NewService(store)
	if _, err := bare.ClaimToken(scoped, org, enrolltoken.Token{ID: uuid.New()}, "web-1"); err == nil || !strings.Contains(err.Error(), "WithProvisioner") {
		t.Fatalf("claim without a provisioner = %v", err)
	}
	if err := bare.Renew(scoped, agents.Registration{OrgID: org, HostID: uuid.New(), AgentName: "a", Serial: "s"}, ""); !errors.Is(err, agents.ErrInvalidInput) {
		t.Fatalf("renew without the old serial = %v", err)
	}
	if _, err := bare.GetBySerial(context.Background(), ""); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("empty serial = %v", err)
	}
}
