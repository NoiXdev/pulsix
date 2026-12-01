package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/statuspages"
)

type publicWindowOut struct {
	ID          string `json:"id"`
	Revision    int64  `json:"revision"`
	Visibility  string `json:"visibility"`
	PublicTitle string `json:"public_title"`
	PublicText  string `json:"public_text"`
	PublicPages []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"public_pages"`
}

func (f runFixture) statusPage(t *testing.T, slug, name string) uuid.UUID {
	t.Helper()
	p, err := f.s.Deps.StatusPages.CreatePage(db.WithOrgScope(context.Background(), f.orgID), f.orgID, statuspages.PageInput{Name: name, Slug: slug})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

// activityHas reports whether some activity entry's summary is exactly s.
func (f runFixture) activityHas(t *testing.T, s string) bool {
	t.Helper()
	resp := requestJSON(t, f.adminC, http.MethodGet, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/activity?limit=100", nil)
	for _, ev := range decodeActivity(t, resp).Items {
		if ev.Summary == s {
			return true
		}
	}
	return false
}

// TestMaintenancePublicWindow (plan 5A-3 R3-R7, R11): an operator makes a
// window public on a page of the organization; it reads back with the
// page's name; an update without visibility keeps it; a page of another
// organization and a public silence are refused; making it internal drops
// the announcement; deleting the page leaves it public on no page.
func TestMaintenancePublicWindow(t *testing.T) {
	f := newRunFixture(t, "maint-public")
	page := f.statusPage(t, "maint-public-page", "Customer status")
	other := newRunFixture(t, "maint-public-other")
	theirs := other.statusPage(t, "maint-other-page", "Theirs")
	now := time.Now().UTC()
	body := map[string]any{
		"name": "db upgrade", "target_kind": "host", "target_id": f.hostA.String(),
		"starts_at": now.Add(time.Hour).Format(time.RFC3339), "ends_at": now.Add(2 * time.Hour).Format(time.RFC3339),
		"visibility": "public", "public_title": "Database upgrade", "public_text": "Line one\nLine two", "page_ids": []string{page.String()},
	}
	if resp := postJSON(t, f.viewerC, f.maintenanceURL(), body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer = %d", resp.StatusCode)
	}
	resp := postJSON(t, f.operatorC, f.maintenanceURL(), body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out struct {
		Window publicWindowOut `json:"window"`
	}
	decodeInto(t, resp, &out)
	w := out.Window
	if w.Visibility != "public" || w.PublicTitle != "Database upgrade" || w.PublicText != "Line one\nLine two" ||
		len(w.PublicPages) != 1 || w.PublicPages[0].ID != page.String() || w.PublicPages[0].Name != "Customer status" {
		t.Fatalf("created = %+v", w)
	}
	if !f.activityHas(t, `created maintenance window db upgrade (public on 1 status page)`) {
		t.Fatal("the audit summary does not say the window is public")
	}
	// The meta names the pages, so the log says where it was announced
	// (fix round 1, R18).
	var meta []byte
	if err := f.s.DB.Pool().QueryRow(context.Background(),
		`SELECT meta FROM audit_events WHERE org_id = $1 AND object_id = $2 ORDER BY at DESC, id DESC LIMIT 1`, f.orgID, w.ID).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Visibility string   `json:"visibility"`
		Pages      []string `json:"pages"`
	}
	if err := json.Unmarshal(meta, &m); err != nil || m.Visibility != "public" || len(m.Pages) != 1 || m.Pages[0] != page.String() {
		t.Fatalf("audit meta = %s (%v)", meta, err)
	}

	// An update that omits visibility (an older client) keeps it.
	keep := map[string]any{
		"name": "db upgrade", "target_kind": "host", "target_id": f.hostA.String(),
		"starts_at": now.Add(time.Hour).Format(time.RFC3339), "ends_at": now.Add(3 * time.Hour).Format(time.RFC3339),
	}
	resp = requestWithHeaders(t, f.operatorC, http.MethodPut, f.maintenanceURL()+"/"+w.ID, keep, map[string]string{"If-Match": `"1"`})
	decodeInto(t, resp, &out)
	if out.Window.Visibility != "public" || len(out.Window.PublicPages) != 1 || out.Window.Revision != 2 {
		t.Fatalf("kept = %+v", out.Window)
	}

	for name, mod := range map[string]func(map[string]any){
		"another organization's page": func(b map[string]any) { b["page_ids"] = []string{theirs.String()} },
		"public silence":              func(b map[string]any) { b["reason"] = "silence" },
		"public without pages":        func(b map[string]any) { b["page_ids"] = []string{} },
		"public without title":        func(b map[string]any) { b["public_title"] = "" },
		"internal with a title":       func(b map[string]any) { b["visibility"] = "internal" },
		"bad page id":                 func(b map[string]any) { b["page_ids"] = []string{"nope"} },
	} {
		b := map[string]any{}
		for k, v := range body {
			b[k] = v
		}
		b["name"] = "refused " + name
		mod(b)
		if resp := postJSON(t, f.operatorC, f.maintenanceURL(), b); resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}

	// The published page announces it under its public words only.
	if _, _, err := f.s.Deps.StatusPages.UpdatePage(db.WithOrgScope(context.Background(), f.orgID), f.orgID, page,
		statuspages.PageInput{Name: "Customer status", Slug: "maint-public-page", Language: "en", Timezone: "UTC", Published: true}); err != nil {
		t.Fatal(err)
	}
	pub, err := http.Get(f.s.HTTP.URL + "/status/maint-public-page")
	if err != nil {
		t.Fatal(err)
	}
	html := mustReadBody(t, pub)
	if pub.StatusCode != http.StatusOK || !strings.Contains(html, "Database upgrade") || !strings.Contains(html, "Line one\nLine two") ||
		strings.Contains(html, "db upgrade") || strings.Contains(html, "web-1") {
		t.Fatalf("public page = %d\n%s", pub.StatusCode, html)
	}

	// Deleting the page withdraws the announcement; the window stays
	// public on no page (R7).
	if resp := requestJSON(t, f.operatorC, http.MethodDelete, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/status-pages/"+page.String(), nil); resp.StatusCode >= 300 {
		t.Fatalf("delete page = %d", resp.StatusCode)
	}
	resp = requestJSON(t, f.viewerC, http.MethodGet, f.maintenanceURL()+"/"+w.ID, nil)
	decodeInto(t, resp, &out)
	if out.Window.Visibility != "public" || len(out.Window.PublicPages) != 0 {
		t.Fatalf("after the page's delete = %+v", out.Window)
	}

	internal := map[string]any{}
	for k, v := range keep {
		internal[k] = v
	}
	internal["visibility"] = "internal"
	resp = requestWithHeaders(t, f.operatorC, http.MethodPut, f.maintenanceURL()+"/"+w.ID, internal, map[string]string{"If-Match": `"2"`})
	out = struct {
		Window publicWindowOut `json:"window"`
	}{}
	decodeInto(t, resp, &out)
	if out.Window.Visibility != "internal" || out.Window.PublicTitle != "" || len(out.Window.PublicPages) != 0 {
		t.Fatalf("made internal = %+v", out.Window)
	}
	if !f.activityHas(t, `updated maintenance window db upgrade`) {
		t.Fatal("an internal update's summary changed")
	}
}
