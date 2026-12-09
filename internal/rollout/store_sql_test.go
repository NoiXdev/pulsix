package rollout_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rollout"
)

var bg = context.Background()

type pin struct{}

func (pin) CAPin() [32]byte { return [32]byte{0xab} }

// hostsPort adapts hosts.Service the way internal/app does.
type hostsPort struct{ svc *hosts.Service }

func (p hostsPort) CreateDeviceHost(ctx context.Context, orgID, zoneID uuid.UUID, name string, tags []rollout.Tag, monitored bool) (uuid.UUID, error) {
	ht := make([]hosts.Tag, len(tags))
	for i, t := range tags {
		ht[i] = hosts.Tag{Key: t.Key, Value: t.Value, Source: hosts.TagSourceManual}
	}
	h, err := p.svc.CreateHost(ctx, orgID, hosts.HostInput{Name: name, ZoneID: zoneID, Kind: hosts.KindClient, Monitored: monitored, Tags: &ht})
	if errors.Is(err, hosts.ErrNameTaken) {
		return uuid.Nil, rollout.ErrNameTaken
	}
	return h.ID, err
}

func (p hostsPort) SetMonitored(ctx context.Context, orgID, hostID uuid.UUID) error {
	on := true
	_, err := p.svc.SetCapabilities(ctx, orgID, hostID, nil, &on)
	return err
}

func (p hostsPort) DeleteHost(ctx context.Context, orgID, hostID uuid.UUID) error {
	return p.svc.DeleteHost(ctx, orgID, hostID)
}

// minter records an enrolment row bound to the link, as agents does.
type minter struct{ d *db.DB }

func (m minter) MintRolloutToken(ctx context.Context, orgID, linkID, zoneID uuid.UUID, expiresAt time.Time) (string, error) {
	id := uuid.Must(uuid.NewV7())
	_, err := gen.New(m.d).CreateAgentEnrollment(ctx, gen.CreateAgentEnrollmentParams{
		ID: id, OrgID: orgID, ZoneID: zoneID, SecretHash: []byte{1}, MaxUses: 1, ExpiresAt: expiresAt,
		RolloutLinkID: db.NullUUIDUnlessNil(linkID),
	})
	return "pxa1." + id.String(), err
}

type cutter struct {
	mu  sync.Mutex
	cut []uuid.UUID
}

func (c *cutter) CloseHost(id uuid.UUID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cut = append(c.cut, id)
	return 1
}

type world struct {
	d          *db.DB
	q          *gen.Queries
	org, zone  uuid.UUID
	user       uuid.UUID
	ctx        context.Context
	svc        *rollout.Service
	hosts      *hosts.Service
	streams    *cutter
	setClockTo func(time.Time)
}

func newWorld(t *testing.T, slug string) *world {
	t.Helper()
	return newWorldOn(t, testdb.Open(t), slug)
}

// newWorldOn is newWorld on an open database, for several organizations on
// one (the failure sweep).
func newWorldOn(t *testing.T, d *db.DB, slug string) *world {
	t.Helper()
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: "Org " + slug})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{d: d, q: gen.New(d), org: org.ID, user: uuid.Must(uuid.NewV7()), ctx: db.WithOrgScope(bg, org.ID), streams: &cutter{}}
	if _, err := q.CreateUser(bg, gen.CreateUserParams{ID: w.user, Email: slug + "@example.test", DisplayName: "Alice"}); err != nil {
		t.Fatal(err)
	}
	w.hosts = hosts.NewService(hosts.NewSQLStore(d), time.Now)
	z, err := w.hosts.CreateZone(w.ctx, w.org, "default", "Default")
	if err != nil {
		t.Fatal(err)
	}
	w.zone = z.ID
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	w.setClockTo = func(t time.Time) {
		mu.Lock()
		defer mu.Unlock()
		now = t
	}
	w.svc = rollout.NewService(rollout.NewSQLStore(d), minter{d}, pin{}, hostsPort{w.hosts},
		rollout.Endpoint{BaseURL: "https://rollout.example", AgentAddress: "agents.example:8444", Installers: true}, [32]byte{7},
		rollout.WithClock(clock), rollout.WithStreams(w.streams))
	return w
}

func (w *world) link(t *testing.T, mutate ...func(*rollout.LinkInput)) rollout.Link {
	t.Helper()
	in := rollout.LinkInput{Name: "staff", DisplayName: "Example GmbH", ZoneID: w.zone, MaxDevices: 5,
		ExpiresAt: time.Now().Add(24 * time.Hour), NeedsApproval: true, CreatedBy: &w.user}
	for _, m := range mutate {
		m(&in)
	}
	l, err := w.svc.CreateLink(w.ctx, w.org, in)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// enrol runs EnrolDevice in a write transaction, as the claim does.
func (w *world) enrol(linkID uuid.UUID, name string) (rollout.Device, error) {
	var dev rollout.Device
	err := w.d.WithWriteTx(w.ctx, w.org, func(ctx context.Context) error {
		var err error
		dev, err = w.svc.EnrolDevice(ctx, w.org, linkID, name)
		return err
	})
	return dev, err
}

func TestSQLLinkLifecycle(t *testing.T) {
	w := newWorld(t, "links")
	l := w.link(t)
	if l.ZoneName != "Default" || l.DisplayName != "Example GmbH" || len(l.Tags) != 1 || l.Tags[0].Value != "staff" || l.DevicesEnrolled != 0 {
		t.Fatalf("created %+v", l)
	}
	list, err := w.svc.ListLinks(w.ctx, w.org)
	if err != nil || len(list) != 1 || list[0].ID != l.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got, changed, err := w.svc.RevokeLink(w.ctx, w.org, l.ID, &w.user)
	if err != nil || !changed || got.RevokedAt == nil || got.State(time.Now()) != "revoked" {
		t.Fatalf("revoke = %+v, %v, %v", got, changed, err)
	}
	if _, changed, err := w.svc.RevokeLink(w.ctx, w.org, l.ID, &w.user); err != nil || changed {
		t.Fatalf("second revoke = %v, %v", changed, err)
	}
	if _, _, err := w.svc.RevokeLink(w.ctx, w.org, uuid.Must(uuid.NewV7()), nil); !errors.Is(err, rollout.ErrNotFound) {
		t.Fatalf("unknown revoke = %v", err)
	}
	_, err = w.svc.CreateLink(w.ctx, w.org, rollout.LinkInput{Name: "x", DisplayName: "x", ZoneID: uuid.Must(uuid.NewV7()), MaxDevices: 1, ExpiresAt: time.Now().Add(time.Hour)})
	if !errors.Is(err, rollout.ErrInvalidInput) {
		t.Fatalf("unknown zone = %v", err)
	}
}

func TestSQLPairing(t *testing.T) {
	w := newWorld(t, "pairing")
	l := w.link(t, func(in *rollout.LinkInput) { in.AllowProbing = true })
	tok := w.svc.LinkToken(l.ID)
	page, err := w.svc.Page(bg, tok)
	if err != nil || page.DisplayName != "Example GmbH" {
		t.Fatalf("page = %+v, %v", page, err)
	}
	c, err := w.svc.StartPairing(bg, tok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.AgentURL, "code="+c.Code) || !strings.HasPrefix(c.AgentURL, "pulsix-agent://enroll?") {
		t.Fatalf("connect = %+v", c)
	}
	info, err := w.svc.Preview(bg, c.Code)
	if err != nil || info.DisplayName != "Example GmbH" || !info.ProbingAllowed || info.ManagerHost != "rollout.example" ||
		info.AgentAddress != "agents.example:8444" || info.CAFingerprint != rollout.Fingerprint([32]byte{0xab}) {
		t.Fatalf("preview = %+v, %v", info, err)
	}
	// Preview consumes nothing.
	if _, err := w.svc.Preview(bg, c.Code); err != nil {
		t.Fatalf("second preview = %v", err)
	}
	ex, org, link, err := w.svc.Exchange(bg, c.Code)
	if err != nil || ex.EnrollmentToken == "" || org != w.org || link != l.ID || !ex.ProbingAllowed {
		t.Fatalf("exchange = %+v, %v", ex, err)
	}
	var bound int
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*) FROM agent_enrollments WHERE rollout_link_id = $1 AND max_uses = 1`, l.ID).Scan(&bound); err != nil || bound != 1 {
		t.Fatalf("tokens bound to the link = %d, %v", bound, err)
	}
	// Single use (TestPairingCodeSingleUse).
	if _, err := w.svc.Preview(bg, c.Code); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("preview after use = %v", err)
	}
	if _, _, _, err := w.svc.Exchange(bg, c.Code); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("second exchange = %v", err)
	}
}

func TestSQLPairingCodeSingleUseConcurrent(t *testing.T) {
	w := newWorld(t, "pairrace")
	l := w.link(t)
	c, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, _, err := w.svc.Exchange(bg, c.Code); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d exchanges won, want 1", wins)
	}
}

func TestSQLPairingCodeExpires(t *testing.T) {
	w := newWorld(t, "pairexp")
	l := w.link(t)
	// A code minted eleven minutes ago is past its ten minutes on the
	// manager's clock, which judges it (backlog 2.165).
	minted := time.Now()
	w.setClockTo(minted)
	c, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID))
	if err != nil {
		t.Fatal(err)
	}
	w.setClockTo(minted.Add(11 * time.Minute))
	if _, err := w.svc.Preview(bg, c.Code); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("expired preview = %v", err)
	}
	if _, _, _, err := w.svc.Exchange(bg, c.Code); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("expired exchange = %v", err)
	}
}

func TestSQLDeadLinksRefuseAlike(t *testing.T) {
	w := newWorld(t, "dead")
	revoked := w.link(t)
	c, err := w.svc.StartPairing(bg, w.svc.LinkToken(revoked.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.RevokeLink(w.ctx, w.org, revoked.ID, nil); err != nil {
		t.Fatal(err)
	}
	full := w.link(t, func(in *rollout.LinkInput) { in.MaxDevices = 1 })
	if _, err := w.enrol(full.ID, "mac"); err != nil {
		t.Fatal(err)
	}
	expired := w.link(t)
	// Expired before the manager's clock (frozen when the world was built).
	if _, err := w.d.Pool().Exec(bg, `UPDATE rollout_links SET expires_at = $2 WHERE id = $1`, expired.ID, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{
		"revoked": w.svc.LinkToken(revoked.ID), "full": w.svc.LinkToken(full.ID), "expired": w.svc.LinkToken(expired.ID),
		"unknown": w.svc.LinkToken(uuid.Must(uuid.NewV7())), "malformed": "nonsense",
	} {
		if _, err := w.svc.Page(bg, tok); !errors.Is(err, rollout.ErrRefused) {
			t.Errorf("%s: page = %v", name, err)
		}
		if _, err := w.svc.StartPairing(bg, tok); !errors.Is(err, rollout.ErrRefused) {
			t.Errorf("%s: pairing = %v", name, err)
		}
	}
	// Revoking deleted the revoked link's code.
	if _, err := w.svc.Preview(bg, c.Code); !errors.Is(err, rollout.ErrRefused) {
		t.Fatalf("revoked link's code = %v", err)
	}
}

func TestSQLRevokeDeletesUnusedTokens(t *testing.T) {
	w := newWorld(t, "revtok")
	l := w.link(t)
	c, err := w.svc.StartPairing(bg, w.svc.LinkToken(l.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := w.svc.Exchange(bg, c.Code); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.RevokeLink(w.ctx, w.org, l.ID, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*) FROM agent_enrollments WHERE rollout_link_id = $1`, l.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tokens left = %d, %v", n, err)
	}
}

func hostOf(t *testing.T, w *world, id uuid.UUID) hosts.Host {
	t.Helper()
	h, err := w.hosts.GetHost(w.ctx, w.org, id)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSQLEnrolDeviceWaitingIsUnmonitored(t *testing.T) {
	w := newWorld(t, "enrol")
	l := w.link(t, func(in *rollout.LinkInput) { in.Tags = &[]rollout.Tag{{Key: "team", Value: "sales"}} })
	d, err := w.enrol(l.ID, "Johns MacBook")
	if err != nil {
		t.Fatal(err)
	}
	h := hostOf(t, w, d.HostID)
	if !d.Waiting || d.Name != "johns-macbook" || h.Kind != hosts.KindClient || h.Monitored || h.Managed {
		t.Fatalf("device %+v host %+v", d, h)
	}
	tags, err := w.hosts.ListTags(w.ctx, w.org, d.HostID)
	if err != nil || len(tags) != 1 || tags[0].Key != "team" {
		t.Fatalf("tags = %+v, %v", tags, err)
	}
	// A second device of the same name gets a suffix.
	d2, err := w.enrol(l.ID, "johns-macbook")
	if err != nil || d2.Name != "johns-macbook-2" {
		t.Fatalf("second = %+v, %v", d2, err)
	}
	waiting, err := w.svc.ListWaiting(w.ctx, w.org)
	if err != nil || len(waiting) != 2 || waiting[0].LinkName != "staff" {
		t.Fatalf("waiting = %+v, %v", waiting, err)
	}
	got, err := w.svc.GetLink(w.ctx, w.org, l.ID)
	if err != nil || got.DevicesEnrolled != 2 || got.Waiting != 2 {
		t.Fatalf("link counts = %+v, %v", got, err)
	}
	// Without approval the device is monitored at once and never waits.
	open := w.link(t, func(in *rollout.LinkInput) { in.Name, in.NeedsApproval = "open", false })
	d3, err := w.enrol(open.ID, "pc")
	if err != nil || d3.Waiting || !hostOf(t, w, d3.HostID).Monitored {
		t.Fatalf("open link device = %+v, %v", d3, err)
	}
}

func TestSQLEnrolDeviceLimitConcurrent(t *testing.T) {
	w := newWorld(t, "limit")
	l := w.link(t, func(in *rollout.LinkInput) { in.MaxDevices = 3 })
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.enrol(l.ID, "pc-"+string(rune('a'+i))); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			} else if !errors.Is(err, rollout.ErrRefused) {
				t.Errorf("enrol: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 3 {
		t.Fatalf("%d devices enrolled, want 3", ok)
	}
}

func TestSQLApproveMonitors(t *testing.T) {
	w := newWorld(t, "approve")
	l := w.link(t)
	d, err := w.enrol(l.ID, "mac")
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.svc.Approve(w.ctx, w.org, d.HostID, &w.user)
	if err != nil || got.Name != "mac" || got.LinkName != "staff" {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	if !hostOf(t, w, d.HostID).Monitored {
		t.Fatal("approved device is not monitored")
	}
	if waiting, _ := w.svc.ListWaiting(w.ctx, w.org); len(waiting) != 0 {
		t.Fatalf("still waiting: %+v", waiting)
	}
	if _, err := w.svc.Approve(w.ctx, w.org, d.HostID, &w.user); !errors.Is(err, rollout.ErrNotFound) {
		t.Fatalf("second approve = %v", err)
	}
	if _, err := w.svc.Reject(w.ctx, w.org, d.HostID); !errors.Is(err, rollout.ErrNotFound) {
		t.Fatalf("reject after approve = %v", err)
	}
}

func TestSQLRejectRevokesAndDeletes(t *testing.T) {
	w := newWorld(t, "reject")
	l := w.link(t)
	d, err := w.enrol(l.ID, "mac")
	if err != nil {
		t.Fatal(err)
	}
	serial := "4711"
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO host_agents (host_id, org_id, agent_name, cert_serial) VALUES ($1, $2, 'mac', $3)`, d.HostID, w.org, serial); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO agent_certificates (serial, org_id, host_id) VALUES ($1, $2, $3)`, serial, w.org, d.HostID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Reject(w.ctx, w.org, d.HostID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.hosts.GetHost(w.ctx, w.org, d.HostID); !errors.Is(err, hosts.ErrNotFound) {
		t.Fatalf("host after reject = %v", err)
	}
	var certs int
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*) FROM agent_certificates WHERE serial = $1`, serial).Scan(&certs); err != nil || certs != 0 {
		t.Fatalf("certificates left = %d, %v", certs, err)
	}
	if len(w.streams.cut) != 1 || w.streams.cut[0] != d.HostID {
		t.Fatalf("streams cut = %v", w.streams.cut)
	}
	// The slot stays taken (TestRejectKeepsTheCount).
	got, err := w.svc.GetLink(w.ctx, w.org, l.ID)
	if err != nil || got.DevicesEnrolled != 1 || got.Waiting != 0 {
		t.Fatalf("link after reject = %+v, %v", got, err)
	}
}

func TestSQLWaitingDeviceIsNoProbeVantage(t *testing.T) {
	w := newWorld(t, "vantage")
	waitingLink := w.link(t, func(in *rollout.LinkInput) { in.AllowProbing = true })
	noProbe := w.link(t, func(in *rollout.LinkInput) { in.Name, in.NeedsApproval = "noprobe", false })
	probing := w.link(t, func(in *rollout.LinkInput) { in.Name, in.NeedsApproval, in.AllowProbing = "probing", false, true })
	ids := map[string]uuid.UUID{}
	for name, l := range map[string]uuid.UUID{"waiting": waitingLink.ID, "noprobe": noProbe.ID, "probing": probing.ID} {
		d, err := w.enrol(l, name)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = d.HostID
		if _, err := w.d.Pool().Exec(bg, `INSERT INTO host_agents (host_id, org_id, agent_name, cert_serial, probes_supported) VALUES ($1, $2, $3, $3, true)`, d.HostID, w.org, name); err != nil {
			t.Fatal(err)
		}
	}
	server, err := w.hosts.CreateHost(w.ctx, w.org, hosts.HostInput{Name: "srv", ZoneID: w.zone, Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO host_agents (host_id, org_id, agent_name, cert_serial, probes_supported) VALUES ($1, $2, 'srv', 'srv', true)`, server.ID, w.org); err != nil {
		t.Fatal(err)
	}
	capable := func() map[uuid.UUID]bool {
		rows, err := w.q.ListProbeCapableAgents(w.ctx, w.org)
		if err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]bool{}
		for _, r := range rows {
			out[r.HostID] = true
		}
		return out
	}
	got := capable()
	if len(got) != 2 || !got[server.ID] || !got[ids["probing"]] {
		t.Fatalf("capable = %v (waiting %v, noprobe %v)", got, ids["waiting"], ids["noprobe"])
	}
	if _, err := w.svc.Approve(w.ctx, w.org, ids["waiting"], nil); err != nil {
		t.Fatal(err)
	}
	if got := capable(); !got[ids["waiting"]] {
		t.Fatalf("approved device of a probing link is no vantage: %v", got)
	}
}

// TestSQLZoneKeepsItsLinks: a zone does not take its links and their
// waiting devices with it; deleting it is refused while a link names it,
// and the organization still removes everything (fix round 1, finding 6).
func TestSQLZoneKeepsItsLinks(t *testing.T) {
	w := newWorld(t, "zonefk")
	l := w.link(t)
	if _, err := w.enrol(l.ID, "mac"); err != nil {
		t.Fatal(err)
	}
	_, err := w.d.Pool().Exec(bg, `DELETE FROM zones WHERE id = $1`, w.zone)
	if !db.IsForeignKeyViolation(err) {
		t.Fatalf("zone delete = %v, want a foreign key refusal", err)
	}
	// Moving the waiting device's host elsewhere leaves its waiting entry.
	other, err := w.hosts.CreateZone(w.ctx, w.org, "other", "Other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `UPDATE hosts SET zone_id = $1 WHERE org_id = $2`, other.ID, w.org); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `DELETE FROM zones WHERE id = $1`, w.zone); !db.IsForeignKeyViolation(err) {
		t.Fatalf("zone delete without hosts = %v, want a foreign key refusal", err)
	}
	if waiting, _ := w.svc.ListWaiting(w.ctx, w.org); len(waiting) != 1 {
		t.Fatalf("waiting = %+v", waiting)
	}
	if _, err := w.d.Pool().Exec(bg, `DELETE FROM organizations WHERE id = $1`, w.org); err != nil {
		t.Fatalf("organization delete = %v", err)
	}
	var n int
	if err := w.d.Pool().QueryRow(bg, `SELECT count(*) FROM rollout_links WHERE org_id = $1`, w.org).Scan(&n); err != nil || n != 0 {
		t.Fatalf("links left = %d, %v", n, err)
	}
}

// TestSQLExchangeRefusesALiveCodeOfADeadLink: a code minted while the link
// was open is refused once the link filled up or expired (fix round 1,
// finding 9).
func TestSQLExchangeRefusesALiveCodeOfADeadLink(t *testing.T) {
	w := newWorld(t, "deadcode")
	full := w.link(t, func(in *rollout.LinkInput) { in.MaxDevices = 1 })
	fullCode, err := w.svc.StartPairing(bg, w.svc.LinkToken(full.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.enrol(full.ID, "first"); err != nil {
		t.Fatal(err)
	}
	expired := w.link(t, func(in *rollout.LinkInput) { in.Name = "exp" })
	expCode, err := w.svc.StartPairing(bg, w.svc.LinkToken(expired.ID))
	if err != nil {
		t.Fatal(err)
	}
	// Expired before the manager's clock (frozen when the world was built).
	if _, err := w.d.Pool().Exec(bg, `UPDATE rollout_links SET expires_at = $2 WHERE id = $1`, expired.ID, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for name, code := range map[string]string{"full": fullCode.Code, "expired": expCode.Code} {
		if _, err := w.svc.Preview(bg, code); !errors.Is(err, rollout.ErrRefused) {
			t.Errorf("%s preview = %v", name, err)
		}
		if _, _, _, err := w.svc.Exchange(bg, code); !errors.Is(err, rollout.ErrRefused) {
			t.Errorf("%s exchange = %v", name, err)
		}
	}
}

// TestSQLApproveReplacesTheResolveGeneration: approval turns monitoring on
// in a way every manager's heartbeat sees at once, so the agent's next
// heartbeat brings its checks (plan R13, fix round 1 finding 9).
func TestSQLApproveReplacesTheResolveGeneration(t *testing.T) {
	w := newWorld(t, "approvegen")
	l := w.link(t)
	d, err := w.enrol(l.ID, "mac")
	if err != nil {
		t.Fatal(err)
	}
	gen := func() string {
		var g string
		if err := w.d.Pool().QueryRow(bg, `SELECT check_resolve_generation::text FROM organizations WHERE id = $1`, w.org).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	before := gen()
	if _, err := w.svc.Approve(w.ctx, w.org, d.HostID, nil); err != nil {
		t.Fatal(err)
	}
	if after := gen(); after == before {
		t.Fatal("approval left the resolve generation as it was")
	}
	on := true
	monitored, _, err := w.hosts.ListHosts(w.ctx, w.org, hosts.ListFilter{Monitored: &on, IDs: []uuid.UUID{d.HostID}}, "", 0)
	if err != nil || len(monitored) != 1 {
		t.Fatalf("approved device among the monitored hosts = %v, %v", monitored, err)
	}
}
