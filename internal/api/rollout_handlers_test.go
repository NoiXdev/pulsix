package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/rollout"
	"github.com/noixdev/pulsix/internal/tenancy"
)

type rolloutFixture struct {
	s                                    *apitest.Server
	slug                                 string
	org, zone                            uuid.UUID
	admin, operator, viewer, approver    uuid.UUID
	adminC, operatorC, viewerC, approveC *http.Client
}

func newRolloutFixture(t *testing.T, slug string) rolloutFixture {
	t.Helper()
	s := apitest.New(t)
	f := rolloutFixture{s: s, slug: slug}
	f.admin = s.SeedUser(slug+"-admin@example.test", "correct horse battery")
	f.operator = s.SeedUser(slug+"-operator@example.test", "correct horse battery")
	f.viewer = s.SeedUser(slug+"-viewer@example.test", "correct horse battery")
	f.approver = s.SeedUser(slug+"-approver@example.test", "correct horse battery")
	f.org = s.SeedOrg(slug, f.admin)
	s.AddMember(f.org, f.operator, tenancy.RoleOperator)
	s.AddMember(f.org, f.viewer, tenancy.RoleViewer)
	s.AddMember(f.org, f.approver, tenancy.RoleViewer)
	if _, err := s.DB.Pool().Exec(context.Background(),
		`INSERT INTO org_member_permissions (org_id, user_id, permission) VALUES ($1, $2, 'devices.approve')`, f.org, f.approver); err != nil {
		t.Fatal(err)
	}
	zones, err := s.Deps.Hosts.ListZones(db.WithOrgScope(context.Background(), f.org), f.org)
	if err != nil || len(zones) == 0 {
		t.Fatalf("zones: %v", err)
	}
	f.zone = zones[0].ID
	f.adminC, f.operatorC, f.viewerC, f.approveC = s.LoginAs(f.admin), s.LoginAs(f.operator), s.LoginAs(f.viewer), s.LoginAs(f.approver)
	return f
}

func (f rolloutFixture) url(path string) string {
	return f.s.HTTP.URL + "/api/v1/orgs/" + f.slug + path
}

type rolloutLinkOut struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	DisplayName     string `json:"display_name"`
	NeedsApproval   bool   `json:"needs_approval"`
	AllowProbing    bool   `json:"allow_probing"`
	DevicesEnrolled int    `json:"devices_enrolled"`
	Waiting         int    `json:"waiting"`
	State           string `json:"state"`
	URL             string `json:"url"`
	Tags            []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"tags"`
}

func (f rolloutFixture) createLink(t *testing.T, c *http.Client, body map[string]any) (*http.Response, rolloutLinkOut) {
	t.Helper()
	full := map[string]any{"name": "staff", "display_name": "Example GmbH", "zone_id": f.zone.String(), "max_devices": 10,
		"expires_at": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)}
	for k, v := range body {
		full[k] = v
	}
	resp := requestJSON(t, c, http.MethodPost, f.url("/rollout-links"), full)
	var out struct {
		Link rolloutLinkOut `json:"link"`
	}
	if resp.StatusCode == http.StatusOK {
		decodeInto(t, resp, &out)
	}
	return resp, out.Link
}

// enrol puts a device through the link's whole server side: the page's
// connect, the exchange and the agent registry's claim.
func (f rolloutFixture) enrol(t *testing.T, linkID, name string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	c, err := f.s.Rollout.StartPairing(ctx, f.s.Rollout.LinkToken(uuid.MustParse(linkID)))
	if err != nil {
		t.Fatal(err)
	}
	ex, _, _, err := f.s.Rollout.Exchange(ctx, c.Code)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := enrolltoken.ParseAgent(ex.EnrollmentToken)
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.s.Agents.ClaimToken(ctx, f.org, tok, name)
	if err != nil {
		t.Fatal(err)
	}
	return res.HostID
}

func TestRolloutLinkRoutes(t *testing.T) {
	f := newRolloutFixture(t, "rollout-links")
	var st struct {
		Rollout struct {
			Available        bool   `json:"available"`
			BaseURL          string `json:"base_url"`
			SeparateListener bool   `json:"separate_listener"`
		} `json:"rollout"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.url("/rollout"), nil), &st)
	if !st.Rollout.Available || st.Rollout.BaseURL != f.s.PublicURL || st.Rollout.SeparateListener {
		t.Fatalf("status = %+v", st.Rollout)
	}
	if resp := requestJSON(t, f.viewerC, http.MethodGet, f.url("/rollout-links"), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer list = %d, want 403", resp.StatusCode)
	}
	if resp, _ := f.createLink(t, f.viewerC, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer create = %d, want 403", resp.StatusCode)
	}
	resp, link := f.createLink(t, f.operatorC, nil)
	if resp.StatusCode != http.StatusOK || !link.NeedsApproval || link.AllowProbing || link.State != "active" ||
		len(link.Tags) != 1 || link.Tags[0].Key != "rollout" || link.Tags[0].Value != "staff" ||
		!strings.HasPrefix(link.URL, f.s.PublicURL+"/rollout/l/") {
		t.Fatalf("create = %d %+v", resp.StatusCode, link)
	}
	assertAuditEvent(t, f.s, f.adminC, f.slug, "POST createRolloutLink", "rollout_link", link.ID)

	for name, body := range map[string]map[string]any{
		"unknown zone": {"zone_id": uuid.Must(uuid.NewV7()).String()},
		"no devices":   {"max_devices": 0},
		"past expiry":  {"expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
		"bad tag":      {"tags": []map[string]string{{"key": "Bad Key", "value": "x"}}},
	} {
		if resp, _ := f.createLink(t, f.operatorC, body); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}

	var list struct {
		Links []rolloutLinkOut `json:"links"`
	}
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, f.url("/rollout-links"), nil), &list)
	if len(list.Links) != 1 || list.Links[0].ID != link.ID {
		t.Fatalf("list = %+v", list.Links)
	}

	var revoked struct {
		Link rolloutLinkOut `json:"link"`
	}
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodPost, f.url("/rollout-links/"+link.ID+"/revoke"), nil), &revoked)
	if revoked.Link.State != "revoked" {
		t.Fatalf("revoked = %+v", revoked.Link)
	}
	assertAuditEvent(t, f.s, f.adminC, f.slug, "POST revokeRolloutLink", "rollout_link", link.ID)
	if resp := requestJSON(t, f.operatorC, http.MethodPost, f.url("/rollout-links/"+uuid.Must(uuid.NewV7()).String()+"/revoke"), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown revoke = %d", resp.StatusCode)
	}
}

type waitingOut struct {
	Devices []struct {
		HostID   string `json:"host_id"`
		Name     string `json:"name"`
		LinkName string `json:"link_name"`
	} `json:"devices"`
}

func TestRolloutDeviceRoutesPermissions(t *testing.T) {
	f := newRolloutFixture(t, "rollout-devices")
	_, link := f.createLink(t, f.operatorC, nil)
	first := f.enrol(t, link.ID, "Johns MacBook")
	second := f.enrol(t, link.ID, "Desktop 4F2K")

	if resp := requestJSON(t, f.viewerC, http.MethodGet, f.url("/rollout-devices"), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer list = %d, want 403", resp.StatusCode)
	}
	var waiting waitingOut
	decodeInto(t, requestJSON(t, f.approveC, http.MethodGet, f.url("/rollout-devices"), nil), &waiting)
	if len(waiting.Devices) != 2 || waiting.Devices[0].Name != "johns-macbook" || waiting.Devices[0].LinkName != "staff" {
		t.Fatalf("waiting = %+v", waiting)
	}
	// The viewer with the extra is told so on the organization.
	var org struct {
		Org struct {
			ExtraPermissions []string `json:"extra_permissions"`
		} `json:"org"`
	}
	decodeInto(t, requestJSON(t, f.approveC, http.MethodGet, f.url(""), nil), &org)
	if len(org.Org.ExtraPermissions) != 1 || org.Org.ExtraPermissions[0] != "devices.approve" {
		t.Fatalf("extras = %v", org.Org.ExtraPermissions)
	}
	org.Org.ExtraPermissions = nil
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, f.url(""), nil), &org)
	if len(org.Org.ExtraPermissions) != 0 {
		t.Fatalf("operator extras = %v (the role holds it)", org.Org.ExtraPermissions)
	}

	if resp := requestJSON(t, f.viewerC, http.MethodPost, f.url("/rollout-devices/"+first.String()+"/approve"), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer approve = %d, want 403", resp.StatusCode)
	}
	// A personal API token of the approver carries the extra (owner
	// decision 5, fix round 1 finding 5): it lists and decides.
	_, tok := f.s.PersonalToken(t, f.approver, map[uuid.UUID]tenancy.Role{f.org: tenancy.RoleViewer})
	if resp := f.s.Get(t, tok, "/api/v1/orgs/"+f.slug+"/rollout-devices"); resp.Code != http.StatusOK {
		t.Fatalf("token list = %d %s", resp.Code, resp.Body)
	}

	resp := requestJSON(t, f.approveC, http.MethodPost, f.url("/rollout-devices/"+first.String()+"/approve"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	assertAuditEvent(t, f.s, f.adminC, f.slug, "POST approveDevice", "host", first.String())
	h, err := f.s.Deps.Hosts.GetHost(db.WithOrgScope(context.Background(), f.org), f.org, first)
	if err != nil || !h.Monitored {
		t.Fatalf("approved host = %+v, %v", h, err)
	}
	if resp := requestJSON(t, f.approveC, http.MethodPost, f.url("/rollout-devices/"+first.String()+"/approve"), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("second approve = %d, want 404", resp.StatusCode)
	}

	if resp := requestJSON(t, f.operatorC, http.MethodPost, f.url("/rollout-devices/"+second.String()+"/reject"), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("reject = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	assertAuditEvent(t, f.s, f.adminC, f.slug, "POST rejectDevice", "host", second.String())
	waiting = waitingOut{}
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, f.url("/rollout-devices"), nil), &waiting)
	if len(waiting.Devices) != 0 {
		t.Fatalf("still waiting: %+v", waiting)
	}
}

func TestRolloutDeviceApprovalRefusesAnOrgToken(t *testing.T) {
	s := apitest.New(t)
	org, tok := s.OrgWithToken(t)
	ctx := db.WithOrgScope(context.Background(), org)
	zones, err := s.Deps.Hosts.ListZones(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Rollout.CreateLink(ctx, org, rollout.LinkInput{Name: "staff", DisplayName: "X", ZoneID: zones[0].ID, MaxDevices: 1,
		ExpiresAt: time.Now().Add(time.Hour), NeedsApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	var host uuid.UUID
	if err := s.DB.WithWriteTx(ctx, org, func(ctx context.Context) error {
		d, err := s.Rollout.EnrolDevice(ctx, org, l.ID, "mac")
		host = d.HostID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if resp := s.Post(t, tok, "/api/v1/orgs/"+org.String()+"/rollout-devices/"+host.String()+"/approve", nil); resp.Code != http.StatusForbidden {
		t.Fatalf("org token approve = %d %s, want 403", resp.Code, resp.Body)
	}
}

// TestRolloutPageOnTheMainListener drives a link from its URL: the page,
// the connect POST, the agent's exchange, and the claim that puts the
// device on the waiting list. Every dead link looks the same.
func TestRolloutPageOnTheMainListener(t *testing.T) {
	f := newRolloutFixture(t, "rollout-page")
	_, link := f.createLink(t, f.operatorC, map[string]any{"allow_probing": true})
	anon := &http.Client{}
	resp, err := anon.Get(link.URL)
	if err != nil {
		t.Fatal(err)
	}
	page := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Example GmbH") || strings.Contains(page, f.slug) {
		t.Fatalf("page %d:\n%s", resp.StatusCode, page)
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("referrer policy %q", resp.Header.Get("Referrer-Policy"))
	}
	resp, err = anon.Post(link.URL+"/connect", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	connect := mustReadBody(t, resp)
	code := regexp.MustCompile(`code=(pxp1_[A-Za-z0-9_-]+)`).FindStringSubmatch(connect)
	if resp.StatusCode != http.StatusOK || code == nil {
		t.Fatalf("connect %d:\n%s", resp.StatusCode, connect)
	}
	body, _ := json.Marshal(map[string]string{"code": code[1]})
	resp, err = anon.Post(f.s.HTTP.URL+"/rollout/v1/pairing/exchange", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var ex struct {
		EnrollmentToken string `json:"enrollment_token"`
		ProbingAllowed  bool   `json:"probing_allowed"`
		DisplayName     string `json:"display_name"`
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err := json.Unmarshal(raw, &ex); err != nil || resp.StatusCode != http.StatusOK || !ex.ProbingAllowed || ex.DisplayName != "Example GmbH" {
		t.Fatalf("exchange %d %s", resp.StatusCode, raw)
	}
	tok, err := enrolltoken.ParseAgent(ex.EnrollmentToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Agents.ClaimToken(context.Background(), f.org, tok, "Johns Mac"); err != nil {
		t.Fatal(err)
	}
	var waiting waitingOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, f.url("/rollout-devices"), nil), &waiting)
	if len(waiting.Devices) != 1 || waiting.Devices[0].Name != "johns-mac" {
		t.Fatalf("waiting = %+v", waiting)
	}
	assertAuditEvent(t, f.s, f.adminC, f.slug, "rollout.pair", "rollout_link", link.ID)

	// Revoked: the same page an unknown link gets.
	requestJSON(t, f.operatorC, http.MethodPost, f.url("/rollout-links/"+link.ID+"/revoke"), nil)
	dead, _ := anon.Get(link.URL)
	unknown, _ := anon.Get(f.s.HTTP.URL + "/rollout/l/AAAA")
	deadBody, unknownBody := mustReadBody(t, dead), mustReadBody(t, unknown)
	if dead.StatusCode != http.StatusNotFound || unknown.StatusCode != http.StatusNotFound || deadBody != unknownBody {
		t.Fatalf("dead %d / unknown %d differ:\n%s\n---\n%s", dead.StatusCode, unknown.StatusCode, deadBody, unknownBody)
	}
}

func TestDeviceNotificationsRoutes(t *testing.T) {
	f := newRunFixture(t, "dn-routes")
	url := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/device-notifications"
	var got runRequestNotifyOut
	decodeInto(t, requestJSON(t, f.operatorC, http.MethodGet, url, nil), &got)
	if len(got.Notifications.Channels) != 0 {
		t.Fatalf("default = %+v", got.Notifications)
	}
	ch := createWebhookChannel(t, f, "approvers")
	body := map[string]any{"channels": []string{ch}}
	if resp := requestJSON(t, f.operatorC, http.MethodPut, url, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator put = %d, want 403", resp.StatusCode)
	}
	decodeInto(t, requestJSON(t, f.adminC, http.MethodPut, url, body), &got)
	if len(got.Notifications.Channels) != 1 || got.Notifications.Channels[0].Name != "approvers" {
		t.Fatalf("stored = %+v", got.Notifications)
	}
	assertAuditEvent(t, f.s, f.adminC, f.orgSlug, "PUT updateDeviceNotifications", "channel", "")
	resp := requestJSON(t, f.adminC, http.MethodPut, url, map[string]any{"channels": []string{uuid.Must(uuid.NewV7()).String()}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(mustReadBody(t, resp), "device notification") {
		t.Fatalf("unknown channel = %d", resp.StatusCode)
	}
}

// TestRolloutUnavailableWithoutAnInstaller is the release as it ships
// (fix round 1, finding 2): no signed installer, so rollout says why and
// no link can be created.
func TestRolloutUnavailableWithoutAnInstaller(t *testing.T) {
	s := apitest.New(t, apitest.WithoutRolloutInstallers())
	admin := s.SeedUser("noinst-admin@example.test", "correct horse battery")
	org := s.SeedOrg("noinst", admin)
	c := s.LoginAs(admin)
	var st struct {
		Rollout struct {
			Available bool   `json:"available"`
			Reason    string `json:"reason"`
		} `json:"rollout"`
	}
	decodeInto(t, requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/orgs/noinst/rollout", nil), &st)
	if st.Rollout.Available || st.Rollout.Reason != "no_installer" {
		t.Fatalf("status = %+v", st.Rollout)
	}
	zones, err := s.Deps.Hosts.ListZones(db.WithOrgScope(context.Background(), org), org)
	if err != nil {
		t.Fatal(err)
	}
	resp := requestJSON(t, c, http.MethodPost, s.HTTP.URL+"/api/v1/orgs/noinst/rollout-links", map[string]any{
		"name": "staff", "display_name": "X", "zone_id": zones[0].ID.String(), "max_devices": 5,
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "signed installer") {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
}

// TestWaitingDeviceCapabilitiesRefused: while a device waits for approval,
// no capability edit turns its monitoring or management on, neither a
// person's nor an organization token's; approving it does (fix round 1,
// finding 4).
func TestWaitingDeviceCapabilitiesRefused(t *testing.T) {
	f := newRolloutFixture(t, "rollout-caps")
	_, link := f.createLink(t, f.operatorC, nil)
	host := f.enrol(t, link.ID, "mac")
	capURL := f.url("/hosts/" + host.String() + "/capabilities")
	for _, body := range []map[string]any{{"monitored": true}, {"managed": true}} {
		resp := requestJSON(t, f.operatorC, http.MethodPatch, capURL, body)
		if text := mustReadBody(t, resp); resp.StatusCode != http.StatusConflict || !strings.Contains(text, "waits for approval") {
			t.Fatalf("PATCH %v = %d %s", body, resp.StatusCode, text)
		}
	}
	plain, _, err := f.s.Deps.Tokens.Create(context.Background(), f.admin, f.org, "ci", string(tenancy.RoleOwner), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp := f.s.Patch(t, plain, "/api/v1/orgs/"+f.slug+"/hosts/"+host.String()+"/capabilities", "", map[string]any{"monitored": true}); resp.Code != http.StatusConflict {
		t.Fatalf("org token PATCH = %d %s", resp.Code, resp.Body)
	}
	// Turning them off stays allowed, and approval turns monitoring on.
	if resp := requestJSON(t, f.operatorC, http.MethodPatch, capURL, map[string]any{"managed": false}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH off = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPost, f.url("/rollout-devices/"+host.String()+"/approve"), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	if resp := requestJSON(t, f.operatorC, http.MethodPatch, capURL, map[string]any{"managed": true}); resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH after approval = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
}

// TestDeviceApprovalCredentials pins owner decision 5 for approval (fix
// round 1, finding 5): a person decides, in a session or with a personal
// API token, whose cap must not narrow it below what approving needs; an
// organization token or any assistant token never does, whatever its
// role.
func TestDeviceApprovalCredentials(t *testing.T) {
	f := newRolloutFixture(t, "rollout-creds")
	_, link := f.createLink(t, f.operatorC, map[string]any{"max_devices": 20})
	path := func(host uuid.UUID, verb string) string {
		return "/api/v1/orgs/" + f.slug + "/rollout-devices/" + host.String() + "/" + verb
	}
	orgTok, _, err := f.s.Deps.Tokens.Create(context.Background(), f.admin, f.org, "ci", string(tenancy.RoleOwner), nil)
	if err != nil {
		t.Fatal(err)
	}
	viewer, operator := map[uuid.UUID]tenancy.Role{f.org: tenancy.RoleViewer}, map[uuid.UUID]tenancy.Role{f.org: tenancy.RoleOperator}
	_, approverTok := f.s.PersonalToken(t, f.approver, viewer)
	_, operatorTok := f.s.PersonalToken(t, f.operator, operator)
	_, cappedTok := f.s.PersonalToken(t, f.operator, viewer)
	// Personal assistant tokens (backlog 2.152): they decide as their
	// member when the member holds devices.approve (role or extra), the
	// grant does not cap it away and the areas grant it.
	_, asstViaExtra := f.s.PersonalToken(t, f.approver, viewer, tenancy.AreaDevicesApprove)
	_, asstViaRole := f.s.PersonalToken(t, f.operator, operator, tenancy.AreaDevicesApprove)
	_, asstWithout := f.s.PersonalToken(t, f.viewer, viewer, tenancy.AreaDevicesApprove)
	_, asstNoArea := f.s.PersonalToken(t, f.approver, viewer, tenancy.AreaInventoryWrite)
	_, asstCapped := f.s.PersonalToken(t, f.operator, viewer, tenancy.AreaDevicesApprove)
	// An organization assistant token never decides, not even holding the
	// area (the token form refuses it; this one is minted past that check).
	orgAsst := f.s.AssistantTokenFor(t, f.org, f.admin, tenancy.RoleOwner, tenancy.AreaDevicesApprove, tenancy.AreaInventoryWrite)
	for _, tc := range []struct {
		name      string
		tok       string
		assistant bool
		verb      string
		want      int
	}{
		{"org token", orgTok, false, "approve", http.StatusForbidden},
		{"org token rejects", orgTok, false, "reject", http.StatusForbidden},
		{"operator's token capped at viewer", cappedTok, false, "approve", http.StatusForbidden},
		{"approver's personal token", approverTok, false, "approve", http.StatusOK},
		{"operator's personal token", operatorTok, false, "reject", http.StatusOK},
		{"personal assistant token outside the endpoint", asstViaExtra, false, "approve", http.StatusForbidden},
		{"personal assistant token via extra", asstViaExtra, true, "approve", http.StatusOK},
		{"personal assistant token via role", asstViaRole, true, "reject", http.StatusOK},
		{"personal assistant token without devices.approve", asstWithout, true, "approve", http.StatusForbidden},
		{"personal assistant token without the area", asstNoArea, true, "approve", http.StatusForbidden},
		{"personal assistant token capped below the role", asstCapped, true, "approve", http.StatusForbidden},
		{"org assistant token with the area", orgAsst, true, "approve", http.StatusForbidden},
		{"org assistant token rejects", orgAsst, true, "reject", http.StatusForbidden},
	} {
		host := f.enrol(t, link.ID, "dev-"+strings.ReplaceAll(tc.name, " ", "-"))
		var code int
		var body string
		if tc.assistant {
			resp := f.s.AssistantDo(t, http.MethodPost, tc.tok, path(host, tc.verb), "", nil)
			code, body = resp.Code, resp.Body.String()
		} else {
			resp := f.s.Post(t, tc.tok, path(host, tc.verb), nil)
			code, body = resp.Code, resp.Body.String()
		}
		if code != tc.want {
			t.Errorf("%s %s = %d %s, want %d", tc.name, tc.verb, code, body, tc.want)
		}
	}
}

// TestMainListenerServesNoRolloutWithItsOwnListener: with the rollout
// routes on their own listener, the main one never answers a link or a
// pairing call (fix round 1, finding 9: one public door).
func TestMainListenerServesNoRolloutWithItsOwnListener(t *testing.T) {
	s := apitest.New(t, apitest.WithRolloutOnItsOwnListener())
	admin := s.SeedUser("door-admin@example.test", "correct horse battery")
	org := s.SeedOrg("door", admin)
	ctx := db.WithOrgScope(context.Background(), org)
	zones, err := s.Deps.Hosts.ListZones(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	l, err := s.Rollout.CreateLink(ctx, org, rollout.LinkInput{Name: "staff", DisplayName: "Door Display Name", ZoneID: zones[0].ID,
		MaxDevices: 5, ExpiresAt: time.Now().Add(time.Hour), NeedsApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(s.Rollout.LinkURL(l.ID))
	if err != nil {
		t.Fatal(err)
	}
	if body := mustReadBody(t, resp); strings.Contains(body, "Door Display Name") || strings.Contains(body, "Connect this device") {
		t.Fatalf("main listener served the rollout page: %d", resp.StatusCode)
	}
	resp, err = http.Post(s.HTTP.URL+"/rollout/v1/pairing/preview", "application/json", strings.NewReader(`{"code":"pxp1_x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if body := mustReadBody(t, resp); resp.StatusCode == http.StatusOK || strings.Contains(body, "pairing_refused") {
		t.Fatalf("main listener answered a pairing call: %d %s", resp.StatusCode, body)
	}
}

// TestPersonalAssistantTokenHoldsDevicesViaExtra (backlog 2.152): a viewer
// who holds devices.approve as an extra may give their personal assistant
// token the devices.approve area; a viewer without it may not.
func TestPersonalAssistantTokenHoldsDevicesViaExtra(t *testing.T) {
	f := newRolloutFixture(t, "rollout-pat")
	body := map[string]any{"name": "bot", "kind": "assistant", "areas": []string{"devices.approve"},
		"grants": []map[string]any{{"org": f.slug, "role": "viewer"}}}
	if resp := requestJSON(t, f.approveC, http.MethodPost, f.s.HTTP.URL+"/api/v1/auth/me/tokens", body); resp.StatusCode != http.StatusCreated {
		t.Fatalf("approver = %d %s, want 201", resp.StatusCode, mustReadBody(t, resp))
	}
	resp := requestJSON(t, f.viewerC, http.MethodPost, f.s.HTTP.URL+"/api/v1/auth/me/tokens", body)
	if b := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(b, "devices.approve") {
		t.Fatalf("viewer = %d %s, want 422 naming the area", resp.StatusCode, b)
	}
}

// TestRevokedExtraStopsAPersonalAssistantToken (review 2.152, finding 4):
// the extra is read on every decision, so taking it away from the member
// refuses their personal assistant token's next approval.
func TestRevokedExtraStopsAPersonalAssistantToken(t *testing.T) {
	f := newRolloutFixture(t, "rollout-revoke")
	_, link := f.createLink(t, f.operatorC, nil)
	first, second := f.enrol(t, link.ID, "first"), f.enrol(t, link.ID, "second")
	_, tok := f.s.PersonalToken(t, f.approver, map[uuid.UUID]tenancy.Role{f.org: tenancy.RoleViewer}, tenancy.AreaDevicesApprove)
	f.s.SetAssistantEnabled(t, f.org, true)
	approve := func(host uuid.UUID) *apitest.Response {
		return f.s.AssistantDo(t, http.MethodPost, tok, "/api/v1/orgs/"+f.slug+"/rollout-devices/"+host.String()+"/approve", "", nil)
	}
	if resp := approve(first); resp.Code != http.StatusOK {
		t.Fatalf("with the extra = %d %s, want 200", resp.Code, resp.Body)
	}
	if _, err := f.s.DB.Pool().Exec(context.Background(), `DELETE FROM org_member_permissions WHERE org_id = $1 AND user_id = $2`, f.org, f.approver); err != nil {
		t.Fatal(err)
	}
	if resp := approve(second); resp.Code != http.StatusForbidden {
		t.Fatalf("after the extra was taken away = %d %s, want 403", resp.Code, resp.Body)
	}
}
