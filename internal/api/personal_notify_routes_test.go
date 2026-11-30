package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/tenancy"
)

const notifySettingsPath = "/api/v1/auth/me/notification-settings"

type notifyDoc struct {
	Kinds []struct {
		Kind      string `json:"kind"`
		Available bool   `json:"available"`
		Ready     bool   `json:"ready"`
	} `json:"kinds"`
	Person struct {
		Events []string `json:"events"`
		Cells  []struct {
			Event, Kind, Value, Source string
			Effective                  bool
		} `json:"cells"`
	} `json:"person"`
	Orgs []struct {
		ID, Slug string
	} `json:"orgs"`
}

func decodeNotifyDoc(t *testing.T, raw string) notifyDoc {
	t.Helper()
	var d notifyDoc
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return d
}

// TestNotificationSettingsRoutes: the person reads their matrix (the
// in-app and e-mail columns available, push off on this installation), writes a cell and sees its effective value
// and layer; unavailable kinds, foreign organizations and bad scopes are
// refused; a token is refused.
func TestNotificationSettingsRoutes(t *testing.T) {
	s := apitest.New(t, apitest.WithPushOff())
	alice := s.SeedUser("notify-settings@example.test", "correct horse battery")
	org := s.SeedOrg("notify-settings", alice)
	foreign := s.SeedOrg("notify-foreign", s.SeedUser("notify-foreign@example.test", "correct horse battery"))
	c := s.LoginAs(alice)

	resp := requestJSON(t, c, http.MethodGet, s.HTTP.URL+notifySettingsPath, nil)
	raw := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET: %d %s", resp.StatusCode, raw)
	}
	doc := decodeNotifyDoc(t, raw)
	if len(doc.Kinds) != 3 || !doc.Kinds[0].Available || !doc.Kinds[1].Available || doc.Kinds[2].Available || len(doc.Person.Events) != 7 || len(doc.Orgs) != 1 || doc.Orgs[0].ID != org.String() {
		t.Fatalf("document = %+v", doc)
	}
	for _, cell := range doc.Person.Cells {
		if cell.Kind == "push" {
			t.Fatalf("an unavailable column is listed: %+v", cell)
		}
	}

	put := func(body map[string]any) (*http.Response, string) {
		r := requestJSON(t, c, http.MethodPut, s.HTTP.URL+notifySettingsPath, body)
		return r, mustReadBody(t, r)
	}
	resp, raw = put(map[string]any{"scope": "person", "event": "alert_warning", "kind": "in_app", "value": "on"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", resp.StatusCode, raw)
	}
	found := false
	for _, cell := range decodeNotifyDoc(t, raw).Person.Cells {
		if cell.Event == "alert_warning" && cell.Kind == "in_app" {
			found = cell.Value == "on" && cell.Effective && cell.Source == "user"
		}
	}
	if !found {
		t.Fatalf("written cell not in effect: %s", raw)
	}
	for name, tc := range map[string]struct {
		body map[string]any
		want int
	}{
		"push is off":            {map[string]any{"scope": "person", "event": "alert_critical", "kind": "push", "value": "on"}, http.StatusUnprocessableEntity},
		"a foreign organization": {map[string]any{"scope": "org", "org_id": foreign.String(), "event": "alert_critical", "kind": "in_app", "value": "off"}, http.StatusNotFound},
		"a group without its id": {map[string]any{"scope": "group", "org_id": org.String(), "event": "alert_critical", "kind": "in_app", "value": "off"}, http.StatusBadRequest},
		"an unknown group":       {map[string]any{"scope": "group", "org_id": org.String(), "group_id": uuid.NewString(), "event": "alert_critical", "kind": "in_app", "value": "off"}, http.StatusNotFound},
		"an unknown value":       {map[string]any{"scope": "person", "event": "alert_critical", "kind": "in_app", "value": "maybe"}, http.StatusUnprocessableEntity},
	} {
		if resp, raw := put(tc.body); resp.StatusCode != tc.want {
			t.Errorf("%s: %d %s, want %d", name, resp.StatusCode, raw, tc.want)
		}
	}

	_, tok := s.PersonalToken(t, alice, map[uuid.UUID]tenancy.Role{org: tenancy.RoleOwner})
	if r := s.Get(t, tok, notifySettingsPath); r.Code != http.StatusForbidden && r.Code != http.StatusUnauthorized {
		t.Fatalf("a token reads the settings: %d", r.Code)
	}
}

func seedItem(t *testing.T, s *apitest.Server, org, user uuid.UUID, event string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := s.DB.Pool().Exec(context.Background(), `INSERT INTO personal_notify_items (id, org_id, user_id, event, subject, link)
		VALUES ($1, $2, $3, $4, '{"host": "web-1", "check": "cpu"}', 'alerts?host=x')`, id, org, user, event); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestNotificationRoutesAreThePersonsOwn: the bell's list and count are
// the person's in the organization asked about, the other organizations
// are listed by name, reading one and all works, another person's item
// and a foreign organization are not found.
func TestNotificationRoutesAreThePersonsOwn(t *testing.T) {
	s := apitest.New(t)
	alice, bob := s.SeedUser("bell-a@example.test", "correct horse battery"), s.SeedUser("bell-b@example.test", "correct horse battery")
	org, other := s.SeedOrg("bell-one", alice), s.SeedOrg("bell-two", alice)
	s.AddMember(org, bob, tenancy.RoleViewer)
	mine := seedItem(t, s, org, alice, "alert_critical")
	seedItem(t, s, org, alice, "run_request_waiting")
	seedItem(t, s, other, alice, "alert_critical")
	bobs := seedItem(t, s, org, bob, "alert_critical")
	c := s.LoginAs(alice)

	resp := requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/auth/me/notifications?org=bell-one", nil)
	raw := mustReadBody(t, resp)
	var list struct {
		Unread int `json:"unread"`
		Others []struct {
			Slug  string `json:"slug"`
			Count int    `json:"count"`
		} `json:"others"`
		Items []struct {
			ID, Event, Link string
			Read            bool
			Subject         struct{ Host, Check string }
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("list: %d %s", resp.StatusCode, raw)
	}
	if list.Unread != 2 || len(list.Items) != 2 || len(list.Others) != 1 || list.Others[0].Slug != "bell-two" || list.Others[0].Count != 1 {
		t.Fatalf("list = %s", raw)
	}
	if strings.Contains(raw, bobs.String()) {
		t.Fatalf("bob's item listed: %s", raw)
	}
	resp = requestJSON(t, c, http.MethodPost, s.HTTP.URL+"/api/v1/auth/me/notifications/"+mine.String()+"/read", nil)
	if raw := mustReadBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("read: %d %s", resp.StatusCode, raw)
	}
	resp = requestJSON(t, c, http.MethodPost, s.HTTP.URL+"/api/v1/auth/me/notifications/"+bobs.String()+"/read", nil)
	if raw := mustReadBody(t, resp); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("reading bob's item: %d %s", resp.StatusCode, raw)
	}
	unread := func(slug string) (int, string) {
		r := requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/auth/me/notifications/unread?org="+slug, nil)
		raw := mustReadBody(t, r)
		var counts struct {
			Unread int `json:"unread"`
		}
		_ = json.Unmarshal([]byte(raw), &counts)
		if r.StatusCode != http.StatusOK {
			return -r.StatusCode, raw
		}
		return counts.Unread, raw
	}
	if n, raw := unread("bell-one"); n != 1 {
		t.Fatalf("unread after one read = %d (%s)", n, raw)
	}
	resp = requestJSON(t, c, http.MethodPost, s.HTTP.URL+"/api/v1/auth/me/notifications/read-all?org=bell-one", nil)
	if raw := mustReadBody(t, resp); resp.StatusCode != http.StatusOK {
		t.Fatalf("read all: %d %s", resp.StatusCode, raw)
	}
	if n, raw := unread("bell-one"); n != 0 {
		t.Fatalf("unread after reading all = %d (%s)", n, raw)
	}
	if n, _ := unread("no-such-org"); n != -http.StatusNotFound {
		t.Fatalf("a foreign organization = %d", n)
	}
	// Bob, a viewer, has his own item; the run request item would not be
	// shown to him either.
	bc := s.LoginAs(bob)
	r := requestJSON(t, bc, http.MethodGet, s.HTTP.URL+"/api/v1/auth/me/notifications/unread?org=bell-one", nil)
	if raw := mustReadBody(t, r); r.StatusCode != http.StatusOK || !strings.Contains(raw, `"unread":1`) {
		t.Fatalf("bob's count: %d %s", r.StatusCode, raw)
	}
}

// TestNotificationEmailColumn (backlog 4.44b, R6): the e-mail column is
// ready while the installation's mail is set up; without it the column is
// still listed, says it is not ready, and refuses on but takes off.
func TestNotificationEmailColumn(t *testing.T) {
	s := apitest.New(t)
	alice := s.SeedUser("notify-mail@example.test", "correct horse battery")
	s.SeedOrg("notify-mail", alice)
	c := s.LoginAs(alice)
	put := func(value string) int {
		r := requestJSON(t, c, http.MethodPut, s.HTTP.URL+notifySettingsPath, map[string]any{"scope": "person", "event": "alert_critical", "kind": "email", "value": value})
		_ = mustReadBody(t, r)
		return r.StatusCode
	}
	ready := func() bool {
		r := requestJSON(t, c, http.MethodGet, s.HTTP.URL+notifySettingsPath, nil)
		for _, k := range decodeNotifyDoc(t, mustReadBody(t, r)).Kinds {
			if k.Kind == "email" {
				return k.Available && k.Ready
			}
		}
		t.Fatal("no e-mail kind")
		return false
	}
	if !ready() {
		t.Fatal("e-mail not ready with mail set up")
	}
	if code := put("on"); code != http.StatusOK {
		t.Fatalf("on with mail set up: %d", code)
	}
	s.Mail.SetConfigured(false)
	if ready() {
		t.Fatal("e-mail ready without mail settings")
	}
	if code := put("on"); code != http.StatusUnprocessableEntity {
		t.Fatalf("on without mail settings: %d", code)
	}
	if code := put("off"); code != http.StatusOK {
		t.Fatalf("off without mail settings: %d", code)
	}
}

// TestNotificationMailsAreThePersonsOwn (R9, R11): the mail log lists the
// person's own mails with time, subject and status, never another
// person's, and refuses a token.
func TestNotificationMailsAreThePersonsOwn(t *testing.T) {
	s := apitest.New(t)
	alice, bob := s.SeedUser("mails-a@example.test", "correct horse battery"), s.SeedUser("mails-b@example.test", "correct horse battery")
	org := s.SeedOrg("mails-org", alice)
	s.AddMember(org, bob, tenancy.RoleViewer)
	for _, row := range []struct {
		user          uuid.UUID
		status, title string
	}{{alice, "sent", "Critical: cpu on web-1 · mails-org"}, {alice, "failed", "Run failed: deploy · mails-org"}, {bob, "sent", "bob's"}} {
		if _, err := s.DB.Pool().Exec(context.Background(), `INSERT INTO personal_notify_mails (id, org_id, user_id, event, status, mail_subject, last_error)
			VALUES ($1, $2, $3, 'alert_critical', $4, $5, '550 mailbox at smtp.internal.example unavailable')`, uuid.Must(uuid.NewV7()), org, row.user, row.status, row.title); err != nil {
			t.Fatal(err)
		}
	}
	c := s.LoginAs(alice)
	resp := requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/auth/me/notification-mails", nil)
	raw := mustReadBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET: %d %s", resp.StatusCode, raw)
	}
	var out struct {
		Mails []struct {
			Subject, Status, OrgName string
			CreatedAt                string `json:"created_at"`
		} `json:"mails"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Mails) != 2 || strings.Contains(raw, "bob") || strings.Contains(raw, "smtp.internal") {
		t.Fatalf("log = %s", raw)
	}
	for _, m := range out.Mails {
		if m.Subject == "" || m.CreatedAt == "" || (m.Status != "sent" && m.Status != "failed") {
			t.Fatalf("entry = %+v", m)
		}
	}
	_, tok := s.PersonalToken(t, alice, map[uuid.UUID]tenancy.Role{org: tenancy.RoleOwner})
	if r := s.Get(t, tok, "/api/v1/auth/me/notification-mails"); r.Code != http.StatusForbidden && r.Code != http.StatusUnauthorized {
		t.Fatalf("a token reads the mail log: %d", r.Code)
	}
}
