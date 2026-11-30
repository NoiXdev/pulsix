package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/enrolltoken"
)

// fakeEnroller is a rollout link that takes devices until refuse is set.
type fakeEnroller struct {
	refuse    error
	presented string
	linkID    uuid.UUID
	host      uuid.UUID
}

func (f *fakeEnroller) EnrolDevice(_ context.Context, _, linkID uuid.UUID, presented string) (uuid.UUID, string, agents.RolloutDevice, error) {
	if f.refuse != nil {
		return uuid.Nil, "", agents.RolloutDevice{}, f.refuse
	}
	f.presented, f.linkID, f.host = presented, linkID, uuid.Must(uuid.NewV7())
	return f.host, "johns-mac", agents.RolloutDevice{LinkID: linkID, LinkName: "staff", Waiting: true}, nil
}

// TestClaimTokenHandsALinkTokenToRollout: a token a pairing exchange
// minted is single-use, bound to its link, and its claim lets the link
// create the device instead of the provisioner (backlog 3.137b).
func TestClaimTokenHandsALinkTokenToRollout(t *testing.T) {
	svc, st, p, now := newService(t)
	org, zone, link := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	printed, err := svc.MintRolloutToken(ctx, org, link, zone, now.Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := enrolltoken.ParseAgent(printed)
	if err != nil {
		t.Fatalf("ParseAgent(%q): %v", printed, err)
	}
	stored := st.tokens[tok.ID]
	if stored.RolloutLinkID == nil || *stored.RolloutLinkID != link || stored.MaxUses != 1 || stored.HostID != nil || stored.NameHint != "" {
		t.Fatalf("stored token = %+v", stored)
	}

	// Without the rollout wiring the token enrols nothing.
	if _, err := svc.ClaimToken(ctx, org, tok, "Johns Mac"); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Fatalf("unwired claim = %v, want ErrTokenInvalid", err)
	}

	en := &fakeEnroller{}
	svc.SetRollout(en)
	res, err := svc.ClaimToken(ctx, org, tok, "Johns Mac")
	if err != nil {
		t.Fatal(err)
	}
	if res.HostID != en.host || !res.Created || res.Name != "johns-mac" || res.Rollout == nil || !res.Rollout.Waiting ||
		en.presented != "Johns Mac" || en.linkID != link {
		t.Fatalf("claim = %+v (enroller %+v)", res, en)
	}
	if len(p.ids) != 0 {
		t.Fatalf("the provisioner created %v for a link's token", p.ids)
	}
}

func TestClaimTokenPassesTheLinksRefusal(t *testing.T) {
	svc, _, _, now := newService(t)
	org, zone, link := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	printed, err := svc.MintRolloutToken(ctx, org, link, zone, now.Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := enrolltoken.ParseAgent(printed)
	svc.SetRollout(&fakeEnroller{refuse: agents.ErrTokenInvalid})
	if _, err := svc.ClaimToken(ctx, org, tok, "mac"); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Fatalf("claim = %v, want ErrTokenInvalid", err)
	}
}
