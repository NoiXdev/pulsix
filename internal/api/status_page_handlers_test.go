package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/api"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/hosts"
)

type statusPageOut struct {
	Page struct {
		ID             string `json:"id"`
		Slug           string `json:"slug"`
		Name           string `json:"name"`
		Published      bool   `json:"published"`
		Language       string `json:"language"`
		URL            string `json:"url"`
		ComponentCount int    `json:"component_count"`
	} `json:"page"`
	Address struct {
		Available bool   `json:"available"`
		Mode      string `json:"mode"`
	} `json:"address"`
}

type statusComponentOut struct {
	Component struct {
		ID          string `json:"id"`
		SectionID   string `json:"section_id"`
		DisplayName string `json:"display_name"`
		Target      struct {
			Kind     string `json:"kind"`
			HostName string `json:"host_name"`
			CheckKey string `json:"check_key"`
		} `json:"target"`
	} `json:"component"`
}

func (f checksFixture) statusPagesURL() string {
	return f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/status-pages"
}

// statusCall sends a request and fails unless it answers want; it decodes
// a JSON body into out when out is not nil.
func statusCall(t *testing.T, c *http.Client, method, url string, body any, want int, out any) {
	t.Helper()
	resp := requestJSON(t, c, method, url, body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, url, resp.StatusCode, mustReadBody(t, resp), want)
	}
	if out != nil {
		decodeInto(t, resp, out)
	} else {
		_ = mustReadBody(t, resp)
	}
}

func TestStatusPageRoutesPermissions(t *testing.T) {
	f := newChecksFixture(t, "sp-perms")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Acme", "slug": "sp-perms"}, http.StatusCreated, &page)
	pageURL := f.statusPagesURL() + "/" + page.Page.ID

	// A viewer reads everything, writes nothing.
	for _, u := range []string{f.statusPagesURL(), pageURL, pageURL + "/sections", pageURL + "/components", pageURL + "/preview",
		f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/status-components?host_id=" + f.web.String()} {
		statusCall(t, f.viewerC, http.MethodGet, u, nil, http.StatusOK, nil)
	}
	for _, w := range []struct {
		method, url string
		body        any
	}{
		{http.MethodPost, f.statusPagesURL(), map[string]any{"name": "B", "slug": "sp-perms-b"}},
		{http.MethodPut, pageURL, map[string]any{"name": "B", "slug": "sp-perms", "published": true}},
		{http.MethodDelete, pageURL, nil},
		{http.MethodPost, pageURL + "/sections", map[string]any{"title": "Web"}},
		{http.MethodPost, pageURL + "/components", map[string]any{"display_name": "Web", "target": map[string]any{"kind": "host", "host_id": f.web.String()}}},
		{http.MethodPut, pageURL + "/components/order", map[string]any{"ids": []string{}}},
	} {
		statusCall(t, f.viewerC, w.method, w.url, w.body, http.StatusForbidden, nil)
		statusCall(t, f.stranger, w.method, w.url, w.body, http.StatusForbidden, nil)
	}
	statusCall(t, f.stranger, http.MethodGet, f.statusPagesURL(), nil, http.StatusForbidden, nil)
}

func TestStatusPagesAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-api")
	scoped := db.WithOrgScope(context.Background(), f.orgID)
	zones, err := f.s.Deps.Hosts.ListZones(scoped, f.orgID)
	if err != nil {
		t.Fatal(err)
	}
	laptop, err := f.s.Deps.Hosts.CreateHost(scoped, f.orgID, hosts.HostInput{Name: "laptop-1", ZoneID: zones[0].ID, Kind: hosts.KindClient})
	if err != nil {
		t.Fatal(err)
	}

	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Acme services", "slug": "sp-api", "language": "de"}, http.StatusCreated, &page)
	if page.Page.Published || page.Page.Language != "de" || page.Page.URL != f.s.HTTP.URL+"/status/sp-api" || !page.Address.Available || page.Address.Mode != "path" {
		t.Fatalf("created page = %+v", page)
	}
	pageURL := f.statusPagesURL() + "/" + page.Page.ID

	// Slugs follow the rules and are unique.
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "X", "slug": "sp-api"}, http.StatusConflict, nil)
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "X", "slug": "Admin"}, http.StatusUnprocessableEntity, nil)
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "X", "slug": "admin"}, http.StatusUnprocessableEntity, nil)

	var sec struct {
		Section struct {
			ID string `json:"id"`
		} `json:"section"`
	}
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/sections", map[string]any{"title": "Web"}, http.StatusCreated, &sec)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/sections/"+sec.Section.ID, map[string]any{"title": "Web shop"}, http.StatusOK, nil)

	var host, check, group statusComponentOut
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/components", map[string]any{
		"display_name": "Website", "section_id": sec.Section.ID, "target": map[string]any{"kind": "host", "host_id": f.web.String()},
	}, http.StatusCreated, &host)
	if host.Component.Target.HostName != "web-1" || host.Component.SectionID != sec.Section.ID {
		t.Fatalf("host component = %+v", host)
	}
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/components", map[string]any{
		"display_name": "Database", "target": map[string]any{"kind": "check", "host_id": f.dbHost.String(), "check_key": "postgres"},
	}, http.StatusCreated, &check)
	g := f.createGroup(t, map[string]any{"name": "web tier", "selector": "role=web"})
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/components", map[string]any{
		"display_name": "Web tier", "target": map[string]any{"kind": "group", "group_id": g.ID},
	}, http.StatusCreated, &group)

	// A client device is refused, naming why.
	resp := requestJSON(t, f.operatorC, http.MethodPost, pageURL+"/components", map[string]any{
		"display_name": "Laptop", "target": map[string]any{"kind": "host", "host_id": laptop.ID.String()},
	})
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "only servers") {
		t.Fatalf("client component = %d %s", resp.StatusCode, body)
	}

	// Reorder takes the full list; a partial one is a conflict.
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/components/order", map[string]any{"ids": []string{group.Component.ID, host.Component.ID, check.Component.ID}}, http.StatusOK, nil)
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/components/order", map[string]any{"ids": []string{group.Component.ID}}, http.StatusConflict, nil)
	var comps struct {
		Components []struct {
			ID string `json:"id"`
		} `json:"components"`
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/components", nil, http.StatusOK, &comps)
	if len(comps.Components) != 3 || comps.Components[0].ID != group.Component.ID {
		t.Fatalf("components = %+v", comps)
	}

	// The preview answers for every component; nothing is evaluated yet.
	var pv struct {
		Overall    string `json:"overall"`
		Components []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"components"`
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/preview", nil, http.StatusOK, &pv)
	if pv.Overall != "no_data" || len(pv.Components) != 3 {
		t.Fatalf("preview = %+v", pv)
	}

	// The host card lists the host's own component; the group card the
	// group's.
	var cards struct {
		Components []struct {
			Component struct {
				ID string `json:"id"`
			} `json:"component"`
			PageName     string `json:"page_name"`
			SectionTitle string `json:"section_title"`
		} `json:"components"`
	}
	cardsURL := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/status-components"
	statusCall(t, f.viewerC, http.MethodGet, cardsURL+"?host_id="+f.web.String(), nil, http.StatusOK, &cards)
	if len(cards.Components) != 1 || cards.Components[0].PageName != "Acme services" || cards.Components[0].SectionTitle != "Web shop" {
		t.Fatalf("host card = %+v", cards)
	}
	statusCall(t, f.viewerC, http.MethodGet, cardsURL+"?group_id="+g.ID, nil, http.StatusOK, &cards)
	if len(cards.Components) != 1 || cards.Components[0].Component.ID != group.Component.ID {
		t.Fatalf("group card = %+v", cards)
	}
	statusCall(t, f.viewerC, http.MethodGet, cardsURL, nil, http.StatusUnprocessableEntity, nil)

	// Publishing is audited as such.
	statusCall(t, f.operatorC, http.MethodPut, pageURL, map[string]any{"name": "Acme services", "slug": "sp-api-2", "published": true}, http.StatusOK, &page)
	if !page.Page.Published || page.Page.URL != f.s.HTTP.URL+"/status/sp-api-2" || page.Page.Language != "en" {
		t.Fatalf("updated page = %+v", page)
	}
	if !f.activityHas(t, `published status page "Acme services"; its address changed from sp-api to sp-api-2`) {
		t.Fatal("the publish is not audited as one")
	}
	if !f.activityHas(t, `added host web-1 to a status page as "Website"`) {
		t.Fatal("adding a component is not audited")
	}
	actions := f.auditActionsFor(t, "status_page", page.Page.ID)
	if actions["POST createStatusPage"] != 1 || actions["PUT updateStatusPage"] != 1 || actions["PUT reorderStatusComponents"] != 1 {
		t.Fatalf("page audit trail = %+v", actions)
	}

	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/sections/"+sec.Section.ID, nil, http.StatusOK, nil)
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/components/"+check.Component.ID, nil, http.StatusOK, nil)
	statusCall(t, f.operatorC, http.MethodDelete, pageURL, nil, http.StatusOK, nil)
	statusCall(t, f.viewerC, http.MethodGet, pageURL, nil, http.StatusNotFound, nil)
}

// TestStatusPagesCrossOrgAPI: another organization's page id is a 404 in
// one's own organization, on every route.
func TestStatusPagesCrossOrgAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-cross")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Mine", "slug": "sp-cross"}, http.StatusCreated, &page)
	otherOwner := f.s.SeedUser("sp-cross-other@example.test", "correct horse battery")
	f.s.SeedOrg("sp-cross-other", otherOwner)
	c := f.s.LoginAs(otherOwner)
	base := f.s.HTTP.URL + "/api/v1/orgs/sp-cross-other/status-pages/" + page.Page.ID
	for _, r := range []struct {
		method, url string
		body        any
	}{
		{http.MethodGet, base, nil},
		{http.MethodGet, base + "/components", nil},
		{http.MethodGet, base + "/preview", nil},
		{http.MethodPut, base, map[string]any{"name": "Taken", "slug": "sp-cross-taken", "published": true}},
		{http.MethodPost, base + "/sections", map[string]any{"title": "x"}},
		{http.MethodDelete, base, nil},
	} {
		statusCall(t, c, r.method, r.url, r.body, http.StatusNotFound, nil)
	}
	statusCall(t, f.viewerC, http.MethodGet, f.statusPagesURL()+"/"+page.Page.ID, nil, http.StatusOK, nil)
}

// TestStatusTargetKindIsAnEnum: the request's target kind is typed in the
// OpenAPI document, so the generated client knows its values (fix round 1,
// finding 9).
func TestStatusTargetKindIsAnEnum(t *testing.T) {
	raw, err := api.Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum []any `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := doc.Components.Schemas["StatusTargetBody"].Properties["kind"].Enum
	if fmt.Sprint(got) != "[host group check]" {
		t.Fatalf("StatusTargetBody.kind enum = %v", got)
	}
}
