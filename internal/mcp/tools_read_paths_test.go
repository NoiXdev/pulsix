package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestListHostsFilters: the query, zone, managed and page filters reach the
// host list.
func TestListHostsFilters(t *testing.T) {
	f := newOrgFixture(t)
	cs := mustConnect(t, f.s, f.token)
	if _, err := f.s.Deps.Hosts.CreateHost(f.scoped, f.org, hosts.HostInput{Name: "laptop-7", Address: "10.0.0.9", ZoneID: f.zone}); err != nil {
		t.Fatal(err)
	}
	names := func(args map[string]any) []string {
		t.Helper()
		var out struct {
			Hosts []struct {
				Name string `json:"name"`
			} `json:"hosts"`
			NextCursor string `json:"next_cursor"`
		}
		callOK(t, cs, "list_hosts", args, &out)
		var got []string
		for _, h := range out.Hosts {
			got = append(got, h.Name)
		}
		return got
	}
	if got := names(map[string]any{"q": "laptop"}); len(got) != 1 || got[0] != "laptop-7" {
		t.Fatalf("q=laptop: %v", got)
	}
	if got := names(map[string]any{"managed": true, "zone_id": f.zone.String()}); len(got) != 1 || got[0] != "web-1" {
		t.Fatalf("managed in the zone: %v", got)
	}
	if got := names(map[string]any{"managed": false}); len(got) != 1 || got[0] != "laptop-7" {
		t.Fatalf("unmanaged: %v", got)
	}
	var page struct {
		Hosts      []json.RawMessage `json:"hosts"`
		NextCursor string            `json:"next_cursor"`
	}
	callOK(t, cs, "list_hosts", map[string]any{"limit": 1}, &page)
	if len(page.Hosts) != 1 || page.NextCursor == "" {
		t.Fatalf("first page of one: %d hosts, cursor %q", len(page.Hosts), page.NextCursor)
	}
	if got := names(map[string]any{"limit": 1, "cursor": page.NextCursor}); len(got) != 1 {
		t.Fatalf("second page: %v", got)
	}
}

// TestReadToolsRefuseUnknownTargets: a malformed id and an id the
// organization does not have are tool errors.
func TestReadToolsRefuseUnknownTargets(t *testing.T) {
	f := newOrgFixture(t)
	cs := mustConnect(t, f.s, f.token)
	unknown := uuid.NewString()
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"get_host_vars", map[string]any{"host_id": "nope"}, `"nope" is not a valid id`},
		{"get_host_vars", map[string]any{"host_id": unknown}, "not found"},
		{"get_host", map[string]any{"host_id": unknown}, "not found"},
		{"get_group", map[string]any{"group_id": unknown}, "not found"},
	} {
		text, isErr := call(t, cs, c.tool, c.args)
		if !isErr || !strings.Contains(strings.ToLower(text), c.want) {
			t.Errorf("%s(%v) = %v %q, want a tool error containing %q", c.tool, c.args, isErr, text, c.want)
		}
	}
}

// TestHostVarsKeepListValues: the secret unmasking walks into lists and
// leaves their plain items as they are.
func TestHostVarsKeepListValues(t *testing.T) {
	f := newOrgFixture(t)
	cs := mustConnect(t, f.s, f.token)
	g := f.group.String()
	callOK(t, cs, "set_group_schema", map[string]any{"group_id": g, "schema": map[string]any{"fields": []any{
		map[string]any{"name": "ports", "type": "list", "item": map[string]any{"name": "", "type": "int"}},
	}}}, nil)
	callOK(t, cs, "set_group_vars", map[string]any{"group_id": g, "vars": map[string]any{"ports": []any{80, 443}}}, nil)

	var out struct {
		Vars map[string]any `json:"vars"`
	}
	callOK(t, cs, "get_host_vars", map[string]any{"host_id": f.host.String()}, &out)
	ports, ok := out.Vars["ports"].([]any)
	if !ok || len(ports) != 2 {
		t.Fatalf("ports = %#v, want the two-item list", out.Vars["ports"])
	}
}

// TestListCredentialsOfAnOrganizationWithoutAny: an organization with no
// credentials lists an empty array, not null.
func TestListCredentialsOfAnOrganizationWithoutAny(t *testing.T) {
	s := newOrgFixture(t).s
	_, tok := s.OrgWithAssistantToken(t, tenancy.RoleOperator, tenancy.AreaCredentialsNames)
	cs := mustConnect(t, s, tok)
	text := callOK(t, cs, "list_credentials", nil, nil)
	var out map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if string(out["credentials"]) != "[]" {
		t.Fatalf("credentials = %s, want []", out["credentials"])
	}
}
