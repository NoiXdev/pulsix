package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/tenancy"
)

var monitoringWriteTools = []string{"add_monitoring_group_host", "exclude_monitoring_group_host", "remove_monitoring_group_entry"}

// TestMonitoringWriteListsEntryTools: monitoring.write lists the entry tools
// next to the monitoring reads; alerts.handle and monitoring.read do not.
func TestMonitoringWriteListsEntryTools(t *testing.T) {
	cases := []struct {
		area tenancy.Area
		want bool
	}{
		{tenancy.AreaMonitoringWrite, true},
		{tenancy.AreaAlertsHandle, false},
		{tenancy.AreaMonitoringRead, false},
	}
	for _, tc := range cases {
		f := newOrgFixture(t, tc.area)
		names := toolNames(t, mustConnect(t, f.s, f.token))
		for _, n := range monitoringWriteTools {
			if names[n] != tc.want {
				t.Errorf("%s with %s listed = %v, want %v", n, tc.area, names[n], tc.want)
			}
		}
		if tc.area == tenancy.AreaMonitoringWrite {
			for _, n := range monitoringReadTools {
				if !names[n] {
					t.Errorf("%s is not listed for monitoring.write", n)
				}
			}
		}
	}
}

// groupSources reads the group's listed hosts as host id → source.
func groupSources(t *testing.T, f orgFixture, group string) map[string]string {
	t.Helper()
	var out struct {
		Hosts []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(f.ownerJSON(t, http.MethodGet, "/monitoring-groups/"+group+"/members", nil), &out); err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, h := range out.Hosts {
		m[h.ID] = h.Source
	}
	return m
}

// TestAssistantMonitoringGroupEntries: the three entry tools write what the
// GUI's actions write, through the same route, audited with the token as
// the actor; a second add changes nothing, and removing an entry that is
// not there is refused.
func TestAssistantMonitoringGroupEntries(t *testing.T) {
	f := newOrgFixture(t, tenancy.AreaMonitoringWrite)
	var grp struct {
		ID    string `json:"id"`
		Group struct {
			ID string `json:"id"`
		} `json:"group"`
	}
	if err := json.Unmarshal(f.ownerJSON(t, http.MethodPost, "/monitoring-groups", map[string]any{"name": "db-tier", "selector": "role=db"}), &grp); err != nil {
		t.Fatal(err)
	}
	group := firstNonEmpty(grp.ID, grp.Group.ID)
	host := f.host.String()
	args := map[string]any{"monitoring_group_id": group, "host_id": host}
	cs := mustConnect(t, f.s, f.token)

	text := callOK(t, cs, "add_monitoring_group_host", args, nil)
	if !strings.Contains(text, `"mode":"added"`) {
		t.Fatalf("add answered %s", text)
	}
	if got := groupSources(t, f, group)[host]; got != "added" {
		t.Fatalf("after add: source %q", got)
	}
	callOK(t, cs, "add_monitoring_group_host", args, nil) // the same mode again: no change, no event
	callOK(t, cs, "exclude_monitoring_group_host", args, nil)
	if got := groupSources(t, f, group)[host]; got != "excluded" {
		t.Fatalf("after exclude: source %q", got)
	}
	callOK(t, cs, "remove_monitoring_group_entry", args, nil)
	if got, listed := groupSources(t, f, group)[host]; listed {
		t.Fatalf("after remove: still listed as %q (the selector does not match it)", got)
	}
	if text, isErr := call(t, cs, "remove_monitoring_group_entry", args); !isErr || !strings.Contains(strings.ToLower(text), "not found") {
		t.Fatalf("second remove = %v %s, want not found", isErr, text)
	}
	if text, isErr := call(t, cs, "add_monitoring_group_host", map[string]any{"monitoring_group_id": "../../hosts", "host_id": host}); !isErr || !strings.Contains(text, "not a valid id") {
		t.Fatalf("path argument = %v %s", isErr, text)
	}

	// Audited as the route audits them, with the token as the actor.
	rows, err := f.s.DB.Pool().Query(context.Background(),
		`SELECT action, summary, actor_token_id IS NOT NULL FROM audit_events WHERE org_id = $1 AND object_type = 'monitoring_group' AND action LIKE '%MonitoringGroupMember' ORDER BY id`, f.org)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, summary string
		var byToken bool
		if err := rows.Scan(&action, &summary, &byToken); err != nil {
			t.Fatal(err)
		}
		if !byToken {
			t.Errorf("%s %q does not name the token", action, summary)
		}
		got = append(got, action)
	}
	want := []string{"PUT setMonitoringGroupMember", "PUT setMonitoringGroupMember", "DELETE removeMonitoringGroupMember"}
	if !slices.Equal(got, want) {
		t.Fatalf("audit = %v, want %v", got, want)
	}
}
