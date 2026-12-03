package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rollout"
)

// TestRolloutHostsAdapter: a link's device becomes an unmanaged client
// host with the link's tags; its name taken is the links' own
// ErrNameTaken; switching it to monitored and deleting it go through the
// hosts service.
func TestRolloutHostsAdapter(t *testing.T) {
	bg := context.Background()
	d := testdb.Open(t)
	org, err := gen.New(d.Pool()).CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "app-rollout-hosts", Name: "Rollout hosts"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := db.WithOrgScope(bg, org.ID)
	hostSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	zone, err := hostSvc.CreateZone(ctx, org.ID, "default", "Default")
	if err != nil {
		t.Fatal(err)
	}
	port := NewRolloutHosts(hostSvc)

	id, err := port.CreateDeviceHost(ctx, org.ID, zone.ID, "laptop-1", []rollout.Tag{{Key: "team", Value: "sales"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hostSvc.GetHost(ctx, org.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "laptop-1" || h.Kind != hosts.KindClient || h.Monitored {
		t.Fatalf("device host = %+v", h)
	}
	tags, err := hostSvc.ListTags(ctx, org.ID, id)
	if err != nil || len(tags) != 1 || tags[0].Key != "team" || tags[0].Value != "sales" || tags[0].Source != hosts.TagSourceManual {
		t.Fatalf("device host tags = %+v, %v; want the link's manual tag", tags, err)
	}
	if _, err := port.CreateDeviceHost(ctx, org.ID, zone.ID, "laptop-1", nil, false); !errors.Is(err, rollout.ErrNameTaken) {
		t.Fatalf("a second device of that name: %v, want rollout.ErrNameTaken", err)
	}
	if _, err := port.CreateDeviceHost(endedContext(ctx), org.ID, zone.ID, "laptop-2", nil, false); err == nil || errors.Is(err, rollout.ErrNameTaken) {
		t.Fatalf("creating on an ended context: %v, want the hosts service's error", err)
	}

	if err := port.SetMonitored(ctx, org.ID, id); err != nil {
		t.Fatal(err)
	}
	if h, err = hostSvc.GetHost(ctx, org.ID, id); err != nil || !h.Monitored {
		t.Fatalf("after SetMonitored: %+v, %v", h, err)
	}
	if err := port.DeleteHost(ctx, org.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := hostSvc.GetHost(ctx, org.ID, id); !errors.Is(err, hosts.ErrNotFound) {
		t.Fatalf("after DeleteHost: %v, want not found", err)
	}
}

// TestRolloutEnrollerMapsRefusals: an unknown link is the claim's
// ErrTokenInvalid; any other failure is handed back unchanged.
func TestRolloutEnrollerMapsRefusals(t *testing.T) {
	bg := context.Background()
	d := testdb.Open(t)
	org, err := gen.New(d.Pool()).CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "app-rollout-enrol", Name: "Rollout enrol"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := db.WithOrgScope(bg, org.ID)
	hostSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	agentSvc := agents.NewService(agents.NewSQLStore(d), agents.WithCA(rolloutPin{}))
	rolloutSvc := rollout.NewService(rollout.NewSQLStore(d), agentSvc, rolloutPin{}, NewRolloutHosts(hostSvc),
		rollout.Endpoint{BaseURL: "https://rollout.example", AgentAddress: "m.example:8444"}, [32]byte{3})
	enroller := NewRolloutEnroller(rolloutSvc)

	if _, _, _, err := enroller.EnrolDevice(ctx, org.ID, uuid.New(), "laptop"); !errors.Is(err, agents.ErrTokenInvalid) {
		t.Fatalf("an unknown link: %v, want agents.ErrTokenInvalid", err)
	}
	_, _, _, err = enroller.EnrolDevice(endedContext(ctx), org.ID, uuid.New(), "laptop")
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "lock the link: ") {
		t.Fatalf("on an ended context: %v, want the link lock's error", err)
	}
}

type failingAuditStore struct {
	stubAuditStore
	err error
}

func (f *failingAuditStore) Insert(context.Context, audit.Event) error { return f.err }

// TestRolloutAuditorRecordsThePairing: the exchange is recorded as the
// system event rollout.pair naming the link and the address; a failing
// audit write is logged and the exchange stands.
func TestRolloutAuditorRecordsThePairing(t *testing.T) {
	org, link := uuid.New(), uuid.New()
	from := netip.MustParseAddr("192.0.2.7")

	store := &stubAuditStore{}
	NewRolloutAuditor(audit.NewRecorder(store, time.Now)).RecordPairing(context.Background(), org, link, from)
	if len(store.events) != 1 {
		t.Fatalf("events = %+v, want one", store.events)
	}
	e := store.events[0]
	if e.Action != "rollout.pair" || e.OrgID == nil || *e.OrgID != org || e.ObjectType != "rollout_link" || e.ObjectID != link.String() || !strings.Contains(e.Summary, "192.0.2.7") {
		t.Fatalf("event = %+v", e)
	}

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	NewRolloutAuditor(audit.NewRecorder(&failingAuditStore{err: errors.New("disk full")}, time.Now)).RecordPairing(context.Background(), org, link, from)
	if !strings.Contains(logs.String(), "audit rollout pairing") || !strings.Contains(logs.String(), "disk full") {
		t.Fatalf("log = %q, want the failed audit write named", logs.String())
	}
}
