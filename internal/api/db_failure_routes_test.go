package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/backup"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/playbooks"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// walkFixtures fills an organization with one of each resource the
// organization routes name by id, created through the API as its owner
// where a route creates it, and returns the ids by the path segment that
// precedes them (".../hosts/{id}" reads "hosts"). A resource whose create
// is refused is logged and left out; its routes then get an unknown id.
func walkFixtures(t *testing.T, s *apitest.Server, c *http.Client, org uuid.UUID, slug string) map[string]uuid.UUID {
	t.Helper()
	base := s.HTTP.URL + "/api/v1/orgs/" + slug
	n := "" // names stay unique per organization
	ids := map[string]uuid.UUID{}
	post := func(key, path string, body any) uuid.UUID {
		t.Helper()
		code, text := walkCall(t, c, http.MethodPost, base+path, body)
		id := firstID(text)
		if code >= 300 || id == uuid.Nil {
			t.Logf("walk fixture %s: %d %s", path, code, text)
			return uuid.Nil
		}
		if key != "" {
			ids[key] = id
		}
		return id
	}
	host := s.SeedHost(t, org)
	ids["hosts"] = host
	channel := s.SeedChannel(t, org)
	ids["notification-channels"] = channel
	ids["alerts"] = s.SeedOpenAlertWithDeferredNotification(t, org)
	pb, err := s.Deps.Playbooks.CreateEditor(db.WithOrgScope(context.Background(), org), org, playbooks.CreateInput{Inline: "- hosts: all\n  tasks: []\n"})
	if err != nil {
		t.Fatal(err)
	}
	ids["playbooks"] = pb.ID
	ids["repos"] = seedRepoIn(t, s, org, "walk-repo"+n, "https://git.example.test/walk.git")
	cred := post("credentials", "/credentials", map[string]any{"name": "walk-key" + n, "kind": "ssh_key", "generate": true})
	post("zones", "/zones", map[string]any{"slug": "walk" + n, "name": "walk" + n})
	post("bastions", "/bastions", map[string]any{"name": "walk-jump" + n, "address": "jump.example.test", "username": "ops", "credential_id": cred})
	post("groups", "/inventory/groups", map[string]any{"name": "walk" + n})
	post("monitoring-groups", "/monitoring-groups", map[string]any{"name": "walk" + n, "selector": "role=db"})
	post("checks", "/checks", map[string]any{"key": "walk-disk" + n, "plugin": "disk", "interval_seconds": 60, "binding_kind": "host", "host_id": host})
	post("", "/rules", map[string]any{"name": "walk rule" + n, "scope": "org", "metric": "cpu.load1", "severity": "warn", "mode": "expression", "expression": "cpu.load1 > 888888"})
	post("", "/rules", map[string]any{"name": "walk group rule" + n, "scope": "group", "group_id": ids["monitoring-groups"], "metric": "cpu.load1", "severity": "warn", "mode": "expression", "expression": "cpu.load1 > 888888"})
	post("rules", "/rules", map[string]any{"name": "walk host rule" + n, "scope": "host", "host_id": host, "metric": "cpu.load1", "severity": "warn", "mode": "expression", "expression": "cpu.load1 > 888888"})
	post("tokens", "/tokens", map[string]any{"name": "walk-ci" + n, "role": "viewer"})
	// An invite's answer carries no id; the row has one.
	if code, text := walkCall(t, c, http.MethodPost, base+"/invites", map[string]any{"email": "walk-invite@example.test", "role": "viewer"}); code < 300 {
		var invite uuid.UUID
		if err := s.DB.Pool().QueryRow(context.Background(), `SELECT id FROM invites WHERE org_id = $1`, org).Scan(&invite); err == nil {
			ids["invites"] = invite
		}
	} else {
		t.Logf("walk fixture /invites: %d %s", code, text)
	}
	member := s.SeedUser("walk-member-"+slug+"@example.test", "correct horse battery")
	s.AddMember(org, member, tenancy.RoleViewer)
	ids["members"] = member
	tpl := post("job-templates", "/job-templates", map[string]any{"name": "walk" + n, "playbook_id": pb.ID, "scope": map[string]any{"host_ids": []string{host.String()}}})
	post("schedules", "/schedules", map[string]any{"template_id": tpl, "name": "nightly" + n, "mode": "cron", "cron": "0 2 * * *", "timezone": "UTC"})
	post("triggers", "/triggers", map[string]any{"kind": "template_run", "template_id": tpl, "name": "walk-hook" + n, "preset": "pulsix"})
	code, text := walkCall(t, c, http.MethodPost, base+"/job-templates/"+tpl.String()+"/run", map[string]any{})
	if id := firstID(text); code < 300 && id != uuid.Nil {
		ids["jobs"] = id
	} else {
		t.Logf("walk fixture run: %d %s", code, text)
	}
	post("oncall-rotations", "/oncall-rotations", map[string]any{"name": "walk" + n, "period_days": 7, "anchor": "2026-01-05T09:00:00+01:00", "timezone": "Europe/Berlin", "channels": []string{channel.String()}})
	post("alert-routes", "/alert-routes", map[string]any{"name": "walk" + n, "enabled": true, "scope": "clusters", "severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{channel.String()}})
	now := time.Now().UTC()
	post("maintenance-windows", "/maintenance-windows", map[string]any{"name": "walk" + n, "target_kind": "host", "target_id": host, "starts_at": now.Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339)})
	page := post("status-pages", "/status-pages", map[string]any{"name": "Walk", "slug": slug})
	post("components", "/status-pages/"+page.String()+"/components", map[string]any{"display_name": "Website", "target": map[string]any{"kind": "host", "host_id": host}})
	post("incidents", "/incidents", map[string]any{"title": "x", "impact": "outage", "status": "investigating", "body": "b", "page_ids": []string{page.String()}})
	return ids
}

// firstID is the "id" of an answer's top level, of its first object
// member or of the first element of its first array member.
func firstID(text string) uuid.UUID {
	var body map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &body) != nil {
		return uuid.Nil
	}
	var obj struct {
		ID string `json:"id"`
	}
	if raw, ok := body["id"]; ok {
		var s string
		_ = json.Unmarshal(raw, &s)
		if id, err := uuid.Parse(s); err == nil {
			return id
		}
	}
	for _, raw := range body {
		if json.Unmarshal(raw, &obj) == nil && obj.ID != "" {
			if id, err := uuid.Parse(obj.ID); err == nil {
				return id
			}
		}
		var list []struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			if id, err := uuid.Parse(list[0].ID); err == nil {
				return id
			}
		}
	}
	return uuid.Nil
}

// withFixtureIDs is target with each path id the fixtures hold replaced by
// it: the fixture is chosen by the path segment before the id
// (".../hosts/{id}" takes fixtures["hosts"]). Ids the fixtures do not
// hold keep the sampler's unknown uuid.
func withFixtureIDs(o walkOp, target string, fixtures map[string]uuid.UUID) string {
	path, query, _ := strings.Cut(target, "?")
	tmpl := strings.Split(o.path, "/")
	segs := strings.Split(path, "/")
	for i, s := range tmpl {
		if i == 0 || i >= len(segs) || !strings.HasPrefix(s, "{") || s == "{org}" {
			continue
		}
		if id, ok := fixtures[tmpl[i-1]]; ok {
			segs[i] = id.String()
		}
	}
	out := strings.Join(segs, "/")
	if query != "" {
		out += "?" + query
	}
	return out
}

// leaksDriverError reports whether an answer carries what only a database
// failure produces: the context error the failer injects or SQL text.
func leaksDriverError(body string) bool {
	for _, s := range []string{"context canceled", "SQLSTATE", "pgx", "-- name:"} {
		if strings.Contains(body, s) {
			return true
		}
	}
	return false
}

// bodyIDKeys maps a request body's id field, by its name without the
// "_id" or "_ids" ending, to the fixture it names.
var bodyIDKeys = map[string]string{
	"host": "hosts", "template": "job-templates", "playbook": "playbooks", "credential": "credentials",
	"channel": "notification-channels", "zone": "zones", "repo": "repos", "page": "status-pages",
	"component": "components", "alert": "alerts", "schedule": "schedules", "trigger": "triggers",
	"rule": "rules", "bastion": "bastions", "via_bastion": "bastions", "check": "checks", "job": "jobs",
	"group": "monitoring-groups", "rotation": "oncall-rotations",
}

// withFixtureBodyIDs puts the fixtures' ids into the sampled body's id
// fields (host_id, page_ids, ...), so a write gets past its references.
func withFixtureBodyIDs(body any, fixtures map[string]uuid.UUID) any {
	switch b := body.(type) {
	case map[string]any:
		out := make(map[string]any, len(b))
		for k, v := range b {
			out[k] = withFixtureBodyIDs(v, fixtures)
			if name, ok := strings.CutSuffix(k, "_ids"); ok {
				if id, ok := fixtures[bodyIDKeys[name]]; ok {
					out[k] = []string{id.String()}
				}
			} else if name, ok := strings.CutSuffix(k, "_id"); ok {
				if id, ok := fixtures[bodyIDKeys[name]]; ok {
					out[k] = id.String()
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(b))
		for i, v := range b {
			out[i] = withFixtureBodyIDs(v, fixtures)
		}
		return out
	default:
		return body
	}
}

// walkBodies are valid bodies for the write routes whose sampled body
// the route refuses before it reaches its store, keyed like the walk's
// operations; an update takes its create's body.
func walkBodies(ids map[string]uuid.UUID, slug string) map[string]any {
	id := func(k string) string { return ids[k].String() }
	now := time.Now().UTC()
	window := map[string]any{"name": "w2", "target_kind": "host", "target_id": id("hosts"), "starts_at": now.Format(time.RFC3339), "ends_at": now.Add(time.Hour).Format(time.RFC3339)}
	route := map[string]any{"name": "r2", "enabled": true, "scope": "clusters", "severities": []string{"crit"}, "events": []string{"opened"}, "channels": []string{id("notification-channels")}}
	check := map[string]any{"key": "disk-two", "plugin": "disk", "interval_seconds": 60, "binding_kind": "host", "host_id": id("hosts")}
	group := map[string]any{"name": "g2", "selector": "role=web"}
	rotation := map[string]any{"name": "o2", "period_days": 7, "anchor": "2026-01-05T09:00:00+01:00", "timezone": "Europe/Berlin", "channels": []string{id("notification-channels")}}
	play := map[string]any{"inline": "- hosts: all\n  tasks: []\n"}
	repo := map[string]any{"name": "repo2", "url": "https://git.example.test/two.git"}
	rule := map[string]any{"name": "rule2", "scope": "org", "metric": "cpu.load1", "severity": "warn", "mode": "expression", "expression": "cpu.load1 > 99999"}
	schedule := map[string]any{"template_id": id("job-templates"), "name": "s2", "mode": "cron", "cron": "0 3 * * *", "timezone": "UTC"}
	page := map[string]any{"name": "Two", "slug": slug + "-two"}
	trigger := map[string]any{"kind": "template_run", "template_id": id("job-templates"), "name": "hook2", "preset": "pulsix"}
	channel := map[string]any{"kind": "webhook", "name": "c2", "enabled": true, "webhook": map[string]any{"url": "https://hooks.example.test/two", "body_template": `{"text": "t"}`}}
	component := map[string]any{"display_name": "Shop", "target": map[string]any{"kind": "host", "host_id": id("hosts")}}
	o := "POST /api/v1/orgs/{org}/"
	u := "/api/v1/orgs/{org}/"
	return map[string]any{
		o + "alert-routes": route, "PATCH " + u + "alert-routes/{id}": route,
		o + "maintenance-windows": window, "PUT " + u + "maintenance-windows/{id}": window,
		o + "checks": check, "PUT " + u + "checks/{id}": check,
		o + "credentials":       map[string]any{"name": "key2", "kind": "ssh_key", "generate": true},
		o + "monitoring-groups": group, "PUT " + u + "monitoring-groups/{id}": group, o + "monitoring-groups/preview": group,
		o + "oncall-rotations": rotation, "PATCH " + u + "oncall-rotations/{id}": rotation,
		o + "playbooks": play, "PUT " + u + "playbooks/{id}": play, o + "playbooks/outline": play,
		o + "repos": repo, "PUT " + u + "repos/{id}": repo,
		o + "rules": rule, "PUT " + u + "rules/{id}": rule, o + "rules/validate": rule,
		o + "schedules": schedule, "PUT " + u + "schedules/{id}": schedule, o + "schedules/preview": schedule,
		o + "status-pages": page, "PUT " + u + "status-pages/{id}": page,
		o + "status-pages/{id}/components": component, "PUT " + u + "status-pages/{id}/components/{componentId}": component,
		o + "triggers": trigger, "PUT " + u + "triggers/{id}": trigger,
		o + "notification-channels":        channel,
		o + "hosts":                        map[string]any{"name": "web-two", "zone_id": id("zones"), "managed": true},
		o + "hosts/query":                  map[string]any{"selector": "role=web"},
		o + "zones":                        map[string]any{"slug": "zone-two", "name": "zone-two"},
		o + "bastions":                     map[string]any{"name": "jump-two", "address": "jump2.example.test", "username": "ops"},
		o + "inventory/groups":             map[string]any{"name": "two"},
		o + "job-templates":                map[string]any{"name": "tpl-two", "playbook_id": id("playbooks")},
		o + "hosts/{id}/bootstrap":         map[string]any{"user": "root", "password": "secret"},
		"PUT " + u + "notification-digest": map[string]any{"enabled": true, "timezone": "UTC", "hour": 8},
	}
}

// walkETag is the ETag a GET of target answers, or of its parent when the
// target itself has none; "1" when neither has one.
func walkETag(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	path, _, _ := strings.Cut(url, "?")
	for _, u := range []string{path, path[:strings.LastIndex(path, "/")]} {
		resp := requestJSON(t, c, http.MethodGet, u, nil)
		_ = resp.Body.Close()
		if tag := resp.Header.Get("ETag"); tag != "" {
			return tag
		}
	}
	return `"1"`
}

// mislabelled are the routes of backlog 2.159: each shows a database
// failure while loading the stored settings as the backup destination's or
// the SMTP server's own failure, with the failure's text. The walk excuses
// that text in the one field named here, and the settings tests' gateway
// status (502), and keeps every other check on the route.
// TestSettingsTestsHideADatabaseFailurePinsABug pins the bug itself.
var mislabelled = map[string]struct {
	field   string
	gateway bool
}{
	"GET /api/v1/admin/backups":                {field: "storage_error"},
	"POST /api/v1/admin/backups/settings/test": {field: "detail"},
	"POST /api/v1/admin/settings/smtp/test":    {field: "detail", gateway: true},
}

// withoutField is text with the JSON object's top-level field removed;
// text unchanged when it is not a JSON object.
func withoutField(text, field string) string {
	var body map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &body) != nil {
		return text
	}
	delete(body, field)
	out, err := json.Marshal(body)
	if err != nil {
		return text
	}
	return string(out)
}

// panicked reports whether an answer is what a recovered panic leaves: the
// router's Recoverer answers 500 with no body, where every handled failure
// answers the API's JSON error ("title" and the status).
func panicked(code int, text string) bool {
	if code != http.StatusInternalServerError {
		return false
	}
	var problem struct {
		Title  string `json:"title"`
		Status int    `json:"status"`
	}
	return json.Unmarshal([]byte(text), &problem) != nil || problem.Title == "" || problem.Status != code
}

// waitForBackups returns once no backup holds the backup lock, asking on
// conn, a connection of its own that the failer does not see: a manual
// backup runs on after its request answered, and its statements belong to
// the step that started it.
func waitForBackups(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		var free bool
		if err := conn.QueryRow(context.Background(), `SELECT pg_try_advisory_lock($1)`, backup.AdvisoryKeyBackup).Scan(&free); err != nil {
			t.Fatalf("probe the backup lock: %v", err)
		}
		if free {
			if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, backup.AdvisoryKeyBackup); err != nil {
				t.Fatalf("release the backup lock probe: %v", err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a backup still runs after a minute")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// jsonBody reports whether o takes no body or a JSON one; the walk's
// sampler builds only JSON.
func jsonBody(o walkOp) bool {
	rb, _ := o.op["requestBody"].(map[string]any)
	if rb == nil {
		return true
	}
	content, _ := rb["content"].(map[string]any)
	_, ok := content["application/json"]
	return ok
}

// dbFailureWalk sweeps each operation that keep selects
// (QueryFailer.Sweep) as an organization's owner who is also the
// instance's admin. A route's runs share its organization and the If-Match
// taken before the first: once a run fails after the route's write
// committed, the later runs meet the 409, 404 or 412 that write causes and
// end the sweep, so a write route's statements after its commit are not
// all reached. org runs before each operation and
// returns the organization's slug and the ids to put in the operation's
// path and body. It returns how many operations and steps it walked.
func dbFailureWalk(t *testing.T, keep func(walkOp) bool, org func(s *apitest.Server, owner uuid.UUID, c *http.Client) (string, map[string]uuid.UUID)) (int, int) {
	t.Helper()
	failer := &testdb.QueryFailer{}
	s := apitest.NewFailing(t, failer)
	owner := s.SeedUser("dbfail@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, owner)
	c := s.LoginAs(owner)

	// A manual backup's statements run after its request answered; the
	// step that started it waits for it (waitForBackups).
	lockConn, err := pgx.Connect(context.Background(), testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lockConn.Close(context.Background()) })

	ops, gen := walkOperations(t)
	routes, steps := 0, 0
	for _, o := range ops {
		// An event stream stays open while its job runs, seconds per
		// step; its failure paths are job_sse's own tests.
		if !keep(o) || strings.HasSuffix(o.path, "/stream") || !jsonBody(o) {
			continue
		}
		slug, fixtures := org(s, owner, c)
		target, body := gen.request(o, slug)
		target = withFixtureIDs(o, target, fixtures)
		key := o.method + " " + o.path
		if valid, ok := walkBodies(fixtures, slug)[key]; ok {
			body = valid
		}
		body = withFixtureBodyIDs(body, fixtures)
		headers := map[string]string{}
		if o.method == http.MethodPut || o.method == http.MethodPatch || o.method == http.MethodDelete {
			headers["If-Match"] = walkETag(t, c, s.HTTP.URL+target)
		}
		var code int
		var text string
		n := failer.Sweep(t, func() func() error {
			return func() error {
				resp := requestWithHeaders(t, c, o.method, s.HTTP.URL+target, body, headers)
				code, text = resp.StatusCode, mustReadBody(t, resp)
				_ = resp.Body.Close()
				if key == "POST /api/v1/admin/backups" {
					waitForBackups(t, lockConn)
				}
				return nil
			}
		}, func(step int, _ error) {
			shown := text
			excuse, known := mislabelled[key]
			if known {
				shown = withoutField(text, excuse.field)
			}
			if panicked(code, text) {
				t.Errorf("%s, step %d failed (%.60s): a recovered panic: %d %q", key, step, failer.FailedSQL(), code, text)
			}
			if code >= 500 && code != http.StatusInternalServerError && code != http.StatusServiceUnavailable && (!known || !excuse.gateway) {
				t.Errorf("%s, step %d failed: %d %s", key, step, code, text)
			}
			if leaksDriverError(shown) {
				t.Errorf("%s, step %d failed: the answer shows the database error: %d %s", key, step, code, text)
			}
		})
		if code >= 500 {
			t.Errorf("%s without a failure: %d %s", key, code, text)
		}
		routes++
		steps += n
	}
	return routes, steps
}

// TestOrgReadRoutesSurviveADatabaseFailureAtEveryStep walks every
// organization GET route as the owner of an organization holding one of
// each resource (walkFixtures), and fails each statement the route runs in
// turn (testdb.QueryFailer.Sweep). Whatever step fails, the route answers
// (no panic, no hung request) and never shows the database's error to the
// caller: a 500 is the generic one, and no answer carries the injected
// context error or SQL text.
func TestOrgReadRoutesSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	var ids map[string]uuid.UUID
	routes, steps := dbFailureWalk(t, func(o walkOp) bool { return o.method == http.MethodGet && isOrgRoute(o) }, func(s *apitest.Server, owner uuid.UUID, c *http.Client) (string, map[string]uuid.UUID) {
		if ids == nil {
			ids = walkFixtures(t, s, c, s.SeedOrg("dbfail", owner), "dbfail")
		}
		return "dbfail", ids
	})
	if routes < 100 || steps < routes {
		t.Fatalf("walked %d routes, %d steps; the walk's filter broke", routes, steps)
	}
}

// TestOrgWriteRoutesSurviveADatabaseFailureAtEveryStep is the read walk
// for every organization write route, with the sampler's smallest valid
// body carrying the fixtures' ids, each route in an organization of its
// own, since a write may delete or change what it names.
func TestOrgWriteRoutesSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	n := 0
	routes, steps := dbFailureWalk(t, func(o walkOp) bool { return o.method != http.MethodGet && isOrgRoute(o) }, func(s *apitest.Server, owner uuid.UUID, c *http.Client) (string, map[string]uuid.UUID) {
		n++
		slug := "dbfail-" + strconv.Itoa(n)
		return slug, walkFixtures(t, s, c, s.SeedOrg(slug, owner), slug)
	})
	if routes < 100 || steps < routes {
		t.Fatalf("walked %d routes, %d steps; the walk's filter broke", routes, steps)
	}
}

// isOrgRoute reports whether o is under one organization.
func isOrgRoute(o walkOp) bool { return strings.HasPrefix(o.path, "/api/v1/orgs/{org}/") }

// TestInstanceReadRoutesSurviveADatabaseFailureAtEveryStep is the read
// walk for every GET route outside an organization (the account's own,
// the instance admin's, the organization list), as an instance admin.
func TestInstanceReadRoutesSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	var ids map[string]uuid.UUID
	routes, steps := dbFailureWalk(t, func(o walkOp) bool { return o.method == http.MethodGet && !isOrgRoute(o) }, func(s *apitest.Server, owner uuid.UUID, c *http.Client) (string, map[string]uuid.UUID) {
		if ids == nil {
			ids = walkFixtures(t, s, c, s.SeedOrg("dbfail", owner), "dbfail")
			ids["users"] = owner
		}
		return "dbfail", ids
	})
	if routes < 20 || steps < routes {
		t.Fatalf("walked %d routes, %d steps; the walk's filter broke", routes, steps)
	}
}

// sessionEnding are the instance write routes that end, replace or lock
// the walking session, or need a second factor it does not hold; the
// walk leaves them out, as each later route would answer 401 instead.
func sessionEnding(path string) bool {
	for _, p := range []string{"/api/v1/auth/", "/api/v1/setup", "/api/v1/me/sessions", "/api/v1/me/lock", "/api/v1/invites/", "/api/v1/me/password", "/api/v1/me/mfa", "/api/v1/me/passkeys", "/api/v1/me/recovery"} {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// TestInstanceWriteRoutesSurviveADatabaseFailureAtEveryStep is the write
// walk for the routes outside an organization, as an instance admin,
// leaving out the routes that end the session (sessionEnding).
func TestInstanceWriteRoutesSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	var ids map[string]uuid.UUID
	routes, steps := dbFailureWalk(t, func(o walkOp) bool {
		return o.method != http.MethodGet && !isOrgRoute(o) && !sessionEnding(o.path)
	}, func(s *apitest.Server, owner uuid.UUID, c *http.Client) (string, map[string]uuid.UUID) {
		if ids == nil {
			ids = walkFixtures(t, s, c, s.SeedOrg("dbfail", owner), "dbfail")
			// Another account: an admin route acting on the walking
			// account itself would end its session.
			ids["users"] = s.SeedUser("dbfail-other@example.test", "correct horse battery")
		}
		if code, text := walkCall(t, c, http.MethodGet, s.HTTP.URL+"/api/v1/orgs", nil); code != http.StatusOK {
			t.Fatalf("the walking session no longer works: %d %s", code, text)
		}
		return "dbfail", ids
	})
	if routes < 20 || steps < routes {
		t.Fatalf("walked %d routes, %d steps; the walk's filter broke", routes, steps)
	}
}

// TestSettingsTestsHideADatabaseFailurePinsABug: the SMTP and backup
// destination tests show the destination's own error by design, and the
// backup list shows the destination's state in storage_error; a database
// failure while loading the stored settings shows through as that error,
// with its internal text (502 "load smtp settings: …", 422 "load backup
// settings: …", storage_error "backup storage unavailable: load backup
// settings: …"), instead of the generic 500.
func TestSettingsTestsHideADatabaseFailurePinsABug(t *testing.T) {
	t.Skip("bug: backlog 2.159 — a database failure loading the SMTP or backup settings is shown as the destination's error, with its text")
	failer := &testdb.QueryFailer{}
	s := apitest.NewFailing(t, failer)
	admin := s.SeedUser("settings-test@example.test", "correct horse battery")
	makeInstanceAdmin(t, s, admin)
	c := s.LoginAs(admin)
	ops, gen := walkOperations(t)
	found := 0
	for _, o := range ops {
		if _, ok := mislabelled[o.method+" "+o.path]; !ok {
			continue
		}
		found++
		target, body := gen.request(o, "")
		var code int
		var text string
		n := failer.Sweep(t, func() func() error {
			return func() error {
				code, text = walkCall(t, c, o.method, s.HTTP.URL+target, body)
				return nil
			}
		}, func(step int, _ error) {
			if leaksDriverError(text) {
				t.Errorf("%s %s, step %d failed: %d %s, want the generic 500", o.method, o.path, step, code, text)
			}
		})
		if n == 0 {
			t.Errorf("%s %s ran no statement", o.method, o.path)
		}
	}
	if found != len(mislabelled) {
		t.Fatalf("found %d of the %d routes; a path changed", found, len(mislabelled))
	}
}

// TestPanickedTellsARecoveredPanicFromAHandledFailure: the walks' panic
// check is not vacuous. The Recoverer's bare 500 counts as a panic, the
// API's JSON 500 does not, nor does any other status.
func TestPanickedTellsARecoveredPanicFromAHandledFailure(t *testing.T) {
	for _, c := range []struct {
		code int
		text string
		want bool
	}{
		{http.StatusInternalServerError, "", true},
		{http.StatusInternalServerError, "Internal Server Error\n", true},
		{http.StatusInternalServerError, `{"detail":"x"}`, true},
		{http.StatusInternalServerError, `{"title":"Internal Server Error","status":500,"detail":"internal error"}`, false},
		{http.StatusNotFound, "", false},
	} {
		if got := panicked(c.code, c.text); got != c.want {
			t.Errorf("panicked(%d, %q) = %v, want %v", c.code, c.text, got, c.want)
		}
	}
}
