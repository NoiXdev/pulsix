package api_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// TestMonitoringGroupHostKind (backlog 3.59) through the API: a selector
// naming host.kind previews and saves, and the fleet's group filter
// follows it; an unknown kind and another host. field are refused with a
// message saying why, on preview and save alike; the fleet's tag filter
// refuses a key under the reserved host. prefix instead of reading it as
// a tag in one half of its answer and as the field in the other.
func TestMonitoringGroupHostKind(t *testing.T) {
	f := newChecksFixture(t, "host-kind")
	if _, err := f.s.DB.Pool().Exec(db.WithOrgScope(context.Background(), f.orgID),
		`UPDATE hosts SET kind = 'client' WHERE id = $1`, f.dbHost); err != nil {
		t.Fatal(err)
	}

	resp := postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": "host.kind = client"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out previewOut
	decodeInto(t, resp, &out)
	if out.Count != 1 || out.Hosts[0].ID != f.dbHost.String() {
		t.Fatalf("preview host.kind = client = %+v, want only db-1", out)
	}

	g := f.createGroup(t, map[string]any{"name": "web servers", "selector": "role = web and host.kind = server"})
	if got := f.fleet(t, f.viewerC, "group="+g.ID).hostIDs(); !equalStrings(got, []string{f.web.String()}) {
		t.Fatalf("fleet group=%s hosts = %v, want only web-1", g.Name, got)
	}

	// A group stored before the host. prefix was reserved, naming a tag
	// under it: the fleet's group filter reads it leniently, as the
	// resolver does, instead of answering 500.
	scoped := db.WithOrgScope(context.Background(), f.orgID)
	if err := gen.New(f.s.DB.Pool()).InsertHostTag(scoped, gen.InsertHostTagParams{
		HostID: f.web, OrgID: f.orgID, Key: "host.name", Value: "legacy", Source: "manual",
	}); err != nil {
		t.Fatal(err)
	}
	legacy, err := checks.NewSQLStore(f.s.DB).Create(scoped, checks.Group{
		ID: uuid.Must(uuid.NewV7()), OrgID: f.orgID, Name: "legacy", Selector: "host.name = legacy",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.fleet(t, f.viewerC, "group="+legacy.ID.String()).hostIDs(); !equalStrings(got, []string{f.web.String()}) {
		t.Fatalf("fleet group=legacy hosts = %v, want only web-1", got)
	}

	for _, c := range []struct{ selector, want string }{
		{"host.kind = desktop", "server or client"},
		{"host.name = web-1", "only host.kind"},
	} {
		resp := postJSON(t, f.operatorC, f.groupsURL(), map[string]any{"name": "bad", "selector": c.selector})
		onSave := mustReadBody(t, resp)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(onSave, c.want) {
			t.Fatalf("create %q = %d %s, want 400 naming %q", c.selector, resp.StatusCode, onSave, c.want)
		}
		resp = postJSON(t, f.viewerC, f.groupsURL()+"/preview", map[string]any{"selector": c.selector})
		if onPreview := mustReadBody(t, resp); resp.StatusCode != http.StatusBadRequest || onPreview != onSave {
			t.Fatalf("preview %q = %d %s, want the save's refusal", c.selector, resp.StatusCode, onPreview)
		}
	}

	resp = requestJSON(t, f.viewerC, http.MethodGet, f.fleetURL("tag="+url.QueryEscape("host.kind=client")), nil)
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "reserved") {
		t.Fatalf("fleet tag=host.kind=client = %d %s, want 422 naming the reserved prefix", resp.StatusCode, body)
	}
	// Whitespace around the key would slip past a plain prefix check: the
	// selector's lexer skips it (the field), the roll-ups' tag lookup keeps
	// it (no tag). A key is a tag key's shape or refused.
	for _, raw := range []string{" host.kind=client", "\thost.kind", " role=web", "role =web"} {
		resp := requestJSON(t, f.viewerC, http.MethodGet, f.fleetURL("tag="+url.QueryEscape(raw)), nil)
		if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "key") {
			t.Fatalf("fleet tag=%q = %d %s, want 422 naming the key", raw, resp.StatusCode, body)
		}
	}
	// A value may still hold spaces.
	if resp := requestJSON(t, f.viewerC, http.MethodGet, f.fleetURL("tag="+url.QueryEscape("role=web tier")), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("fleet tag with a spaced value = %d, want 200", resp.StatusCode)
	}
}
