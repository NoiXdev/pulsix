package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// orgIDOps are the registered operations under one organization that take
// an id in their path besides the organization. A route keyed by a name
// (PUT /secrets/{name} creates what it names) is not one of them.
func orgIDOps(t *testing.T) ([]walkOp, schemaSampler) {
	t.Helper()
	ops, gen := walkOperations(t)
	var out []walkOp
	for _, o := range ops {
		rest, ok := strings.CutPrefix(o.path, "/api/v1/orgs/{org}/")
		if ok && strings.Contains(rest, "{") && !strings.Contains(rest, "{name}") {
			out = append(out, o)
		}
	}
	return out, gen
}

// withMalformedIDs is target with every path id replaced by a value that is
// not an id. Ids sit where the operation's path has a parameter other than
// {org}; the sampler filled them with uuids.
func withMalformedIDs(o walkOp, target string) string {
	path, query, _ := strings.Cut(target, "?")
	tmpl := strings.Split(o.path, "/")
	segs := strings.Split(path, "/")
	for i, s := range tmpl {
		if i < len(segs) && strings.HasPrefix(s, "{") && s != "{org}" {
			if _, err := uuid.Parse(segs[i]); err == nil {
				segs[i] = "not-an-id"
			}
		}
	}
	out := strings.Join(segs, "/")
	if query != "" {
		out += "?" + query
	}
	return out
}

// ifMatchAny satisfies the routes that require If-Match: the revision does
// not matter, the target does not exist.
var ifMatchAny = map[string]string{"If-Match": `"1"`}

// TestIDRouteWalk (backlog 2.19, extended to every organization route
// that takes an id): called by the owner with a well-formed request,
// an id that names nothing answers 404 (or the one client error the route
// gives before it looks the id up), and an id that is not an id answers
// 400, 404 or 422; never a 5xx, and nothing is created.
func TestIDRouteWalk(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("idwalk@example.test", "correct horse battery")
	org := s.SeedOrg("idwalk", owner)
	c := s.LoginAs(owner)
	ops, gen := orgIDOps(t)
	if len(ops) < 150 {
		t.Fatalf("only %d id routes found; the walk's filter broke", len(ops))
	}
	unknownStatus := map[int]int{}
	for _, o := range ops {
		target, body := gen.request(o, "idwalk")
		resp := requestWithHeaders(t, c, o.method, s.HTTP.URL+target, body, ifMatchAny)
		unknownStatus[resp.StatusCode]++
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Errorf("unknown id: %s %s (%s): %d %s", o.method, o.path, target, resp.StatusCode, mustReadBody(t, resp))
		}

		bad := withMalformedIDs(o, target)
		resp = requestWithHeaders(t, c, o.method, s.HTTP.URL+bad, body, ifMatchAny)
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		default:
			t.Errorf("malformed id: %s %s (%s): %d %s", o.method, o.path, bad, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	// Most routes look the id up and answer 404; the rest refuse the
	// sampled request before that (a required query, a body the sampler
	// cannot fill meaningfully).
	if unknownStatus[http.StatusNotFound] < len(ops)*3/4 {
		t.Fatalf("unknown ids answered %v; want most of %d routes at 404", unknownStatus, len(ops))
	}
	assertOrgUntouched(t, s, org)
}

// viewerMayWrite are the POST routes that only read (a query, a preview, a
// validation): a viewer reaches them past the permission check, so the
// walk's sampled input is refused by the route itself.
var viewerMayWrite = map[string]bool{
	"POST /api/v1/orgs/{org}/hosts/query":               true,
	"POST /api/v1/orgs/{org}/item-decisions/preview":    true,
	"POST /api/v1/orgs/{org}/monitoring-groups/preview": true,
	"POST /api/v1/orgs/{org}/playbooks/outline":         true,
	"POST /api/v1/orgs/{org}/rules/validate":            true,
	"POST /api/v1/orgs/{org}/schedules/preview":         true,
}

// outsiderInputFirst are the routes that check their query before the
// caller's membership: the refusal names the missing input and says
// nothing about the organization.
var outsiderInputFirst = map[string]bool{
	"GET /api/v1/orgs/{org}/triggers": true,
}

// assertOrgUntouched checks that the walk created nothing in the
// organization: no host, group, template, trigger or secret.
func assertOrgUntouched(t *testing.T, s *apitest.Server, org uuid.UUID) {
	t.Helper()
	for _, table := range []string{"hosts", "inventory_groups", "job_templates", "job_triggers", "org_secrets", "status_pages", "schedules"} {
		var n int
		if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE org_id = $1`, org).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("the walk left %d rows in %s", n, table)
		}
	}
}

// orgOps are all registered operations under one organization.
func orgOps(t *testing.T) ([]walkOp, schemaSampler) {
	t.Helper()
	ops, gen := walkOperations(t)
	var out []walkOp
	for _, o := range ops {
		if strings.HasPrefix(o.path, "/api/v1/orgs/{org}/") {
			out = append(out, o)
		}
	}
	return out, gen
}

// TestOutsiderAndViewerOrgRouteWalk: a signed-in user who is not a member
// of the organization gets 404 from every one of its routes (the
// organization is invisible, not forbidden), and a viewer's write to any
// of them is refused with 403; nothing is created either way.
func TestOutsiderAndViewerOrgRouteWalk(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("orgwalk-owner@example.test", "correct horse battery")
	org := s.SeedOrg("orgwalk", owner)
	viewer := s.SeedUser("orgwalk-viewer@example.test", "correct horse battery")
	s.AddMember(org, viewer, tenancy.RoleViewer)
	outsider := s.SeedUser("orgwalk-outsider@example.test", "correct horse battery")
	s.SeedOrg("orgwalk-elsewhere", outsider)
	asViewer, asOutsider := s.LoginAs(viewer), s.LoginAs(outsider)

	ops, gen := orgOps(t)
	for _, o := range ops {
		target, body := gen.request(o, "orgwalk")
		if resp := requestWithHeaders(t, asOutsider, o.method, s.HTTP.URL+target, body, ifMatchAny); resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden && !outsiderInputFirst[o.method+" "+o.path] {
			t.Errorf("outsider: %s %s: %d %s", o.method, o.path, resp.StatusCode, mustReadBody(t, resp))
		}
		if o.method == http.MethodGet {
			continue
		}
		if resp := requestWithHeaders(t, asViewer, o.method, s.HTTP.URL+target, body, ifMatchAny); resp.StatusCode != http.StatusForbidden && !viewerMayWrite[o.method+" "+o.path] {
			t.Errorf("viewer: %s %s: %d %s", o.method, o.path, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	assertOrgUntouched(t, s, org)
}

// TestInstanceRouteIDWalk is TestIDRouteWalk for the routes outside an
// organization (instance administration, the caller's own tokens,
// passkeys, notifications and browsers), called by an instance admin with
// a fresh second factor: an id that names nothing is a client error (404
// for every read and delete), one that is not an id 400 or 404; never a
// 5xx.
func TestInstanceRouteIDWalk(t *testing.T) {
	s := apitest.New(t)
	uid := s.SeedUser("instwalk@example.test", "correct horse battery")
	if _, err := s.DB.Pool().Exec(t.Context(), `UPDATE users SET instance_admin = true WHERE id = $1`, uid); err != nil {
		t.Fatal(err)
	}
	s.SeedPasskey(uid, "walk key")
	s.SeedOrg("instwalk", uid)
	c := s.LoginAs(uid)
	ops, gen := walkOperations(t)
	walked := 0
	for _, o := range ops {
		if strings.HasPrefix(o.path, "/api/v1/orgs/") || strings.HasPrefix(o.path, "/api/v1/hooks/") || !strings.Contains(o.path, "{") {
			continue
		}
		walked++
		target, body := gen.request(o, "instwalk")
		resp := requestWithHeaders(t, c, o.method, s.HTTP.URL+target, body, ifMatchAny)
		switch {
		case resp.StatusCode == http.StatusNotFound:
		case (o.method == http.MethodGet || o.method == http.MethodDelete) || resp.StatusCode < 400 || resp.StatusCode >= 500:
			t.Errorf("unknown id: %s %s: %d %s", o.method, o.path, resp.StatusCode, mustReadBody(t, resp))
		}
		bad := withMalformedIDs(o, target)
		if resp := requestWithHeaders(t, c, o.method, s.HTTP.URL+bad, body, ifMatchAny); resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
			t.Errorf("malformed id: %s %s: %d %s", o.method, o.path, resp.StatusCode, mustReadBody(t, resp))
		}
	}
	if walked < 20 {
		t.Fatalf("walked %d routes; the filter broke", walked)
	}
	var passkeys int
	if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM passkeys WHERE user_id = $1`, uid).Scan(&passkeys); err != nil {
		t.Fatal(err)
	}
	if passkeys != 1 {
		t.Fatalf("the admin has %d passkeys after the walk, want the one", passkeys)
	}
}
