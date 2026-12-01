package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/safemd"
)

type incidentOut struct {
	Incident struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Status     string `json:"status"`
		Impact     string `json:"impact"`
		AlertID    string `json:"alert_id"`
		ResolvedAt string `json:"resolved_at"`
		Pages      []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"pages"`
		Components []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"components"`
		Updates []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			Body     string `json:"body"`
			BodyHTML string `json:"body_html"`
			First    bool   `json:"first"`
			EditedAt string `json:"edited_at"`
		} `json:"updates"`
	} `json:"incident"`
}

func (f checksFixture) incidentsURL() string {
	return f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/incidents"
}

// incidentPage creates a published page with a component on f.web and
// returns their ids.
func (f checksFixture) incidentPage(t *testing.T, slug string) (page, component string) {
	t.Helper()
	var p statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Acme " + slug, "slug": slug}, http.StatusCreated, &p)
	var c statusComponentOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL()+"/"+p.Page.ID+"/components",
		map[string]any{"display_name": "Website", "target": map[string]any{"kind": "host", "host_id": f.web.String()}}, http.StatusCreated, &c)
	statusCall(t, f.operatorC, http.MethodPut, f.statusPagesURL()+"/"+p.Page.ID, map[string]any{"name": "Acme " + slug, "slug": slug, "published": true}, http.StatusOK, nil)
	return p.Page.ID, c.Component.ID
}

// TestIncidentsAPI (plan 5B R15-R17): open from an alert with the
// suggested components, post, edit and delete updates, change and delete
// the incident; the preview and every update's HTML come from the public
// page's renderer; the public page shows the incident.
func TestIncidentsAPI(t *testing.T) {
	f := newChecksFixture(t, "inc-api")
	page, comp := f.incidentPage(t, "inc-api")
	alert := uuid.Must(uuid.NewV7())
	if _, err := f.s.DB.Pool().Exec(context.Background(), `INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at)
		VALUES ($1, $2, $3, 'tuple', 'cpu', 'usage', now(), 'crit', 'crit', now())`, alert, f.orgID, f.web); err != nil {
		t.Fatal(err)
	}

	var sug struct {
		PageIDs      []string `json:"page_ids"`
		ComponentIDs []string `json:"component_ids"`
	}
	statusCall(t, f.operatorC, http.MethodGet, f.incidentsURL()+"/suggest?alert_id="+alert.String(), nil, http.StatusOK, &sug)
	if len(sug.PageIDs) != 1 || sug.PageIDs[0] != page || len(sug.ComponentIDs) != 1 || sug.ComponentIDs[0] != comp {
		t.Fatalf("suggestion %+v", sug)
	}
	statusCall(t, f.operatorC, http.MethodGet, f.incidentsURL()+"/suggest?host_id="+f.web.String(), nil, http.StatusOK, &sug)
	if len(sug.ComponentIDs) != 1 {
		t.Fatalf("host suggestion %+v", sug)
	}
	statusCall(t, f.operatorC, http.MethodGet, f.incidentsURL()+"/suggest", nil, http.StatusUnprocessableEntity, nil)

	body := "We are **on it**.\n- [status](https://example.com)\n<script>x</script>"
	var prev struct {
		HTML string `json:"html"`
	}
	statusCall(t, f.operatorC, http.MethodPost, f.incidentsURL()+"/preview", map[string]any{"body": body}, http.StatusOK, &prev)
	if prev.HTML != safemd.Render(body) || !strings.Contains(prev.HTML, "<strong>on it</strong>") {
		t.Fatalf("preview %q", prev.HTML)
	}
	// The preview refuses what saving would (fix round 1, finding 10).
	statusCall(t, f.operatorC, http.MethodPost, f.incidentsURL()+"/preview", map[string]any{"body": strings.Repeat("ä", incidents.MaxBodyLen+1)}, http.StatusUnprocessableEntity, nil)
	statusCall(t, f.operatorC, http.MethodPost, f.incidentsURL()+"/preview", map[string]any{"body": strings.Repeat("ä", incidents.MaxBodyLen)}, http.StatusOK, nil)

	var inc incidentOut
	statusCall(t, f.operatorC, http.MethodPost, f.incidentsURL(), map[string]any{
		"title": "Website down", "impact": "outage", "status": "investigating", "body": body,
		"page_ids": sug.PageIDs, "component_ids": sug.ComponentIDs, "alert_id": alert.String(),
	}, http.StatusCreated, &inc)
	i := inc.Incident
	if i.Status != "investigating" || i.AlertID != alert.String() || len(i.Pages) != 1 || len(i.Components) != 1 || len(i.Updates) != 1 ||
		!i.Updates[0].First || i.Updates[0].BodyHTML != prev.HTML {
		t.Fatalf("created %+v", i)
	}
	incURL := f.incidentsURL() + "/" + i.ID

	// The public page shows it, raised banner and all.
	resp, err := f.s.HTTP.Client().Get(f.s.HTTP.URL + "/status/inc-api")
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	for _, want := range []string{"Website down", "<strong>on it</strong>", `class="banner s-outage"`, `class="marker"`} {
		if !strings.Contains(string(pub), want) {
			t.Fatalf("public page lacks %q", want)
		}
	}

	statusCall(t, f.operatorC, http.MethodPost, incURL+"/updates", map[string]any{"status": "resolved", "body": "Fixed."}, http.StatusCreated, &inc)
	if inc.Incident.Status != "resolved" || inc.Incident.ResolvedAt == "" || inc.Incident.Updates[0].Body != "Fixed." {
		t.Fatalf("resolved %+v", inc.Incident)
	}
	newest := inc.Incident.Updates[0].ID
	statusCall(t, f.operatorC, http.MethodPut, incURL+"/updates/"+newest, map[string]any{"body": "Fixed for good."}, http.StatusOK, &inc)
	if inc.Incident.Updates[0].Body != "Fixed for good." || inc.Incident.Updates[0].EditedAt == "" || inc.Incident.Updates[0].Status != "resolved" {
		t.Fatalf("edited %+v", inc.Incident.Updates[0])
	}
	first := inc.Incident.Updates[1].ID
	statusCall(t, f.operatorC, http.MethodDelete, incURL+"/updates/"+first, nil, http.StatusUnprocessableEntity, nil)
	inc = incidentOut{} // the answer leaves resolved_at out
	statusCall(t, f.operatorC, http.MethodDelete, incURL+"/updates/"+newest, nil, http.StatusOK, &inc)
	if inc.Incident.Status != "investigating" || inc.Incident.ResolvedAt != "" {
		t.Fatalf("after deleting the resolution %+v", inc.Incident)
	}

	statusCall(t, f.operatorC, http.MethodPut, incURL, map[string]any{"title": "Shop slow", "impact": "degraded", "page_ids": []string{page}}, http.StatusOK, &inc)
	if inc.Incident.Title != "Shop slow" || len(inc.Incident.Components) != 0 {
		t.Fatalf("changed %+v", inc.Incident)
	}
	statusCall(t, f.operatorC, http.MethodPut, incURL, map[string]any{"title": "x", "impact": "degraded", "page_ids": []string{}}, http.StatusUnprocessableEntity, nil)

	var list struct {
		Incidents []struct {
			ID string `json:"id"`
		} `json:"incidents"`
	}
	statusCall(t, f.viewerC, http.MethodGet, f.incidentsURL()+"?status=open&page_id="+page, nil, http.StatusOK, &list)
	if len(list.Incidents) != 1 || list.Incidents[0].ID != i.ID {
		t.Fatalf("list %+v", list)
	}
	statusCall(t, f.viewerC, http.MethodGet, f.incidentsURL()+"?status=resolved", nil, http.StatusOK, &list)
	if len(list.Incidents) != 0 {
		t.Fatalf("resolved list %+v", list)
	}
	statusCall(t, f.viewerC, http.MethodGet, incURL, nil, http.StatusOK, &inc)
	if inc.Incident.AlertID != alert.String() {
		t.Fatalf("a viewer reads alerts and sees the link: %+v", inc.Incident)
	}

	statusCall(t, f.operatorC, http.MethodDelete, incURL, nil, http.StatusOK, nil)
	statusCall(t, f.viewerC, http.MethodGet, incURL, nil, http.StatusNotFound, nil)

	// The audit keeps the public words an edit or a delete replaced
	// (fix round 1, finding 3).
	metas := map[string]string{}
	rows, err := f.s.DB.Pool().Query(context.Background(),
		`SELECT action, meta->>'previous_body' FROM audit_events WHERE org_id = $1 AND object_id = $2`, f.orgID, newest)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var action string
		var prev *string
		if err := rows.Scan(&action, &prev); err != nil {
			t.Fatal(err)
		}
		if prev != nil {
			metas[action] = *prev
		}
	}
	rows.Close()
	if metas["PUT editIncidentUpdate"] != "Fixed." || metas["DELETE deleteIncidentUpdate"] != "Fixed for good." {
		t.Fatalf("previous bodies in the audit = %v", metas)
	}
	actions := f.auditActionsFor(t, "incident", i.ID)
	if actions["POST createIncident"] != 1 || actions["PUT updateIncident"] != 1 || actions["DELETE deleteIncident"] != 1 {
		t.Fatalf("incident audit trail = %+v", actions)
	}
	if a := f.auditActionsFor(t, "incident_update", newest); a["PUT editIncidentUpdate"] != 1 || a["DELETE deleteIncidentUpdate"] != 1 {
		t.Fatalf("update audit trail = %+v", a)
	}
	if !f.activityHas(t, `opened incident "Website down" (investigating, outage) on 1 status pages`) {
		t.Fatal("opening is not audited")
	}
}

// TestIncidentRoutesPermissions: a viewer reads, writes nothing; a
// stranger does neither.
func TestIncidentRoutesPermissions(t *testing.T) {
	f := newChecksFixture(t, "inc-perms")
	page, _ := f.incidentPage(t, "inc-perms")
	var inc incidentOut
	statusCall(t, f.operatorC, http.MethodPost, f.incidentsURL(), map[string]any{
		"title": "x", "impact": "outage", "status": "investigating", "body": "b", "page_ids": []string{page},
	}, http.StatusCreated, &inc)
	incURL := f.incidentsURL() + "/" + inc.Incident.ID
	for _, u := range []string{f.incidentsURL(), incURL} {
		statusCall(t, f.viewerC, http.MethodGet, u, nil, http.StatusOK, nil)
		statusCall(t, f.stranger, http.MethodGet, u, nil, http.StatusForbidden, nil)
	}
	for _, w := range []struct {
		method, url string
		body        any
	}{
		{http.MethodPost, f.incidentsURL(), map[string]any{"title": "y", "impact": "outage", "status": "investigating", "body": "b", "page_ids": []string{page}}},
		{http.MethodPut, incURL, map[string]any{"title": "y", "impact": "outage", "page_ids": []string{page}}},
		{http.MethodDelete, incURL, nil},
		{http.MethodPost, incURL + "/updates", map[string]any{"status": "resolved", "body": "b"}},
		{http.MethodPut, incURL + "/updates/" + inc.Incident.Updates[0].ID, map[string]any{"body": "b"}},
		{http.MethodDelete, incURL + "/updates/" + inc.Incident.Updates[0].ID, nil},
		{http.MethodPost, f.incidentsURL() + "/preview", map[string]any{"body": "b"}},
		{http.MethodGet, f.incidentsURL() + "/suggest?host_id=" + f.web.String(), nil},
	} {
		statusCall(t, f.viewerC, w.method, w.url, w.body, http.StatusForbidden, nil)
		statusCall(t, f.stranger, w.method, w.url, w.body, http.StatusForbidden, nil)
	}
}
