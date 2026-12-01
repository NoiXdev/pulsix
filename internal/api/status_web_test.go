package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/api/apitest"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// publishedStatusPage seeds a published page named name with slug.
func publishedStatusPage(t *testing.T, s *apitest.Server, slug, name string, published bool) {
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
}

// getHost sends a GET to the test server with Host set to host.
func getHost(t *testing.T, s *apitest.Server, host, path string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.HTTP.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// TestStatusOnTheMainListener (plan 5A-2 R3, R4, R7): without its own
// listener the main one serves a published page by path and by host
// name, with the status headers and no cookie; a page's host answers
// nothing of the web interface or the API; unknown and unpublished pages
// answer alike.
func TestStatusOnTheMainListener(t *testing.T) {
	s := apitest.New(t)
	publishedStatusPage(t, s, "main-door", "Main Door Services", true)
	publishedStatusPage(t, s, "hidden-door", "Hidden Door Services", false)

	resp, body := getHost(t, s, "", "/status/main-door")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Main Door Services") {
		t.Fatalf("path form = %d", resp.StatusCode)
	}
	if resp.Header.Get("Set-Cookie") != "" || strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src") ||
		resp.Header.Get("Cache-Control") != "public, max-age=30" || resp.Header.Get("X-Robots-Tag") == "" {
		t.Fatalf("headers = %v", resp.Header)
	}
	resp, body = getHost(t, s, "main-door."+apitest.StatusDomain, "/")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Main Door Services") {
		t.Fatalf("host form = %d", resp.StatusCode)
	}
	for _, path := range []string{"/healthz", "/api/v1/auth/me", "/install.sh", "/status/main-door"} {
		if resp, body := getHost(t, s, "main-door."+apitest.StatusDomain+":443", path); resp.StatusCode != http.StatusNotFound || strings.Contains(body, `"status"`) {
			t.Fatalf("%s on a page's host = %d %.80s", path, resp.StatusCode, body)
		}
	}
	unknown, ub := getHost(t, s, "", "/status/nobody-door")
	hidden, hb := getHost(t, s, "", "/status/hidden-door")
	if unknown.StatusCode != http.StatusNotFound || hidden.StatusCode != unknown.StatusCode || ub != hb || strings.Contains(hb, "Hidden") {
		t.Fatalf("unknown %d, unpublished %d", unknown.StatusCode, hidden.StatusCode)
	}
	for k := range unknown.Header {
		if k != "Date" && unknown.Header.Get(k) != hidden.Header.Get(k) {
			t.Fatalf("header %s: %q vs %q", k, unknown.Header.Get(k), hidden.Header.Get(k))
		}
	}
	// The web interface's own host is never a page's.
	if resp, _ := getHost(t, s, "", "/healthz"); resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}
}

// TestMainListenerServesNoStatusWithItsOwnListener (plan 5A-2 R3): with
// PULSIX_STATUS_LISTEN the main listener serves no page in either form.
func TestMainListenerServesNoStatusWithItsOwnListener(t *testing.T) {
	s := apitest.New(t, apitest.WithStatusOnItsOwnListener())
	publishedStatusPage(t, s, "own-door", "Own Door Services", true)
	for _, c := range []struct{ host, path string }{{"", "/status/own-door"}, {"own-door." + apitest.StatusDomain, "/"}} {
		if _, body := getHost(t, s, c.host, c.path); strings.Contains(body, "Own Door Services") {
			t.Fatalf("main listener served %s%s", c.host, c.path)
		}
	}
}
