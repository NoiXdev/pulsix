package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/mcp"
	"github.com/noixdev/pulsix/internal/tenancy"
)

type catalogueBody struct {
	AssistantEnabled     bool   `json:"assistant_enabled"`
	Role                 string `json:"role"`
	EndpointPath         string `json:"endpoint_path"`
	PersonalEndpointPath string `json:"personal_endpoint_path"`
	Tools                []struct {
		Name             string   `json:"name"`
		Title            string   `json:"title"`
		Description      string   `json:"description"`
		ReadOnly         bool     `json:"read_only"`
		Destructive      bool     `json:"destructive"`
		Area             string   `json:"area"`
		Permissions      []string `json:"permissions"`
		MinimumRole      string   `json:"minimum_role"`
		ExtraPermissions []string `json:"extra_permissions"`
		PersonalOnly     bool     `json:"personal_only"`
		Available        bool     `json:"available"`
		Inputs           []struct {
			Name        string `json:"name"`
			Type        string `json:"type"`
			Description string `json:"description"`
			Required    bool   `json:"required"`
		} `json:"inputs"`
	} `json:"tools"`
}

func readCatalogue(t *testing.T, c *http.Client, url string) catalogueBody {
	t.Helper()
	resp := requestJSON(t, c, http.MethodGet, url, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out catalogueBody
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAssistantToolCatalogue (backlog 2.153): every member reads the whole
// catalogue, generated from the registry; the tools the member's role
// cannot use are marked, an extra permission counts, and the answer names
// the switch and the endpoint paths.
func TestAssistantToolCatalogue(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("cat-owner@example.test", "correct horse battery")
	org := s.SeedOrg("cat-org", owner)
	viewer := s.SeedUser("cat-viewer@example.test", "correct horse battery")
	s.AddMember(org, viewer, tenancy.RoleViewer)
	url := s.HTTP.URL + "/api/v1/orgs/cat-org/assistant/tools"

	want, err := mcp.Catalogue(context.Background(), tenancy.RoleOwner, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.SetAssistantEnabled(t, org, false)
	got := readCatalogue(t, s.LoginAs(viewer), url)
	if got.AssistantEnabled || got.Role != "viewer" || got.EndpointPath != "/api/mcp" || got.PersonalEndpointPath != "/api/mcp/o/cat-org" {
		t.Fatalf("header = enabled %v role %q paths %q %q", got.AssistantEnabled, got.Role, got.EndpointPath, got.PersonalEndpointPath)
	}
	var names, wantNames []string
	for _, tl := range got.Tools {
		names = append(names, tl.Name)
	}
	for _, tl := range want {
		wantNames = append(wantNames, tl.Name)
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("tools = %v\nwant %v", names, wantNames)
	}
	by := map[string]int{}
	for i, tl := range got.Tools {
		by[tl.Name] = i
	}
	hosts := got.Tools[by["list_hosts"]]
	if !hosts.Available || !hosts.ReadOnly || hosts.Area != "inventory.read" || hosts.MinimumRole != "viewer" || hosts.Description == "" {
		t.Errorf("list_hosts = %+v", hosts)
	}
	add := got.Tools[by["add_monitoring_group_host"]]
	if add.Available || add.MinimumRole != "operator" || len(add.Inputs) != 2 || !add.Inputs[0].Required || add.Inputs[0].Name != "monitoring_group_id" {
		t.Errorf("add_monitoring_group_host for a viewer = %+v", add)
	}
	reject := got.Tools[by["reject_device"]]
	if reject.Available || !reject.Destructive || !reject.PersonalOnly || !slices.Equal(reject.ExtraPermissions, []string{"devices.approve"}) {
		t.Errorf("reject_device for a viewer = %+v", reject)
	}

	// The member's extra permission makes the device tools available.
	if _, err := s.Deps.Tenancy.SetExtraPermissions(db.WithOrgScope(context.Background(), org), org, tenancy.RoleOwner, viewer, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	s.SetAssistantEnabled(t, org, true)
	got = readCatalogue(t, s.LoginAs(viewer), url)
	if !got.AssistantEnabled {
		t.Error("switch on, catalogue says off")
	}
	for i, tl := range got.Tools {
		by[tl.Name] = i
	}
	if !got.Tools[by["approve_device"]].Available || got.Tools[by["add_monitoring_group_host"]].Available {
		t.Errorf("with the extra: approve_device %v, add_monitoring_group_host %v", got.Tools[by["approve_device"]].Available, got.Tools[by["add_monitoring_group_host"]].Available)
	}
}

// TestAssistantToolCatalogueAccess: members read it, an outsider does not.
func TestAssistantToolCatalogueAccess(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("cat-acc-owner@example.test", "correct horse battery")
	s.SeedOrg("cat-acc-org", owner)
	outsider := s.SeedUser("cat-acc-out@example.test", "correct horse battery")
	url := s.HTTP.URL + "/api/v1/orgs/cat-acc-org/assistant/tools"
	if resp := requestJSON(t, s.LoginAs(outsider), http.MethodGet, url, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("outsider GET = %d, want 403", resp.StatusCode)
	}
	if got := readCatalogue(t, s.LoginAs(owner), url); got.Role != "owner" || len(got.Tools) == 0 {
		t.Fatalf("owner: role %q, %d tools", got.Role, len(got.Tools))
	}
}

// TestAssistantToolCatalogueTokens (fix round 1): an API token reads the
// catalogue like its owner; an assistant token is refused, both outside
// the assistant endpoint and through it (no area grants org.settings.read).
func TestAssistantToolCatalogueTokens(t *testing.T) {
	s := apitest.New(t)
	org, tok := s.OrgWithToken(t)
	path := "/api/v1/orgs/" + org.String() + "/assistant/tools"
	resp := s.Get(t, tok, path)
	if resp.Code != http.StatusOK {
		t.Fatalf("API token GET = %d %s", resp.Code, resp.Body)
	}
	var got catalogueBody
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Role != "owner" || len(got.Tools) == 0 {
		t.Fatalf("API token: role %q, %d tools", got.Role, len(got.Tools))
	}

	var areas []tenancy.Area
	for _, a := range tenancy.Areas() {
		if !tenancy.PersonalOnlyArea(a) {
			areas = append(areas, a)
		}
	}
	aorg, atok := s.OrgWithAssistantToken(t, tenancy.RoleOwner, areas...)
	apath := "/api/v1/orgs/" + aorg.String() + "/assistant/tools"
	if resp := s.Get(t, atok, apath); resp.Code != http.StatusForbidden && resp.Code != http.StatusUnauthorized {
		t.Fatalf("assistant token outside the endpoint = %d %s, want a refusal", resp.Code, resp.Body)
	}
	if resp := s.AssistantDo(t, http.MethodGet, atok, apath, "", nil); resp.Code != http.StatusForbidden {
		t.Fatalf("assistant token through the endpoint = %d %s, want 403", resp.Code, resp.Body)
	}
}
