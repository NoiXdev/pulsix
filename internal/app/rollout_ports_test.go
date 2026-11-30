package app

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agentdist"
	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rollout"
)

type rolloutPin struct{}

func (rolloutPin) CAPin() [32]byte { return [32]byte{9} }

// TestRolloutClaimThroughTheRealStores runs a link's whole server side on
// the database: pairing, exchange, the agent registry's claim handing the
// token to the link, and a second claim of the same token refused
// (backlog 3.137b).
func TestRolloutClaimThroughTheRealStores(t *testing.T) {
	bg := context.Background()
	d := testdb.Open(t)
	org, err := gen.New(d.Pool()).CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "app-rollout", Name: "Rollout"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := db.WithOrgScope(bg, org.ID)
	hostSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	zone, err := hostSvc.CreateZone(ctx, org.ID, "default", "Default")
	if err != nil {
		t.Fatal(err)
	}
	agentSvc := agents.NewService(agents.NewSQLStore(d), agents.WithProvisioner(NewAgentHostProvisioner(hostSvc)), agents.WithCA(rolloutPin{}))
	rolloutSvc := rollout.NewService(rollout.NewSQLStore(d), agentSvc, rolloutPin{}, NewRolloutHosts(hostSvc),
		rollout.Endpoint{BaseURL: "https://rollout.example", AgentAddress: "m.example:8444", Installers: true}, [32]byte{3})
	agentSvc.SetRollout(NewRolloutEnroller(rolloutSvc))

	link, err := rolloutSvc.CreateLink(ctx, org.ID, rollout.LinkInput{Name: "staff", DisplayName: "Rollout AG", ZoneID: zone.ID,
		MaxDevices: 2, ExpiresAt: time.Now().Add(time.Hour), NeedsApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(name string) (agents.ClaimResult, error) {
		t.Helper()
		c, err := rolloutSvc.StartPairing(bg, rolloutSvc.LinkToken(link.ID))
		if err != nil {
			t.Fatal(err)
		}
		ex, _, _, err := rolloutSvc.Exchange(bg, c.Code)
		if err != nil {
			t.Fatal(err)
		}
		tok, err := enrolltoken.ParseAgent(ex.EnrollmentToken)
		if err != nil {
			t.Fatal(err)
		}
		if tok.CAPin != (rolloutPin{}).CAPin() {
			t.Fatalf("token pin %x", tok.CAPin)
		}
		orgID, err := agentSvc.EnrollmentOrg(bg, tok.ID)
		if err != nil || orgID != org.ID {
			t.Fatalf("enrollment org = %v, %v", orgID, err)
		}
		res, err := agentSvc.ClaimToken(bg, orgID, tok, name)
		if err == nil {
			if _, again := agentSvc.ClaimToken(bg, orgID, tok, name); !errors.Is(again, agents.ErrTokenInvalid) {
				t.Fatalf("second claim of one token = %v", again)
			}
		}
		return res, err
	}
	res, err := claim("Johns MacBook")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hostSvc.GetHost(ctx, org.ID, res.HostID)
	if err != nil || h.Name != "johns-macbook" || h.Kind != hosts.KindClient || h.Monitored || res.Rollout == nil || !res.Rollout.Waiting {
		t.Fatalf("claimed %+v host %+v, %v", res, h, err)
	}
	if res, err := claim("Johns MacBook"); err != nil || res.Name != "johns-macbook-2" {
		t.Fatalf("second device = %+v, %v", res, err)
	}
	// The link is full now: its page refuses, so no third code exists.
	if _, err := rolloutSvc.StartPairing(bg, rolloutSvc.LinkToken(link.ID)); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("pairing on a full link = %v", err)
	}
	// The Agents page's token list never shows a link's tokens.
	toks, err := agentSvc.ListTokens(ctx, org.ID)
	if err != nil || len(toks) != 0 {
		t.Fatalf("listed tokens = %+v, %v", toks, err)
	}
}

// TestRolloutHandlersOnePublicDoor: with a listener of their own the
// rollout routes are served there only (fix round 1, finding 9).
func TestRolloutHandlersOnePublicDoor(t *testing.T) {
	h := http.NotFoundHandler()
	if main, sep := rolloutHandlers("", h); main == nil || sep != nil {
		t.Fatalf("without a listener: main %v separate %v", main, sep)
	}
	if main, sep := rolloutHandlers(":8445", h); main != nil || sep == nil {
		t.Fatalf("with a listener: main %v separate %v", main, sep)
	}
}

// TestRolloutInstallers: the embedded package is offered for macOS only,
// and a build without one offers nothing (backlog 3.137c).
func TestRolloutInstallers(t *testing.T) {
	if NewRolloutInstallers(nil) != nil {
		t.Fatal("a build without a package offers an installer")
	}
	p := NewRolloutInstallers(fstest.MapFS{agentdist.MacPackage: {Data: []byte("PKG")}})
	inst, ok := p.Installer("darwin", "universal")
	if !ok || inst.Name != agentdist.MacPackage {
		t.Fatalf("mac = %+v, %v", inst, ok)
	}
	f, err := inst.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for _, sys := range [][2]string{{"darwin", "arm64"}, {"windows", "amd64"}, {"linux", "amd64"}} {
		if _, ok := p.Installer(sys[0], sys[1]); ok {
			t.Fatalf("%v offered", sys)
		}
	}
}
