package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestClaimFollowsTheManagerClock: an enrolment token's expiry is written
// from the manager's clock, so the claim's single-use guard judges it on
// that clock too, never the database's now() (backlog 2.165). A manager
// whose clock is behind the database's claims a token its own clock still
// calls live; one ahead refuses a token its own clock calls expired.
func TestClaimFollowsTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skew  time.Duration
		after time.Duration // the claim's time after the token's creation
		want  error
	}{
		{"manager behind, live on its clock", -2 * time.Hour, 59 * time.Minute, nil},
		{"manager ahead, expired on its clock", 2 * time.Hour, time.Hour, agents.ErrTokenInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store, d, org, zone := newAgentWorld(t, "agent-claim-clock")
			now := time.Now().Add(tc.skew)
			svc := agents.NewService(store, agents.WithCA(pinnedCA{}), agents.WithClock(func() time.Time { return now }),
				agents.WithProvisioner(hostServiceProvisioner{svc: hosts.NewService(hosts.NewSQLStore(d), time.Now)}))
			tok, err := svc.CreateToken(db.WithOrgScope(ctx, org), org, agents.TokenInput{ZoneID: zone, NameHint: "web-1", MaxUses: 1, ExpiresAt: now.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			now = now.Add(tc.after)
			if _, err := svc.ClaimToken(ctx, org, tok, "web-1"); !errors.Is(err, tc.want) {
				t.Fatalf("claim = %v, want %v", err, tc.want)
			}
		})
	}
}
