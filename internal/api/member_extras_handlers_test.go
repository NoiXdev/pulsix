package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// The extra permissions routes (backlog 3.137a): the member list shows each
// member's extras, and PUT …/extra-permissions replaces them, audited.

func extrasPath(s *apitest.Server, slug string, user uuid.UUID) string {
	return s.HTTP.URL + "/api/v1/orgs/" + slug + "/members/" + user.String() + "/extra-permissions"
}

func listedExtras(t *testing.T, s *apitest.Server, c *http.Client, slug string, user uuid.UUID) []string {
	t.Helper()
	resp := requestJSON(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/orgs/"+slug+"/members", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list members: status %d, body %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var listed struct {
		Members []memberDTO `json:"members"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	for _, m := range listed.Members {
		if m.UserID == user.String() {
			if m.ExtraPermissions == nil {
				t.Fatalf("member %s has no extra_permissions field", m.Email)
			}
			return *m.ExtraPermissions
		}
	}
	t.Fatalf("member %s not listed", user)
	return nil
}

// extrasAudit returns the summaries and meta of every setMemberExtraPermissions
// event on user, and whether each names actor in org.
func extrasAudit(t *testing.T, s *apitest.Server, org, actor, user uuid.UUID) (int, bool, string) {
	t.Helper()
	var (
		n     int
		match *bool
		trail string
	)
	if err := s.DB.Pool().QueryRow(t.Context(),
		`SELECT count(*), bool_and(org_id = $1 AND actor_id = $2 AND object_type = 'member' AND object_id = $3::text),
		        coalesce(string_agg(summary || ' ' || meta::text, ' '), '')
		   FROM audit_events WHERE action = 'PUT setMemberExtraPermissions' AND object_id = $3::text`, org, actor, user).Scan(&n, &match, &trail); err != nil {
		t.Fatal(err)
	}
	return n, match != nil && *match, trail
}

func TestMemberExtraPermissionsSetListAndAudit(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("extras-owner@example.test", "correct horse battery")
	org := s.SeedOrg("extras-org", owner)
	member := s.SeedUser("extras-member@example.test", "correct horse battery")
	s.AddMember(org, member, tenancy.RoleViewer)
	c := s.LoginAs(owner)

	if got := listedExtras(t, s, c, "extras-org", member); len(got) != 0 {
		t.Fatalf("extras before any grant = %v, want []", got)
	}

	resp := requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-org", member), map[string]any{"extra_permissions": []string{"devices.approve", "devices.approve"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant: status %d, body %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var out struct {
		ExtraPermissions []string `json:"extra_permissions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(out.ExtraPermissions, []string{"devices.approve"}) {
		t.Fatalf("grant answered %v", out.ExtraPermissions)
	}
	if got := listedExtras(t, s, c, "extras-org", member); !slices.Equal(got, []string{"devices.approve"}) {
		t.Fatalf("listed extras = %v", got)
	}
	n, match, trail := extrasAudit(t, s, org, owner, member)
	if n != 1 || !match || !strings.Contains(trail, "granted devices.approve") {
		t.Fatalf("after grant: %d events, match %v, trail %q", n, match, trail)
	}

	// The same set again changes nothing and records nothing.
	resp = requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-org", member), map[string]any{"extra_permissions": []string{"devices.approve"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant again: status %d", resp.StatusCode)
	}
	if n, _, _ := extrasAudit(t, s, org, owner, member); n != 1 {
		t.Fatalf("an unchanged set was audited: %d events", n)
	}

	resp = requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-org", member), map[string]any{"extra_permissions": []string{}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke: status %d, body %s", resp.StatusCode, mustReadBody(t, resp))
	}
	if got := listedExtras(t, s, c, "extras-org", member); len(got) != 0 {
		t.Fatalf("extras after revoke = %v", got)
	}
	n, match, trail = extrasAudit(t, s, org, owner, member)
	if n != 2 || !match || !strings.Contains(trail, "revoked devices.approve") {
		t.Fatalf("after revoke: %d events, match %v, trail %q", n, match, trail)
	}
}

func TestMemberExtraPermissionsRefusals(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("extras-ref-owner@example.test", "correct horse battery")
	org := s.SeedOrg("extras-ref-org", owner)
	operator := s.SeedUser("extras-ref-operator@example.test", "correct horse battery")
	s.AddMember(org, operator, tenancy.RoleOperator)
	member := s.SeedUser("extras-ref-member@example.test", "correct horse battery")
	s.AddMember(org, member, tenancy.RoleViewer)
	stranger := s.SeedUser("extras-ref-stranger@example.test", "correct horse battery")
	c := s.LoginAs(owner)
	grant := map[string]any{"extra_permissions": []string{"devices.approve"}}

	cases := []struct {
		name   string
		client *http.Client
		user   string
		body   map[string]any
		want   int
	}{
		{"not grantable", c, member.String(), map[string]any{"extra_permissions": []string{"hosts.write"}}, http.StatusUnprocessableEntity},
		{"unknown name", c, member.String(), map[string]any{"extra_permissions": []string{"bogus"}}, http.StatusUnprocessableEntity},
		{"missing body field", c, member.String(), map[string]any{}, http.StatusUnprocessableEntity},
		{"null list", c, member.String(), map[string]any{"extra_permissions": nil}, http.StatusUnprocessableEntity},
		{"not a member", c, stranger.String(), grant, http.StatusNotFound},
		{"malformed user id", c, "not-a-uuid", grant, http.StatusBadRequest},
		{"operator lacks members.manage", s.LoginAs(operator), member.String(), grant, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := requestJSON(t, tc.client, http.MethodPut, s.HTTP.URL+"/api/v1/orgs/extras-ref-org/members/"+tc.user+"/extra-permissions", tc.body)
			if resp.StatusCode != tc.want {
				t.Fatalf("status %d, want %d, body %s", resp.StatusCode, tc.want, mustReadBody(t, resp))
			}
		})
	}
	if got := listedExtras(t, s, c, "extras-ref-org", member); len(got) != 0 {
		t.Fatalf("a refused request changed the extras: %v", got)
	}
}

// TestSetMemberExtrasRequiresInteractiveSession: like a role change, setting
// extras is not open to a bearer token, even an owner's with members.manage.
func TestSetMemberExtrasRequiresInteractiveSession(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("extras-tok-owner@example.test", "correct horse battery")
	org := s.SeedOrg("extras-tok-org", owner)
	member := s.SeedUser("extras-tok-member@example.test", "correct horse battery")
	s.AddMember(org, member, tenancy.RoleViewer)
	plain, _, err := s.Deps.Tokens.Create(context.Background(), owner, org, "ci", "owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := bearerRequestJSON(t, s, http.MethodPut, "/api/v1/orgs/extras-tok-org/members/"+member.String()+"/extra-permissions", plain,
		map[string]any{"extra_permissions": []string{"devices.approve"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bearer token: status %d, want 403, body %s", resp.StatusCode, mustReadBody(t, resp))
	}
	_, personal := s.PersonalToken(t, owner, map[uuid.UUID]tenancy.Role{org: tenancy.RoleOwner})
	resp = bearerRequestJSON(t, s, http.MethodPut, "/api/v1/orgs/extras-tok-org/members/"+member.String()+"/extra-permissions", personal,
		map[string]any{"extra_permissions": []string{"devices.approve"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("personal token: status %d, want 403, body %s", resp.StatusCode, mustReadBody(t, resp))
	}
}

// TestRemovedMemberLosesExtras: removing a member through the API removes
// their extras; added back, they have none.
func TestRemovedMemberLosesExtras(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("extras-rm-owner@example.test", "correct horse battery")
	org := s.SeedOrg("extras-rm-org", owner)
	member := s.SeedUser("extras-rm-member@example.test", "correct horse battery")
	s.AddMember(org, member, tenancy.RoleViewer)
	c := s.LoginAs(owner)
	resp := requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-rm-org", member), map[string]any{"extra_permissions": []string{"devices.approve"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant: status %d", resp.StatusCode)
	}
	resp = requestJSON(t, c, http.MethodDelete, s.HTTP.URL+"/api/v1/orgs/extras-rm-org/members/"+member.String(), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove: status %d", resp.StatusCode)
	}
	s.AddMember(org, member, tenancy.RoleViewer)
	if got := listedExtras(t, s, c, "extras-rm-org", member); len(got) != 0 {
		t.Fatalf("extras after removal and re-adding = %v", got)
	}
}

// TestMemberExtraPermissionsInRole: an extra the member's role already
// holds is refused with a 422 naming it, and a promotion to a role that
// holds a stored extra drops it (ruling R13).
func TestMemberExtraPermissionsInRole(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("extras-r13-owner@example.test", "correct horse battery")
	org := s.SeedOrg("extras-r13-org", owner)
	operator := s.SeedUser("extras-r13-operator@example.test", "correct horse battery")
	s.AddMember(org, operator, tenancy.RoleOperator)
	viewer := s.SeedUser("extras-r13-viewer@example.test", "correct horse battery")
	s.AddMember(org, viewer, tenancy.RoleViewer)
	c := s.LoginAs(owner)
	grant := map[string]any{"extra_permissions": []string{"devices.approve"}}

	resp := requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-r13-org", operator), grant)
	if body := mustReadBody(t, resp); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "devices.approve") {
		t.Fatalf("extra in the role: status %d, body %s; want 422 naming devices.approve", resp.StatusCode, body)
	}
	if got := listedExtras(t, s, c, "extras-r13-org", operator); len(got) != 0 {
		t.Fatalf("a refused extra was stored: %v", got)
	}

	resp = requestJSON(t, c, http.MethodPut, extrasPath(s, "extras-r13-org", viewer), grant)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("grant to a viewer: status %d", resp.StatusCode)
	}
	resp = requestJSON(t, c, http.MethodPatch, s.HTTP.URL+"/api/v1/orgs/extras-r13-org/members/"+viewer.String(), map[string]any{"role": "operator"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("promote: status %d", resp.StatusCode)
	}
	if got := listedExtras(t, s, c, "extras-r13-org", viewer); len(got) != 0 {
		t.Fatalf("extras after promotion to a role that holds them = %v", got)
	}
	// The role change's event names the extra it dropped.
	var trail string
	if err := s.DB.Pool().QueryRow(t.Context(),
		`SELECT summary || ' ' || meta::text FROM audit_events
		  WHERE action = 'PATCH changeMemberRole' AND object_id = $1::text AND org_id = $2
		  ORDER BY at LIMIT 1`, viewer, org).Scan(&trail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(trail, "dropped extra permissions devices.approve") || !strings.Contains(trail, `"dropped_extra_permissions": ["devices.approve"]`) {
		t.Fatalf("changeMemberRole event = %q, want it to name the dropped extra", trail)
	}
	resp = requestJSON(t, c, http.MethodPatch, s.HTTP.URL+"/api/v1/orgs/extras-r13-org/members/"+viewer.String(), map[string]any{"role": "viewer"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("demote: status %d", resp.StatusCode)
	}
	if got := listedExtras(t, s, c, "extras-r13-org", viewer); len(got) != 0 {
		t.Fatalf("the demotion brought a dropped extra back: %v", got)
	}
}
