package statusweb_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/app"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/statussubs"
	"github.com/noixdev/pulsix/internal/statusweb"
)

type groupMembers map[uuid.UUID][]uuid.UUID

func (g groupMembers) GroupMembers(_ context.Context, _, id uuid.UUID) ([]uuid.UUID, error) {
	return g[id], nil
}

// leakMembership puts host in group.
type leakMembership struct{ host, group uuid.UUID }

func (m leakMembership) GroupsForHost(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return []uuid.UUID{m.group}, nil
}

func (m leakMembership) GroupMembers(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return []uuid.UUID{m.host}, nil
}

type noMaintenance struct{}

func (noMaintenance) HostsUnderMaintenance(context.Context, uuid.UUID, []uuid.UUID, time.Time) (map[uuid.UUID]bool, error) {
	return map[uuid.UUID]bool{}, nil
}

// TestPublicPageLeaksNothing (plan 5A-2 R5, the spec's first anti-goal):
// a page over a server, a monitoring group and a check whose names, tags,
// address, item, metric, values and ids are all distinctive renders none
// of them, in either form, in either language, in body or headers; only
// the names the organization typed for the public appear. Plan 5B adds an
// incident started from an alert on that host and check: its alert, rule
// and ids stay off the page too.
func TestPublicPageLeaksNothing(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%.60s: %v", sql, err)
		}
	}
	org, zone, host, group := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(`INSERT INTO organizations (id, slug, name) VALUES ($1, 'org-zq7leak', 'Orgname Zq7leak')`, org)
	exec(`INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'zone-zq7leak', 'Zonename Zq7leak')`, zone, org)
	exec(`INSERT INTO hosts (id, org_id, zone_id, name, address, kind) VALUES ($1, $2, $3, 'srv-zq7leak-hostname', '10.66.77.88', 'server')`, host, org, zone)
	exec(`INSERT INTO host_tags (host_id, org_id, key, value, source) VALUES ($1, $2, 'tagkey-zq7leak', 'tagval-zq7leak', 'manual')`, host, org)
	exec(`INSERT INTO monitoring_groups (id, org_id, name, selector) VALUES ($1, $2, 'grp-zq7leak-name', 'tagkey-zq7leak=tagval-zq7leak')`, group, org)
	exec(`INSERT INTO check_host_states (org_id, host_id, state, since, evaluated_at) VALUES ($1, $2, 'crit', now(), now())`, org, host)
	rule, alert := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(`INSERT INTO check_rules (id, org_id, name, scope, check_key, metric, severity, mode, ast, source)
		VALUES ($1, $2, 'rule-zq7leak-name', 'org', 'chk-zq7leak-key', 'metric-zq7leak', 'warn', 'form', '{}', 'metric-zq7leak > 1')`, rule, org)
	exec(`INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, evaluated_at, last_value, last_label, rule_id)
		VALUES ($1, $2, 'chk-zq7leak-key', '/zq7leak/item', 'metric-zq7leak', 'warn', now(), now(), 42.4242, 'label-zq7leak', $3)`, org, host, rule)
	// An alert on the same host and check (plan 5B): the incident started
	// from it must show none of its subject.
	exec(`INSERT INTO alerts (id, org_id, host_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at, ack_note)
		VALUES ($1, $2, $3, 'tuple', 'chk-zq7leak-key', '/zq7leak/item', 'metric-zq7leak', now(), 'warn', 'warn', now(), 'acknote-zq7leak')`, alert, org, host)

	store := statuspages.NewSQLStore(d)
	windows := maintenance.NewService(maintenance.NewSQLStore(d), nil, nil, nil, nil)
	incs := incidents.NewService(incidents.NewSQLStore(d), leakMembership{host: host, group: group})
	svc := statuspages.NewService(store, statuspages.NewEvaluator(store, groupMembers{group: {host}}, noMaintenance{}), statuspages.Addresses{},
		statuspages.WithAnnouncements(app.NewStatusAnnouncements(windows)), statuspages.WithIncidents(app.NewStatusIncidents(incs)),
		statuspages.WithSubscriptions(func(context.Context) bool { return true }))
	scoped := db.WithOrgScope(ctx, org)
	page, err := svc.CreatePage(scoped, org, statuspages.PageInput{Name: "Public Name", Slug: "leakcheck"})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := svc.CreateSection(scoped, org, page.ID, "Public Section")
	if err != nil {
		t.Fatal(err)
	}
	var comps []statuspages.Component
	for _, in := range []statuspages.ComponentInput{
		{DisplayName: "Public Server", Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: host}},
		{DisplayName: "Public Group", SectionID: &sec.ID, Target: statuspages.Target{Kind: statuspages.TargetGroup, GroupID: group}},
		{DisplayName: "Public Check", SectionID: &sec.ID, Target: statuspages.Target{Kind: statuspages.TargetCheck, HostID: host, CheckKey: "chk-zq7leak-key", Item: "/zq7leak/item"}},
	} {
		c, err := svc.CreateComponent(scoped, org, page.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		comps = append(comps, c)
	}
	if _, _, err := svc.UpdatePage(scoped, org, page.ID, statuspages.PageInput{Name: "Public Name", Slug: "leakcheck", Language: "en", Timezone: "UTC", Published: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := statuspages.NewRollup(store, svc.Evaluator(), nil, nil, nil).Round(ctx); err != nil {
		t.Fatal(err)
	}
	// A public window (plan 5A-3) whose internal name, note and target
	// host are distinctive: only its public words may show.
	starts, ends := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	win, err := windows.Create(scoped, org, uuid.Must(uuid.NewV7()), maintenance.Input{
		Name: "win-zq7leak-name", Note: "note-zq7leak", TargetKind: maintenance.TargetHost, TargetID: &host, StartsAt: &starts, EndsAt: &ends,
		Visibility: maintenance.VisibilityPublic, PublicTitle: "Public Maintenance Title", PublicText: "Public maintenance text", PageIDs: []uuid.UUID{page.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// An incident started from the alert, with the components the alert
	// suggests (its host, check and group), one update and a resolved
	// earlier one: only the author's words and the display names may show.
	sug, err := incs.Suggest(scoped, org, nil, nil, &alert)
	if err != nil || len(sug.ComponentIDs) != 3 {
		t.Fatalf("suggestion %v %+v", err, sug)
	}
	inc, err := incs.Create(scoped, org, nil, incidents.Input{
		Title: "Public Incident Title", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "Public incident **text**",
		PageIDs: sug.PageIDs, ComponentIDs: sug.ComponentIDs, AlertID: &alert,
	})
	if err != nil {
		t.Fatal(err)
	}
	past, err := incs.Create(scoped, org, nil, incidents.Input{
		Title: "Public Past Title", Impact: incidents.ImpactDegraded, Status: incidents.StatusInvestigating, Body: "Earlier", PageIDs: sug.PageIDs, ComponentIDs: sug.ComponentIDs, AlertID: &alert,
	})
	if err != nil {
		t.Fatal(err)
	}
	if past, _, err = incs.PostUpdate(scoped, org, past.ID, nil, incidents.StatusResolved, "Public past fix"); err != nil {
		t.Fatal(err)
	}

	// A theme (plan 5C-1) and a JPEG logo whose comment segment carries a
	// distinctive text: only the re-encoded pixels may be served.
	if _, _, err := svc.UpdateAppearance(scoped, org, page.ID, statuspages.Appearance{AccentColor: "#1a7f5a", Labels: statuspages.Labels{EN: statuspages.LabelSet{Outage: "Public Outage Label"}}}); err != nil {
		t.Fatal(err)
	}
	_, logo, err := svc.SetLogo(scoped, org, page.ID, jpegWithComment(t, "jpegcomment-zq7leak"))
	if err != nil {
		t.Fatal(err)
	}

	// A verified custom domain (plan 5C-2): its token never reaches an
	// answer.
	txt := &leakResolver{}
	doms := statuspages.NewDomains(statuspages.DomainsDeps{Store: statuspages.NewSQLStore(d), Resolver: txt})
	_, claim, _, err := doms.Set(scoped, org, page.ID, "status.leak.example")
	if err != nil {
		t.Fatal(err)
	}
	txt.token = claim.Token
	if _, got, _, err := doms.VerifyNow(scoped, org, page.ID); err != nil || !got.Verified() {
		t.Fatalf("verify = %+v %v", got, err)
	}

	// A confirmed and a pending subscriber (plan 5C-3): their addresses
	// are personal data and never reach an answer.
	exec(`UPDATE status_pages SET subscriptions_enabled = true WHERE id = $1`, page.ID)
	subs := statussubs.NewService(statussubs.Deps{Store: statussubs.NewSQLStore(d), Keys: statussubs.DeriveKeys([32]byte{7}),
		Mail: canMail{}, Addresses: statuspages.Addresses{BaseURL: "https://s.example"}})
	for _, a := range []string{"confirmed-zq7leak@example.com", "pending-zq7leak@example.com"} {
		if err := subs.Subscribe(ctx, statussubs.Target{Slug: "leakcheck"}, a); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE status_page_subscribers SET confirmed_at = now(), confirm_hash = NULL, expires_at = NULL WHERE email LIKE 'confirmed-%'`)

	h := statusweb.New(statusweb.Deps{Pages: svc, Domains: svc, Domain: "status.example.com", Subscriptions: subs})
	secrets := []string{
		claim.Token,
		"zq7leak", "10.66.77.88", "42.4242", "chk-", "/zq7leak", "metric-", "label-", "tagkey", "tagval", "grp-", "srv-",
		org.String(), zone.String(), host.String(), group.String(), page.ID.String(), sec.ID.String(),
		"win-", "note-", win.ID.String(),
		"rule-", rule.String(), alert.String(), "acknote", inc.ID.String(), past.ID.String(),
	}
	for _, u := range append(inc.Updates, past.Updates...) {
		secrets = append(secrets, u.ID.String())
	}
	for _, c := range comps {
		secrets = append(secrets, c.ID.String())
	}
	// noLeak fails on any secret in an answer's body or headers.
	noLeak := func(target, lang string, rec *httptest.ResponseRecorder) {
		t.Helper()
		var headers strings.Builder
		for k, vs := range rec.Header() {
			headers.WriteString(k + ": " + strings.Join(vs, ", ") + "\n")
		}
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(rec.Body.String()), strings.ToLower(s)) || strings.Contains(strings.ToLower(headers.String()), strings.ToLower(s)) {
				t.Errorf("%s (%s) carries %q", target, lang, s)
			}
		}
	}
	for _, base := range []string{"http://x.example/status/leakcheck/", "http://leakcheck.status.example.com/", "http://status.leak.example/"} {
		for _, lang := range []string{"en", "de"} {
			req := httptest.NewRequest("GET", base+"summary.json", nil)
			req.Header.Set("Accept-Language", lang)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Fatalf("%ssummary.json = %d %v", base, rec.Code, rec.Header())
			}
			for _, want := range []string{"Public Name", "Public Server", "Public Group", "Public Check", "Public Maintenance Title", "Public Incident Title", `"state":"outage"`} {
				if !strings.Contains(rec.Body.String(), want) {
					t.Fatalf("%ssummary.json lacks %q: %s", base, want, rec.Body.String())
				}
			}
			for _, absent := range []string{"Public maintenance text", "Public incident", "Public Past Title", "Public Outage Label"} {
				if strings.Contains(rec.Body.String(), absent) {
					t.Errorf("%ssummary.json carries %q", base, absent)
				}
			}
			noLeak(base+"summary.json", lang, rec)

			req = httptest.NewRequest("GET", base+"logo?v="+statuspages.ShortHash(logo.SHA256), nil)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.String() != string(logo.PNG) {
				t.Fatalf("%slogo = %d %v", base, rec.Code, rec.Header())
			}
			if _, err := png.Decode(bytes.NewReader(rec.Body.Bytes())); err != nil {
				t.Fatalf("%slogo is no PNG: %v", base, err)
			}
			noLeak(base+"logo", lang, rec)
		}
	}
	posts := 0
	for _, target := range []string{"http://x.example/status/leakcheck", "http://leakcheck.status.example.com/", "http://status.leak.example/"} {
		for _, lang := range []string{"en", "de"} {
			req := httptest.NewRequest("GET", target, nil)
			req.Header.Set("Accept-Language", lang)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s = %d", target, rec.Code)
			}
			body := rec.Body.String()
			if lang == "en" && !strings.Contains(body, "Public Outage Label") {
				t.Fatalf("%s lacks the label override", target)
			}
			for _, want := range []string{"Public Name", "Public Section", "Public Server", "Public Group", "Public Check", "Public Maintenance Title", "Public maintenance text",
				"Public Incident Title", "Public incident <strong>text</strong>", "Public Past Title", "Public past fix", `name="email"`} {
				if !strings.Contains(body, want) {
					t.Fatalf("%s lacks %q", target, want)
				}
			}
			noLeak(target, lang, rec)

			// Subscribing a known address answers like any other (one
			// address per language: each may try three times an hour).
			req = httptest.NewRequest("POST", target, strings.NewReader("email="+map[string]string{"en": "confirmed", "de": "pending"}[lang]+"-zq7leak%40example.com"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept-Language", lang)
			posts++
			req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1", posts)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d", target, rec.Code)
			}
			noLeak("POST "+target, lang, rec)
		}
	}
}

// canMail says mail can be sent.
type canMail struct{}

func (canMail) Configured(context.Context) (bool, error) { return true, nil }

// leakResolver holds token at every TXT name.
type leakResolver struct{ token string }

func (r *leakResolver) LookupTXT(context.Context, string) ([]string, error) {
	return []string{r.token}, nil
}

// jpegWithComment is a small JPEG carrying text in a comment segment.
func jpegWithComment(t *testing.T, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 24, 12)), nil); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	n := len(text) + 2
	seg := append([]byte{0xff, 0xfe, byte(n >> 8), byte(n)}, text...)
	return append(append(append([]byte{}, raw[:2]...), seg...), raw[2:]...)
}

// TestUnpublishedAndUnknownAreIdenticalOnTheRealStore: an existing page
// that is not published answers exactly like a slug nobody has.
func TestUnpublishedAndUnknownAreIdenticalOnTheRealStore(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	org := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO organizations (id, slug, name) VALUES ($1, 'org-unpub', 'Org')`, org); err != nil {
		t.Fatal(err)
	}
	store := statuspages.NewSQLStore(d)
	svc := statuspages.NewService(store, statuspages.NewEvaluator(store, groupMembers{}, noMaintenance{}), statuspages.Addresses{})
	hidden, err := svc.CreatePage(db.WithOrgScope(ctx, org), org, statuspages.PageInput{Name: "Hidden", Slug: "hidden-page"})
	if err != nil {
		t.Fatal(err)
	}
	// With a logo (plan 5C-1): its address answers like an unknown page's.
	if _, _, err := svc.SetLogo(db.WithOrgScope(ctx, org), org, hidden.ID, jpegWithComment(t, "hidden")); err != nil {
		t.Fatal(err)
	}
	h := statusweb.New(statusweb.Deps{Pages: svc})
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	for _, part := range []string{"", "/logo", "/summary.json"} {
		a, b := get("/status/hidden-page"+part), get("/status/never-was"+part)
		if a.Code != http.StatusNotFound || a.Code != b.Code || a.Body.String() != b.Body.String() || len(a.Header()) != len(b.Header()) {
			t.Fatalf("%q: unpublished %d %v, unknown %d %v", part, a.Code, a.Header(), b.Code, b.Header())
		}
		for k := range a.Header() {
			if a.Header().Get(k) != b.Header().Get(k) {
				t.Fatalf("%q: header %s: %q vs %q", part, k, a.Header().Get(k), b.Header().Get(k))
			}
		}
		if strings.Contains(a.Body.String(), "Hidden") {
			t.Fatal("the 404 names the unpublished page")
		}
	}
}
