package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/tenancy"
)

const installationDefaultsPath = "/api/v1/admin/settings/notification-defaults"

func orgDefaultsPath(slug string) string {
	return "/api/v1/orgs/" + slug + "/settings/notification-defaults"
}

type defaultsDoc struct {
	Kinds []struct {
		Kind      string `json:"kind"`
		Available bool   `json:"available"`
		Ready     bool   `json:"ready"`
	} `json:"kinds"`
	Events []string `json:"events"`
	Cells  []struct {
		Event, Kind, Value, Source string
		Effective                  bool
	} `json:"cells"`
}

func decodeDefaults(t *testing.T, raw string) defaultsDoc {
	t.Helper()
	var d defaultsDoc
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return d
}

func (d defaultsDoc) cell(t *testing.T, event, kind string) (value, source string, effective bool) {
	t.Helper()
	for _, c := range d.Cells {
		if c.Event == event && c.Kind == kind {
			return c.Value, c.Source, c.Effective
		}
	}
	t.Fatalf("no cell %s/%s in %+v", event, kind, d)
	return "", "", false
}

// kind is the document's entry for kind.
func (d defaultsDoc) kind(t *testing.T, kind string) (available, ready bool) {
	t.Helper()
	for _, k := range d.Kinds {
		if k.Kind == kind {
			return k.Available, k.Ready
		}
	}
	t.Fatalf("no kind %s in %+v", kind, d.Kinds)
	return false, false
}

// cellsOf counts the document's cells of kind.
func (d defaultsDoc) cellsOf(kind string) int {
	n := 0
	for _, c := range d.Cells {
		if c.Kind == kind {
			n++
		}
	}
	return n
}

// assertDeliveredKinds: in app and e-mail (4.44b) have a cell per event,
// push none (these tests run with PULSIX_PUSH=off; TestPushColumnOnTheDefaultsPages
// covers it on), and every e-mail default resolves to off at the
// given layer — nobody gets mail without choosing it.
func assertDeliveredKinds(t *testing.T, d defaultsDoc, emailValue string) {
	t.Helper()
	if len(d.Events) != 7 || d.cellsOf("in_app") != 7 || d.cellsOf("email") != 7 || d.cellsOf("push") != 0 {
		t.Fatalf("document = %+v", d)
	}
	if a, _ := d.kind(t, "in_app"); !a {
		t.Fatal("in app not available")
	}
	if a, r := d.kind(t, "email"); !a || !r {
		t.Fatalf("e-mail available %v, ready %v; want both with mail set up", a, r)
	}
	if a, _ := d.kind(t, "push"); a {
		t.Fatal("push available")
	}
	for _, e := range d.Events {
		if v, src, on := d.cell(t, e, "email"); v != emailValue || src != "installation" || on {
			t.Fatalf("e-mail default for %s = %s %s %v, want %s, installation, off", e, v, src, on, emailValue)
		}
	}
}

func countDefaultsAudit(t *testing.T, s *apitest.Server, action string) int {
	t.Helper()
	var n int
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM audit_events WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestNotificationDefaultsRoutes: an organization admin reads every event
// with the in-app and e-mail columns (e-mail off by default), writes a default and sees it resolve over
// the installation's; inherit falls back; each change is audited once, a
// no-op not at all; a viewer reads but cannot write; another
// organization's admin reaches nothing; bad cells are refused (plan R1,
// R3–R7).
func TestNotificationDefaultsRoutes(t *testing.T) {
	s := apitest.New(t, apitest.WithPushOff())
	owner := s.SeedUser("defaults-owner@example.test", "correct horse battery")
	viewer := s.SeedUser("defaults-viewer@example.test", "correct horse battery")
	org := s.SeedOrg("defaults-org", owner)
	s.AddMember(org, viewer, tenancy.RoleViewer)
	other := s.SeedOrg("defaults-other", s.SeedUser("defaults-other@example.test", "correct horse battery"))
	c := s.LoginAs(owner)
	path := s.HTTP.URL + orgDefaultsPath("defaults-org")

	resp := requestJSON(t, c, http.MethodGet, path, nil)
	raw := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET: %d %s", resp.StatusCode, raw)
	}
	doc := decodeDefaults(t, raw)
	assertDeliveredKinds(t, doc, "inherit")
	if v, src, on := doc.cell(t, "alert_critical", "in_app"); v != "inherit" || src != "installation" || !on {
		t.Fatalf("critical before = %s %s %v", v, src, on)
	}

	put := func(c *http.Client, body map[string]any) (*http.Response, string) {
		r := requestJSON(t, c, http.MethodPut, path, body)
		return r, mustReadBody(t, r)
	}
	const action = "PUT updateNotificationDefault"
	resp, raw = put(c, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "off"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", resp.StatusCode, raw)
	}
	if v, src, on := decodeDefaults(t, raw).cell(t, "alert_critical", "in_app"); v != "off" || src != "org" || on {
		t.Fatalf("critical after = %s %s %v", v, src, on)
	}
	if resp, raw = put(c, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "off"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("no-op PUT: %d %s", resp.StatusCode, raw)
	}
	if n := countDefaultsAudit(t, s, action); n != 1 {
		t.Fatalf("audit events = %d, want 1 (the no-op is not recorded)", n)
	}
	var summary string
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT summary FROM audit_events WHERE action = $1 AND org_id = $2`, action, org).Scan(&summary); err != nil {
		t.Fatal(err)
	}
	if summary != "set the notification default for alert_critical (in_app) to off" {
		t.Fatalf("summary = %q", summary)
	}
	resp, raw = put(c, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "inherit"})
	if v, src, on := decodeDefaults(t, raw).cell(t, "alert_critical", "in_app"); resp.StatusCode != http.StatusOK || v != "inherit" || src != "installation" || !on {
		t.Fatalf("inherit = %d %s %s %v", resp.StatusCode, v, src, on)
	}

	for name, tc := range map[string]map[string]any{
		"push is off":      {"event": "alert_critical", "kind": "push", "value": "on"},
		"an unknown event": {"event": "alert_maybe", "kind": "in_app", "value": "on"},
		"an unknown value": {"event": "alert_critical", "kind": "in_app", "value": "maybe"},
		"an unknown key":   {"event": "alert_critical", "kind": "in_app", "value": "on", "extra": 1},
	} {
		if resp, raw := put(c, tc); resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, resp.StatusCode, raw)
		}
	}

	// An organization's e-mail default is the administrator's deliberate
	// choice (4.44d ruling) and resolves for members who set nothing.
	resp, raw = put(c, map[string]any{"event": "run_failed", "kind": "email", "value": "on"})
	if v, src, on := decodeDefaults(t, raw).cell(t, "run_failed", "email"); resp.StatusCode != http.StatusOK || v != "on" || src != "org" || !on {
		t.Fatalf("e-mail default on = %d %s %s %v", resp.StatusCode, v, src, on)
	}

	v := s.LoginAs(viewer)
	if r := requestJSON(t, v, http.MethodGet, path, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET: %d %s", r.StatusCode, mustReadBody(t, r))
	}
	if r, raw := put(v, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "off"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer PUT: %d %s", r.StatusCode, raw)
	}
	otherPath := s.HTTP.URL + orgDefaultsPath("defaults-other")
	if r := requestJSON(t, c, http.MethodGet, otherPath, nil); r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusForbidden {
		t.Fatalf("another organization: %d", r.StatusCode)
	}
	if r := requestJSON(t, c, http.MethodPut, otherPath, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "off"}); r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusForbidden {
		t.Fatalf("a write to another organization: %d", r.StatusCode)
	}
	var foreign int
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT (SELECT count(*) FROM personal_notify_prefs WHERE org_id = $1)
		+ (SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = $2)`, other, action).Scan(&foreign); err != nil {
		t.Fatal(err)
	}
	if foreign != 0 {
		t.Fatalf("the other organization got %d default rows or audit events", foreign)
	}
}

// TestInstallationNotificationDefaultsRoutes: an instance administrator
// reads the seeded-or-built-in defaults (never inherit), writes on and
// off (inherit is refused), each change audited without an organization;
// a member who is not an instance administrator and a token are refused
// (plan R2, R5, R7).
func TestInstallationNotificationDefaultsRoutes(t *testing.T) {
	s := apitest.New(t, apitest.WithPushOff())
	admin := s.SeedUser("inst-defaults@example.test", "correct horse battery")
	plain := s.SeedUser("inst-plain@example.test", "correct horse battery")
	org := s.SeedOrg("inst-defaults", admin)
	s.AddMember(org, plain, tenancy.RoleAdmin)
	if _, err := s.DB.Pool().Exec(t.Context(), `UPDATE users SET instance_admin = true WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	c := s.LoginAs(admin)
	path := s.HTTP.URL + installationDefaultsPath

	resp := requestJSON(t, c, http.MethodGet, path, nil)
	raw := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET: %d %s", resp.StatusCode, raw)
	}
	doc := decodeDefaults(t, raw)
	for _, cell := range doc.Cells {
		if cell.Value == "inherit" || cell.Source != "installation" {
			t.Fatalf("installation cell = %+v", cell)
		}
	}
	assertDeliveredKinds(t, doc, "off")
	if v, _, on := doc.cell(t, "run_failed", "in_app"); v != "off" || on {
		t.Fatalf("run_failed default = %s %v", v, on)
	}

	put := func(c *http.Client, body map[string]any) (*http.Response, string) {
		r := requestJSON(t, c, http.MethodPut, path, body)
		return r, mustReadBody(t, r)
	}
	installationRows := func() int {
		t.Helper()
		var n int
		if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM personal_notify_prefs WHERE layer = 'installation'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// No row yet: writing the built-in value (critical alerts in app are
	// on) changes nothing, so it stores nothing and is not audited.
	resp, raw = put(c, map[string]any{"event": "alert_critical", "kind": "in_app", "value": "on"})
	if v, _, on := decodeDefaults(t, raw).cell(t, "alert_critical", "in_app"); resp.StatusCode != http.StatusOK || v != "on" || !on {
		t.Fatalf("built-in value: %d %s", resp.StatusCode, raw)
	}
	if n := installationRows(); n != 0 {
		t.Fatalf("writing the built-in value stored %d rows", n)
	}
	resp, raw = put(c, map[string]any{"event": "run_failed", "kind": "in_app", "value": "on"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", resp.StatusCode, raw)
	}
	if v, _, on := decodeDefaults(t, raw).cell(t, "run_failed", "in_app"); v != "on" || !on {
		t.Fatalf("run_failed after = %s %v", v, on)
	}
	if r, raw := put(c, map[string]any{"event": "run_failed", "kind": "in_app", "value": "inherit"}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("inherit: %d %s", r.StatusCode, raw)
	}
	if r, raw := put(c, map[string]any{"event": "run_failed", "kind": "in_app", "value": "off", "extra": 1}); r.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an unknown key: %d %s", r.StatusCode, raw)
	}
	var n int
	var orgID *uuid.UUID
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*), max(org_id::text)::uuid FROM audit_events WHERE action = 'PUT updateInstallationNotificationDefault' AND actor_id = $1`, admin).Scan(&n, &orgID); err != nil {
		t.Fatal(err)
	}
	if n != 1 || orgID != nil {
		t.Fatalf("audit events = %d, org = %v", n, orgID)
	}

	// The organization's page now inherits the new installation value.
	r := requestJSON(t, c, http.MethodGet, s.HTTP.URL+orgDefaultsPath("inst-defaults"), nil)
	if v, src, on := decodeDefaults(t, mustReadBody(t, r)).cell(t, "run_failed", "in_app"); v != "inherit" || src != "installation" || !on {
		t.Fatalf("org view of run_failed = %s %s %v", v, src, on)
	}

	if r, raw := put(s.LoginAs(plain), map[string]any{"event": "run_failed", "kind": "in_app", "value": "off"}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("not an instance admin: %d %s", r.StatusCode, raw)
	}
	// Tokens never reach the installation routes, not even the instance
	// administrator's own personal token.
	_, personal := s.PersonalToken(t, admin, map[uuid.UUID]tenancy.Role{org: tenancy.RoleOwner})
	_, orgToken := s.OrgWithToken(t)
	for name, tok := range map[string]string{"personal token": personal, "organization token": orgToken} {
		if r := s.Get(t, tok, installationDefaultsPath); r.Code != http.StatusForbidden && r.Code != http.StatusUnauthorized {
			t.Errorf("%s reads the installation defaults: %d", name, r.Code)
		}
		if r := s.Put(t, tok, installationDefaultsPath, "", map[string]any{"event": "run_failed", "kind": "in_app", "value": "off"}); r.Code != http.StatusForbidden && r.Code != http.StatusUnauthorized {
			t.Errorf("%s writes the installation defaults: %d", name, r.Code)
		}
	}
	var on bool
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT enabled FROM personal_notify_prefs WHERE layer = 'installation' AND event = 'run_failed' AND kind = 'in_app'`).Scan(&on); err != nil {
		t.Fatal(err)
	}
	if !on {
		t.Fatal("a token changed the installation default")
	}
}
