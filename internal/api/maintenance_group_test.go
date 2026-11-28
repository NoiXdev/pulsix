package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/rules"
)

// TestMonitoringGroupSilenceMutesItsHosts (backlog 4.13): a silence on a
// monitoring group, created through the API, mutes the alerts of the hosts
// its selector matches when the list is read — a host tagged out of the
// group is unmuted at once — and lists, reads back and shows on the
// calendar as a monitoring-group window.
func TestMonitoringGroupSilenceMutesItsHosts(t *testing.T) {
	f := newAlertFixture(t, "mg-silence")
	base := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug
	decode := func(resp *http.Response, v any) {
		t.Helper()
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	tag := func(host string, tags []map[string]string) {
		t.Helper()
		if resp := requestJSON(t, f.operatorC, http.MethodPut, base+"/hosts/"+host+"/tags", tags); resp.StatusCode != http.StatusOK {
			t.Fatalf("tag %s = %d %s", host, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	tag(f.hostA.String(), []map[string]string{{"key": "role", "value": "db"}})
	tag(f.hostB.String(), []map[string]string{{"key": "role", "value": "web"}})

	resp := requestJSON(t, f.operatorC, http.MethodPost, base+"/monitoring-groups", map[string]any{"name": "databases", "selector": "role=db"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var group struct {
		Group struct {
			ID string `json:"id"`
		} `json:"group"`
	}
	decode(resp, &group)

	now := time.Now().UTC()
	resp = requestJSON(t, f.operatorC, http.MethodPost, base+"/maintenance-windows", map[string]any{
		"name": "db silence", "target_kind": "monitoring_group", "target_id": group.Group.ID, "reason": "silence",
		"starts_at": now.Add(-time.Minute).Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339),
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create window = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var win struct {
		Window struct {
			ID         string `json:"id"`
			TargetKind string `json:"target_kind"`
			TargetID   string `json:"target_id"`
			TargetName string `json:"target_name"`
		} `json:"window"`
	}
	decode(resp, &win)
	if w := win.Window; w.TargetKind != "monitoring_group" || w.TargetID != group.Group.ID || w.TargetName != "databases" {
		t.Fatalf("window = %+v, want the databases group", w)
	}

	a := f.seedOpenAlert(t, f.hostA, tupleSubject(f.hostA, "cpu", "", "used_percent"), rules.StateCrit, now)
	b := f.seedOpenAlert(t, f.hostB, tupleSubject(f.hostB, "cpu", "", "used_percent"), rules.StateCrit, now)
	muted := func() map[string]string {
		t.Helper()
		resp := requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL(""), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("list = %d %s", resp.StatusCode, mustReadBody(t, resp))
		}
		var list struct {
			Alerts []struct {
				ID           string `json:"id"`
				Muted        bool   `json:"muted"`
				MuteReason   string `json:"mute_reason"`
				MuteWindowID string `json:"mute_window_id"`
			} `json:"alerts"`
		}
		decode(resp, &list)
		out := map[string]string{}
		for _, r := range list.Alerts {
			if r.Muted {
				out[r.ID] = r.MuteReason + ":" + r.MuteWindowID
			}
		}
		return out
	}
	// filtered reads ?muted=<want> in page mode (the filter runs in the
	// query and total is exact) and in cursor mode, and returns the ids
	// both answer, failing when they disagree.
	filtered := func(want string) []string {
		t.Helper()
		resp := requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("?state=open&muted="+want+"&page=1"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("muted=%s page = %d %s", want, resp.StatusCode, mustReadBody(t, resp))
		}
		var page struct {
			Alerts []struct {
				ID    string `json:"id"`
				Muted bool   `json:"muted"`
			} `json:"alerts"`
			Total *int `json:"total"`
		}
		decode(resp, &page)
		ids := make([]string, len(page.Alerts))
		for i, r := range page.Alerts {
			ids[i] = r.ID
			if r.Muted != (want == "true") {
				t.Fatalf("muted=%s row %s labelled muted=%v", want, r.ID, r.Muted)
			}
		}
		if page.Total == nil || *page.Total != len(ids) {
			t.Fatalf("muted=%s total = %v for %d rows", want, page.Total, len(ids))
		}
		resp = requestJSON(t, f.viewerC, http.MethodGet, f.alertsURL("?state=open&muted="+want), nil)
		var cursor struct {
			Alerts []struct {
				ID string `json:"id"`
			} `json:"alerts"`
		}
		decode(resp, &cursor)
		if len(cursor.Alerts) != len(ids) || (len(ids) == 1 && cursor.Alerts[0].ID != ids[0]) {
			t.Fatalf("muted=%s: page mode %v, cursor mode %+v", want, ids, cursor.Alerts)
		}
		return ids
	}

	got := muted()
	if got[a.String()] != "silence:"+win.Window.ID || len(got) != 1 {
		t.Fatalf("muted = %v, want only %s, silenced by %s", got, a, win.Window.ID)
	}
	if ids := filtered("true"); len(ids) != 1 || ids[0] != a.String() {
		t.Fatalf("muted=true = %v, want only %s", ids, a)
	}
	if ids := filtered("false"); len(ids) != 1 || ids[0] != b.String() {
		t.Fatalf("muted=false = %v, want only %s", ids, b)
	}

	// Membership is read when the alert is judged: the selector moves with
	// the tags.
	tag(f.hostA.String(), nil)
	tag(f.hostB.String(), []map[string]string{{"key": "role", "value": "db"}})
	got = muted()
	if got[b.String()] == "" || len(got) != 1 {
		t.Fatalf("after retagging, muted = %v, want only %s", got, b)
	}
	if ids := filtered("true"); len(ids) != 1 || ids[0] != b.String() {
		t.Fatalf("after retagging, muted=true = %v, want only %s", ids, b)
	}
	if ids := filtered("false"); len(ids) != 1 || ids[0] != a.String() {
		t.Fatalf("after retagging, muted=false = %v, want only %s", ids, a)
	}

	cal := requestJSON(t, f.viewerC, http.MethodGet, base+"/calendar?from="+now.Add(-time.Hour).Format(time.RFC3339)+"&to="+now.Add(2*time.Hour).Format(time.RFC3339), nil)
	if body := mustReadBody(t, cal); cal.StatusCode != http.StatusOK || !strings.Contains(body, `"target_kind":"monitoring_group"`) {
		t.Fatalf("calendar = %d %s", cal.StatusCode, body)
	}
}

// TestMonitoringGroupWindowNeedsAGroupOfItsOrganization: a window naming
// another organization's monitoring group, or none, is refused.
func TestMonitoringGroupWindowNeedsAGroupOfItsOrganization(t *testing.T) {
	f := newAlertFixture(t, "mg-window-org")
	other := newAlertFixture(t, "mg-window-other")
	resp := requestJSON(t, other.operatorC, http.MethodPost, other.s.HTTP.URL+"/api/v1/orgs/"+other.orgSlug+"/monitoring-groups",
		map[string]any{"name": "theirs", "selector": "role=db"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create group = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var group struct {
		Group struct {
			ID string `json:"id"`
		} `json:"group"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&group); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for name, body := range map[string]map[string]any{
		"another organization's group": {"target_id": group.Group.ID},
		"no group":                     {},
	} {
		body["name"], body["target_kind"] = "w", "monitoring_group"
		body["starts_at"], body["ends_at"] = now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)
		resp := requestJSON(t, f.operatorC, http.MethodPost, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/maintenance-windows", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, resp.StatusCode, mustReadBody(t, resp))
		}
	}
}
