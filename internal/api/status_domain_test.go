package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/statuspages"
)

type statusDomainOut struct {
	Domain *struct {
		Domain     string `json:"domain"`
		State      string `json:"state"`
		TXTName    string `json:"txt_name"`
		TXTValue   string `json:"txt_value"`
		LastResult string `json:"last_result"`
		Failures   int    `json:"failures"`
		VerifiedAt string `json:"verified_at"`
	} `json:"domain"`
	Target string `json:"target"`
}

// TestStatusPageDomainAPI (plan 5C-2 R14, R8): viewers read the claim,
// operators set, verify and remove it, the service refuses what R1
// refuses, and every change is audited without the token.
func TestStatusPageDomainAPI(t *testing.T) {
	f := newChecksFixture(t, "sp-dom")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Dom", "slug": "sp-dom"}, http.StatusCreated, &page)
	pageURL := f.statusPagesURL() + "/" + page.Page.ID
	statusCall(t, f.operatorC, http.MethodPut, pageURL, map[string]any{"name": "Dom", "slug": "sp-dom", "published": true}, http.StatusOK, nil)

	var got statusDomainOut
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/domain", nil, http.StatusOK, &got)
	if got.Domain != nil || got.Target == "" {
		t.Fatalf("no claim yet = %+v", got)
	}
	body := map[string]any{"domain": "Status.Dom.Example."}
	statusCall(t, f.viewerC, http.MethodPut, pageURL+"/domain", body, http.StatusForbidden, nil)
	statusCall(t, f.viewerC, http.MethodPost, pageURL+"/domain/verify", nil, http.StatusForbidden, nil)
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/domain/verify", nil, http.StatusNotFound, nil)
	for _, bad := range []string{"10.0.0.1", "127.0.0.1", "acme." + apitest.StatusDomain, "xn--80ak6aa92e.example", "https://a.example"} {
		statusCall(t, f.operatorC, http.MethodPut, pageURL+"/domain", map[string]any{"domain": bad}, http.StatusUnprocessableEntity, nil)
	}
	statusCall(t, f.operatorC, http.MethodPut, pageURL+"/domain", body, http.StatusOK, &got)
	if got.Domain == nil || got.Domain.Domain != "status.dom.example" || got.Domain.State != "pending" ||
		got.Domain.TXTName != "_pulsix-status.status.dom.example" || len(got.Domain.TXTValue) != 26 {
		t.Fatalf("set = %+v", got.Domain)
	}
	token := got.Domain.TXTValue
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/domain/verify", nil, http.StatusOK, &got)
	if got.Domain.State != "pending" || got.Domain.LastResult != "not_found" || got.Domain.Failures != 1 {
		t.Fatalf("verify without a record = %+v", got.Domain)
	}
	// A claim never verified changes nothing (fix round 1, C1).
	if _, body := getHost(t, f.s, "status.dom.example", "/"); strings.Contains(body, "Powered by Pulsix") {
		t.Fatal("an unverified domain served")
	}
	f.s.StatusTXT.Set("_pulsix-status.status.dom.example", token)
	// Right after a check, "Verify now" waits (fix round 1, M1).
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/domain/verify", nil, http.StatusTooManyRequests, nil)
	f.s.StatusClockSkew.Add(int64(statuspages.DomainVerifyCooldown))
	statusCall(t, f.operatorC, http.MethodPost, pageURL+"/domain/verify", nil, http.StatusOK, &got)
	if got.Domain.State != "verified" || got.Domain.LastResult != "ok" || got.Domain.VerifiedAt == "" {
		t.Fatalf("verify with the record = %+v", got.Domain)
	}
	if resp, body := getHost(t, f.s, "status.dom.example", "/"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Dom") || strings.Contains(body, token) {
		t.Fatalf("verified domain = %d", resp.StatusCode)
	}
	statusCall(t, f.viewerC, http.MethodGet, pageURL+"/domain", nil, http.StatusOK, &got)
	if got.Domain == nil || got.Domain.TXTValue != token || got.Domain.State != "verified" {
		t.Fatalf("read back = %+v", got.Domain)
	}
	statusCall(t, f.viewerC, http.MethodDelete, pageURL+"/domain", nil, http.StatusForbidden, nil)
	var removed statusDomainOut
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/domain", nil, http.StatusOK, &removed)
	if removed.Domain != nil {
		t.Fatalf("after removal = %+v", removed)
	}
	// Removed: no longer served, at once; the host is any other host now.
	if _, body := getHost(t, f.s, "status.dom.example", "/"); strings.Contains(body, "Powered by Pulsix") {
		t.Fatal("a removed domain is still served")
	}
	statusCall(t, f.operatorC, http.MethodDelete, pageURL+"/domain", nil, http.StatusNotFound, nil)

	actions := f.auditActionsFor(t, "status_page", page.Page.ID)
	if actions["PUT setStatusPageDomain"] != 1 || actions["POST verifyStatusPageDomain"] != 2 || actions["DELETE removeStatusPageDomain"] != 1 {
		t.Fatalf("audit trail = %+v", actions)
	}
	if !f.activityHas(t, `checked the custom domain status.dom.example of status page "Dom": the TXT record was found; it is verified and served now`) {
		t.Fatal("the verification is not described")
	}
	if f.activityHas(t, token) {
		t.Fatal("the token reached the activity")
	}
}

// domainPage seeds an organization with a page named name, published or
// not, claiming domain; verified publishes the page's token first.
func domainPage(t *testing.T, s *apitest.Server, slug, name, domain string, published, verified bool) {
	t.Helper()
	admin := s.SeedUser(slug+"@example.test", "correct horse battery")
	org := s.SeedOrg(slug, admin)
	ctx := db.WithOrgScope(context.Background(), org)
	p, err := s.Deps.StatusPages.CreatePage(ctx, org, statuspages.PageInput{Name: name, Slug: slug})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Deps.StatusPages.UpdatePage(ctx, org, p.ID, statuspages.PageInput{Name: name, Slug: slug, Language: "en", Timezone: "UTC", Published: published}); err != nil {
		t.Fatal(err)
	}
	claim(t, s, ctx, org, p.ID, domain, verified)
}

func claim(t *testing.T, s *apitest.Server, ctx context.Context, org, page uuid.UUID, domain string, verified bool) {
	t.Helper()
	_, d, _, err := s.Deps.StatusDomains.Set(ctx, org, page, domain)
	if err != nil {
		t.Fatal(err)
	}
	if verified {
		s.StatusTXT.Set(statuspages.TXTName(domain), d.Token)
		if _, got, _, err := s.Deps.StatusDomains.VerifyNow(ctx, org, page); err != nil || !got.Verified() {
			t.Fatalf("verify %s = %+v %v", domain, got, err)
		}
	}
}

// TestCustomDomainRoutingMatrix (plan 5C-2 R9, R12, R13; fix round 1, C1)
// on the main listener, with and without the status pages' own listener:
// a verified domain serves its own page and nothing of the web interface
// or the API; a verified domain of an unpublished page answers the one
// 404 for everything; a claim never verified changes nothing (tested in
// TestPendingClaimChangesNoRouting); another organization's claim on the
// same domain changes nothing; a domain nobody claims is any other host.
func TestCustomDomainRoutingMatrix(t *testing.T) {
	for _, ownListener := range []bool{false, true} {
		var opts []apitest.Option
		if ownListener {
			opts = append(opts, apitest.WithStatusOnItsOwnListener())
		}
		s := apitest.New(t, opts...)
		sfx := "-a"
		if ownListener {
			sfx = "-b"
		}
		verified, unpub := "verified"+sfx+".example", "unpub"+sfx+".example"
		domainPage(t, s, "dom-verified"+sfx, "Verified Services", verified, true, true)
		domainPage(t, s, "dom-unpub"+sfx, "Unpublished Services", unpub, false, true)
		// Another organization claims the verified domain too: its claim
		// stays pending, its page never shows there.
		domainPage(t, s, "dom-other"+sfx, "Other Org Services", verified, true, false)
		_, notFound := getHost(t, s, "", "/status/nobody-at-all")

		type cell struct {
			code int
			has  string
		}
		for _, host := range []string{verified, unpub} {
			for _, path := range []string{"/", "/logo", "/summary.json", "/app/hosts", "/api/v1/auth/me", "/healthz", "/install.sh"} {
				want := cell{http.StatusNotFound, ""}
				if host == verified && !ownListener {
					switch path {
					case "/":
						want = cell{http.StatusOK, "Verified Services"}
					case "/summary.json":
						want = cell{http.StatusOK, `"name":"Verified Services"`}
					}
				}
				resp, body := getHost(t, s, host+":443", path)
				if resp.StatusCode != want.code || !strings.Contains(body, want.has) {
					t.Errorf("own listener %v: %s%s = %d %.80q, want %d %q", ownListener, host, path, resp.StatusCode, body, want.code, want.has)
				}
				if want.code == http.StatusNotFound && body != notFound && !ownListener {
					t.Errorf("%s%s: a 404 unlike the status pages' one", host, path)
				}
				if strings.Contains(body, "Other Org") || resp.Header.Get("Set-Cookie") != "" || (want.code == http.StatusNotFound && strings.Contains(body, `"status"`)) {
					t.Errorf("own listener %v: %s%s leaked: %.80q %v", ownListener, host, path, body, resp.Header)
				}
			}
		}
		// The status-domain form is kept away from the web interface too
		// when the main listener serves no page.
		if ownListener {
			if resp, _ := getHost(t, s, "dom-verified"+sfx+"."+apitest.StatusDomain, "/api/v1/auth/me"); resp.StatusCode != http.StatusNotFound {
				t.Errorf("status-domain host reached the API: %d", resp.StatusCode)
			}
		}
		// A domain nobody claims is any host: the API answers it.
		if resp, _ := getHost(t, s, "status.nobody.example", "/api/v1/auth/me"); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("own listener %v: an unclaimed host = %d", ownListener, resp.StatusCode)
		}
		if resp, _ := getHost(t, s, "", "/healthz"); resp.StatusCode != http.StatusOK {
			t.Errorf("own listener %v: healthz = %d", ownListener, resp.StatusCode)
		}
	}
}

// TestCustomDomainOnTheStatusListener (plan 5C-2 R9): the status pages'
// own listener serves the verified domain too.
func TestCustomDomainOnTheStatusListener(t *testing.T) {
	s := apitest.New(t, apitest.WithStatusOnItsOwnListener())
	domainPage(t, s, "dom-own", "Own Listener Services", "status.own.example", true, true)
	for path, want := range map[string]int{"/": 200, "/summary.json": 200, "/api/v1/auth/me": 404, "/status/dom-own": 404} {
		req, _ := http.NewRequest(http.MethodGet, "http://status.own.example"+path, nil)
		rec := httptest.NewRecorder()
		s.StatusWebHandler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

// TestPendingClaimChangesNoRouting (fix round 1, C1): a member who claims
// a name the installation is reached by (an internal alias, say) without
// proving it in DNS changes nothing: the web interface, the API, the
// health check and the agents' install script answer that host exactly as
// they answer a host nobody claimed, with or without the status pages'
// own listener. The installation's own names are refused outright.
func TestPendingClaimChangesNoRouting(t *testing.T) {
	for _, ownListener := range []bool{false, true} {
		var opts []apitest.Option
		sfx := "-a"
		if ownListener {
			opts, sfx = append(opts, apitest.WithStatusOnItsOwnListener()), "-b"
		}
		s := apitest.New(t, opts...)
		alias := "pulsix" + sfx + ".corp.example"
		domainPage(t, s, "dom-squat"+sfx, "Squatter Services", alias, true, false)
		for _, path := range []string{"/", "/api/v1/auth/me", "/healthz", "/install.sh", "/status/dom-squat" + sfx} {
			got, gotBody := getHost(t, s, alias, path)
			want, wantBody := getHost(t, s, "unclaimed"+sfx+".corp.example", path)
			// Some answers echo the host they were asked under.
			gotBody = strings.ReplaceAll(gotBody, alias, "HOST")
			wantBody = strings.ReplaceAll(wantBody, "unclaimed"+sfx+".corp.example", "HOST")
			if got.StatusCode != want.StatusCode || gotBody != wantBody {
				t.Errorf("own listener %v: %s on a pending claim = %d %q, on an unclaimed host %d %q", ownListener, path, got.StatusCode, gotBody, want.StatusCode, wantBody)
			}
		}
		if resp, _ := getHost(t, s, alias, "/healthz"); resp.StatusCode != http.StatusOK {
			t.Errorf("own listener %v: healthz on the alias = %d", ownListener, resp.StatusCode)
		}
	}
	f := newChecksFixture(t, "sp-dom-own")
	var page statusPageOut
	statusCall(t, f.operatorC, http.MethodPost, f.statusPagesURL(), map[string]any{"name": "Own", "slug": "sp-dom-own"}, http.StatusCreated, &page)
	pub, err := url.Parse(f.s.HTTP.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, own := range []string{pub.Hostname(), "pulsix.localhost", "127.0.0.1", "[::1]"} {
		statusCall(t, f.operatorC, http.MethodPut, f.statusPagesURL()+"/"+page.Page.ID+"/domain", map[string]any{"domain": own}, http.StatusUnprocessableEntity, nil)
	}
}
