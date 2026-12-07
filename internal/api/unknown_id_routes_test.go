package api_test

import (
	"io"
	"net/http"
	"sort"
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

// walkCall sends one walk request and returns its status and body,
// draining and closing the response at once: a walk sends hundreds, and a
// body left open holds its connection until the test ends.
func walkCall(t *testing.T, c *http.Client, method, url string, body any) (int, string) {
	t.Helper()
	resp := requestWithHeaders(t, c, method, url, body, ifMatchAny)
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("%s %s: read the answer: %v", method, url, err)
	}
	return resp.StatusCode, string(b)
}

// unknownIDStatus are the answers the product gives an owner for an id
// that names nothing: 404 from the routes that look the id up, 400 and 422
// from the routes that refuse the walk's sampled query or body first.
// Anything else, 401 and 403 above all, is a regression.
var unknownIDStatus = map[int]bool{http.StatusBadRequest: true, http.StatusNotFound: true, http.StatusUnprocessableEntity: true}

// allowed is an allow-listed route's expected answer and why it is allowed.
type allowed struct {
	status int
	reason string
}

// viewerMayWrite are the POST routes a viewer reaches past the permission
// check because they only read; the walk's sampled input is refused by the
// route itself, with the status pinned here.
var viewerMayWrite = map[string]allowed{
	"POST /api/v1/orgs/{org}/hosts/query":               {http.StatusUnprocessableEntity, "hosts.read; QueryHosts reads the inventory, persists nothing"},
	"POST /api/v1/orgs/{org}/item-decisions/preview":    {http.StatusUnprocessableEntity, "checks.read; Items.Preview only reads the host's or organization's items"},
	"POST /api/v1/orgs/{org}/monitoring-groups/preview": {http.StatusBadRequest, "checks.read; PreviewPlaced lists the groups and expands in memory"},
	"POST /api/v1/orgs/{org}/playbooks/outline":         {http.StatusUnprocessableEntity, "playbooks.read; a pure parse of the posted text"},
	"POST /api/v1/orgs/{org}/rules/validate":            {http.StatusUnprocessableEntity, "checks.read; Rules.Check, never Create"},
	"POST /api/v1/orgs/{org}/schedules/preview":         {http.StatusBadRequest, "templates.read; Schedules.Preview computes the next runs, writes nothing"},
}

// outsiderInputFirst are the routes that refuse their query before they
// look at the caller's membership, with the status pinned here.
var outsiderInputFirst = map[string]allowed{
	"GET /api/v1/orgs/{org}/triggers": {http.StatusBadRequest, "a missing template_id or repo_id is refused before requireOrg; it reads nothing"},
}

// assertListed fails for an allow-list entry that names no registered
// operation: a renamed or removed route leaves a stale entry behind.
func assertListed(t *testing.T, name string, list map[string]allowed, ops []walkOp) {
	t.Helper()
	known := map[string]bool{}
	for _, o := range ops {
		known[o.method+" "+o.path] = true
	}
	for key := range list {
		if !known[key] {
			t.Errorf("%s lists %q, which is not a registered operation: remove it", name, key)
		}
	}
}

// TestIDRouteWalk (backlog 2.19, extended to every organization route
// that takes an id): called by the owner with a well-formed request, an id
// that names nothing answers 404, or the 400 or 422 a route gives the
// sampled request before it looks the id up; an id that is not an id
// answers 400, 404 or 422; never anything else, and no row of the
// organization changes.
func TestIDRouteWalk(t *testing.T) {
	s := apitest.New(t)
	owner := s.SeedUser("idwalk@example.test", "correct horse battery")
	org := s.SeedOrg("idwalk", owner)
	c := s.LoginAs(owner)
	ops, gen := orgIDOps(t)
	if len(ops) < 150 {
		t.Fatalf("only %d id routes found; the walk's filter broke", len(ops))
	}
	before := orgRowCounts(t, s, org)
	var not404 []string
	for _, o := range ops {
		target, body := gen.request(o, "idwalk")
		code, text := walkCall(t, c, o.method, s.HTTP.URL+target, body)
		if !unknownIDStatus[code] {
			t.Errorf("unknown id: %s %s (%s): %d %s", o.method, o.path, target, code, text)
		}
		if code != http.StatusNotFound {
			not404 = append(not404, o.method+" "+o.path+": "+http.StatusText(code))
		}

		bad := withMalformedIDs(o, target)
		code, text = walkCall(t, c, o.method, s.HTTP.URL+bad, body)
		switch code {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		default:
			t.Errorf("malformed id: %s %s (%s): %d %s", o.method, o.path, bad, code, text)
		}
	}
	// Most routes look the id up and answer 404; the rest refuse the
	// sampled request before that (a required query, a body the sampler
	// cannot fill meaningfully).
	if len(not404) > len(ops)/4 {
		t.Fatalf("%d of %d routes did not answer an unknown id with 404, over the quarter allowed:\n%s", len(not404), len(ops), strings.Join(not404, "\n"))
	}
	assertCountsUnchanged(t, before, orgRowCounts(t, s, org))
}

// TestOutsiderAndViewerOrgRouteWalk: a signed-in user who is not a member
// of the organization is refused by every one of its routes with 403 (not
// a member), and a viewer's write to any of them with 403 (insufficient
// role), each apart from its allow-listed routes, which answer their own
// pinned status; no row of the organization changes.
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
	assertListed(t, "viewerMayWrite", viewerMayWrite, ops)
	assertListed(t, "outsiderInputFirst", outsiderInputFirst, ops)
	before := orgRowCounts(t, s, org)
	for _, o := range ops {
		key := o.method + " " + o.path
		target, body := gen.request(o, "orgwalk")
		code, text := walkCall(t, asOutsider, o.method, s.HTTP.URL+target, body)
		if a, ok := outsiderInputFirst[key]; ok {
			if code != a.status {
				t.Errorf("outsider: %s: %d %s, want %d (allow-listed: %s)", key, code, text, a.status, a.reason)
			}
		} else if code != http.StatusForbidden {
			t.Errorf("outsider: %s: %d %s, want 403; a route that checks its input before membership goes in outsiderInputFirst with its reason", key, code, text)
		}
		if o.method == http.MethodGet {
			continue
		}
		code, text = walkCall(t, asViewer, o.method, s.HTTP.URL+target, body)
		if a, ok := viewerMayWrite[key]; ok {
			if code != a.status {
				t.Errorf("viewer: %s: %d %s, want %d (allow-listed: %s)", key, code, text, a.status, a.reason)
			}
		} else if code != http.StatusForbidden {
			t.Errorf("viewer: %s: %d %s, want 403; a route that only reads goes in viewerMayWrite with its reason", key, code, text)
		}
	}
	assertCountsUnchanged(t, before, orgRowCounts(t, s, org))
}

// TestInstanceRouteIDWalk is TestIDRouteWalk for the routes outside an
// organization (instance administration, the caller's own tokens,
// passkeys, notifications and browsers), called by an instance admin with
// a fresh second factor: an id that names nothing answers 404 for every
// read and delete, and 400, 404 or 422 for the other methods; one that is
// not an id 400 or 404; never anything else, and no row of the instance
// changes.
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
	before := allRowCounts(t, s)
	walked := 0
	for _, o := range ops {
		if strings.HasPrefix(o.path, "/api/v1/orgs/") || strings.HasPrefix(o.path, "/api/v1/hooks/") || !strings.Contains(o.path, "{") {
			continue
		}
		walked++
		target, body := gen.request(o, "instwalk")
		code, text := walkCall(t, c, o.method, s.HTTP.URL+target, body)
		readOrDelete := o.method == http.MethodGet || o.method == http.MethodDelete
		if (readOrDelete && code != http.StatusNotFound) || (!readOrDelete && !unknownIDStatus[code]) {
			t.Errorf("unknown id: %s %s: %d %s", o.method, o.path, code, text)
		}
		bad := withMalformedIDs(o, target)
		if code, text := walkCall(t, c, o.method, s.HTTP.URL+bad, body); code != http.StatusBadRequest && code != http.StatusNotFound {
			t.Errorf("malformed id: %s %s: %d %s", o.method, o.path, code, text)
		}
	}
	if walked < 20 {
		t.Fatalf("walked %d routes; the filter broke", walked)
	}
	assertCountsUnchanged(t, before, allRowCounts(t, s))
}

// walkLogTables are left out of the row counts, each with why: they record
// how a request was made, not the data a route changes, so a row there is
// not something the walk created. None of them moves in today's walk.
var walkLogTables = map[string]string{
	"audit_events":        "the append-only log of requests; an entry records a request, it changes no data",
	"sessions":            "sign-in state; a request may renew or end its own session",
	"webauthn_ceremonies": "short-lived passkey sign-in handshakes, not data a route writes",
}

// publicTables lists the base tables of the public schema, those with an
// org_id column when withOrg is set, from the catalog: a table added later
// is counted without anyone listing it.
func publicTables(t *testing.T, s *apitest.Server, withOrg bool) []string {
	t.Helper()
	q := `SELECT t.table_name FROM information_schema.tables t WHERE t.table_schema = 'public' AND t.table_type = 'BASE TABLE'`
	if withOrg {
		q += ` AND EXISTS (SELECT 1 FROM information_schema.columns c WHERE c.table_schema = 'public' AND c.table_name = t.table_name AND c.column_name = 'org_id')`
	}
	rows, err := s.DB.Pool().Query(t.Context(), q+` ORDER BY t.table_name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if _, skip := walkLogTables[name]; !skip {
			out = append(out, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) < 20 {
		t.Fatalf("only %d tables found; the catalog query broke", len(out))
	}
	return out
}

// orgRowCounts counts the organization's rows in every table with an
// org_id. The pool binds no organization, so row-level security lets it
// see every row.
func orgRowCounts(t *testing.T, s *apitest.Server, org uuid.UUID) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range publicTables(t, s, true) {
		var n int
		if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM "`+table+`" WHERE org_id = $1`, org).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

// allRowCounts counts the rows of every public table.
func allRowCounts(t *testing.T, s *apitest.Server) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range publicTables(t, s, false) {
		var n int
		if err := s.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

// assertCountsUnchanged fails for every table whose row count moved.
func assertCountsUnchanged(t *testing.T, before, after map[string]int) {
	t.Helper()
	tables := make([]string, 0, len(after))
	for table := range after {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	for _, table := range tables {
		if before[table] != after[table] {
			t.Errorf("the walk changed %s: %d rows before, %d after", table, before[table], after[table])
		}
	}
}
