package statusweb

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/statussubs"
)

// fakeSubs records what the handler asks of the subscriptions.
type fakeSubs struct {
	mu          sync.Mutex
	subscribed  []statussubs.Target
	addresses   []string
	confirmed   []string
	unsubscribe []string
	confirmOK   bool
	// valid are the unsubscribe tokens whose MAC verifies, with their
	// subscriber; nil takes every token as valid, each its own subscriber.
	valid map[string]uuid.UUID
	// used are valid tokens whose subscriber is gone already.
	used map[string]bool
}

func (f *fakeSubs) Subscribe(_ context.Context, t statussubs.Target, address string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := statussubs.NormalizeAddress(address); err != nil {
		return err
	}
	f.subscribed = append(f.subscribed, t)
	f.addresses = append(f.addresses, address)
	return nil
}

func (f *fakeSubs) Confirm(_ context.Context, token string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmed = append(f.confirmed, token)
	return "Acme <Services>", f.confirmOK, nil
}

func (f *fakeSubs) Unsubscribe(_ context.Context, token string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsubscribe = append(f.unsubscribe, token)
	_, ok := f.idOf(token)
	return ok && !f.used[token], nil
}

func (f *fakeSubs) UnsubscribeID(token string) (uuid.UUID, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.idOf(token)
}

func (f *fakeSubs) idOf(token string) (uuid.UUID, bool) {
	if f.valid == nil {
		return uuid.NewSHA1(uuid.NameSpaceOID, []byte(token)), true
	}
	id, ok := f.valid[token]
	return id, ok
}

func subsWorld(domain string) (*world, *fakeSubs) {
	w := &world{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), pages: acme()}
	w.pages.page.Subscribe, w.pages.page.PrivacyURL = true, "https://acme.example/privacy?a=1&b=2"
	subs := &fakeSubs{}
	w.h = New(Deps{Pages: w.pages, Subscriptions: subs, Domain: domain, Clock: func() time.Time { return w.now }})
	return w, subs
}

func (w *world) post(target, form, ip string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if ip != "" {
		req.RemoteAddr = ip + ":1234"
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec
}

// TestSubscribeForm (plan 5C-3 R8): the form posts to the page itself, on
// the path form and on a page host, with the privacy link beneath it; the
// CSP lets a form post to the page's own origin and nowhere else.
func TestSubscribeForm(t *testing.T) {
	w, _ := subsWorld("status.example.com")
	for target, action := range map[string]string{"/status/acme": `action="/status/acme"`, "http://acme.status.example.com/": `action="/"`} {
		rec := w.get(target, "Accept-Language", "en")
		body := rec.Body.String()
		for _, want := range []string{`<form method="post" ` + action, `type="email"`, `name="email"`, "Subscribe",
			`<a href="https://acme.example/privacy?a=1&amp;b=2" rel="nofollow noopener noreferrer">`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", target, want)
			}
		}
		if csp := rec.Header().Get("Content-Security-Policy"); strings.Contains(csp, "'self'; frame") || strings.Contains(csp, "script-src") {
			t.Errorf("CSP = %q", csp)
		}
		if rec.Header().Get("Set-Cookie") != "" {
			t.Error("a cookie was set")
		}
	}
	w.pages.page.Subscribe = false
	w.now = w.now.Add(time.Minute)
	if body := w.get("/status/acme").Body.String(); strings.Contains(body, "<form") {
		t.Error("a page without the switch shows the form")
	}
}

// TestSubscribeAnswersAlike (plan 5C-3 R4): every accepted address gets
// the same answer, byte for byte, that is never cached.
func TestSubscribeAnswersAlike(t *testing.T) {
	w, subs := subsWorld("")
	var first *httptest.ResponseRecorder
	for i, addr := range []string{"new@example.com", "pending@example.com", "confirmed@example.com", "new@example.com"} {
		rec := w.post("/status/acme", "email="+url.QueryEscape(addr), fmt.Sprintf("192.0.2.%d", i+1), "Accept-Language", "en")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %q", addr, rec.Code, rec.Header().Get("Cache-Control"))
		}
		if first == nil {
			first = rec
			if !strings.Contains(rec.Body.String(), "Check your inbox") || !strings.Contains(rec.Body.String(), `href="/status/acme"`) {
				t.Fatalf("answer = %s", rec.Body.String())
			}
			continue
		}
		if rec.Body.String() != first.Body.String() || fmt.Sprint(rec.Header()) != fmt.Sprint(first.Header()) {
			t.Fatalf("%s answered differently", addr)
		}
	}
	if len(subs.subscribed) != 4 || subs.subscribed[0] != (statussubs.Target{Slug: "acme"}) {
		t.Fatalf("subscribed %+v", subs.subscribed)
	}
	if strings.Contains(first.Body.String(), "example.com") {
		t.Fatal("the answer names the address")
	}
}

// TestSubscribeRefusals: a bad address gets a 422 that names no address;
// a page without the form, an unknown page and a form-less handler answer
// the one 404.
func TestSubscribeRefusals(t *testing.T) {
	w, subs := subsWorld("")
	rec := w.post("/status/acme", "email=not+an+address%3Cscript%3E", "192.0.2.1", "Accept-Language", "en")
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "<script>") || !strings.Contains(rec.Body.String(), "e-mail address") {
		t.Fatalf("bad address: %d %s", rec.Code, rec.Body.String())
	}
	notFound := w.get("/status/nope").Body.String()
	if got := w.post("/status/nope", "email=a%40example.com", "192.0.2.2"); got.Code != http.StatusNotFound || got.Body.String() != notFound {
		t.Fatalf("unknown page: %d", got.Code)
	}
	w.pages.page.Subscribe = false
	w.now = w.now.Add(time.Minute)
	if got := w.post("/status/acme", "email=a%40example.com", "192.0.2.3"); got.Code != http.StatusNotFound || got.Body.String() != notFound {
		t.Fatalf("page without the form: %d", got.Code)
	}
	plain := newWorld("")
	if got := plain.post("/status/acme", "email=a%40example.com", "192.0.2.4"); got.Code != http.StatusNotFound {
		t.Fatalf("handler without subscriptions: %d", got.Code)
	}
	if len(subs.subscribed) != 0 {
		t.Fatalf("subscribed %+v", subs.subscribed)
	}
}

// TestSubscribeRateLimits (plan 5C-3 R7): 5 a client address and 10
// minutes, 3 an e-mail address and hour (whatever its case or client).
func TestSubscribeRateLimits(t *testing.T) {
	w, _ := subsWorld("")
	for i := range 5 {
		if rec := w.post("/status/acme", fmt.Sprintf("email=a%d%%40example.com", i), "192.0.2.1"); rec.Code != http.StatusOK {
			t.Fatalf("post %d: %d", i, rec.Code)
		}
	}
	if rec := w.post("/status/acme", "email=z%40example.com", "192.0.2.1"); rec.Code != http.StatusTooManyRequests || strings.Contains(rec.Body.String(), "example.com") {
		t.Fatalf("sixth post: %d", rec.Code)
	}
	for i, addr := range []string{"Same@Example.com", "same@example.com", "same@EXAMPLE.com"} {
		if rec := w.post("/status/acme", "email="+url.QueryEscape(addr), fmt.Sprintf("198.51.100.%d", i)); rec.Code != http.StatusOK {
			t.Fatalf("address post %d: %d", i, rec.Code)
		}
	}
	if rec := w.post("/status/acme", "email=SAME%40example.com", "198.51.100.9"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("fourth post of one address: %d", rec.Code)
	}
	w.now = w.now.Add(time.Hour)
	if rec := w.post("/status/acme", "email=same%40example.com", "198.51.100.9"); rec.Code != http.StatusOK {
		t.Fatalf("an hour later: %d", rec.Code)
	}
}

// TestGetNeverActs (plan 5C-3 R5): opening a confirmation or unsubscribe
// link shows a button and does nothing, on any slug or page host, without
// reading the page.
func TestGetNeverActs(t *testing.T) {
	w, subs := subsWorld("status.example.com")
	reads := w.pages.reads
	var bodies []string
	for _, target := range []string{"/status/acme/confirm?t=TOKEN", "/status/nope/confirm?t=TOKEN", "http://acme.status.example.com/confirm?t=TOKEN"} {
		rec := w.get(target, "Accept-Language", "en")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<form method="post">`) || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", target, rec.Code, rec.Body.String())
		}
		bodies = append(bodies, rec.Body.String())
	}
	if bodies[0] != bodies[1] || bodies[0] != bodies[2] {
		t.Fatal("the confirmation page depends on the page")
	}
	if rec := w.get("/status/acme/unsubscribe?t=TOKEN", "Accept-Language", "de"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Abbestellen") {
		t.Fatalf("unsubscribe page: %d %s", rec.Code, rec.Body.String())
	}
	if len(subs.confirmed)+len(subs.unsubscribe) != 0 || w.pages.reads != reads {
		t.Fatalf("a GET acted: %v %v, %d reads", subs.confirmed, subs.unsubscribe, w.pages.reads-reads)
	}
	if rec := w.get("/status/acme/confirm/extra?t=x"); rec.Code != http.StatusNotFound {
		t.Fatalf("a deeper path: %d", rec.Code)
	}
}

// TestConfirmAndOneClickUnsubscribe (plan 5C-3 R5): the POSTs act; the
// RFC 8058 body is an unsubscribe like the button's; an unknown token's
// unsubscribe answers the same.
func TestConfirmAndOneClickUnsubscribe(t *testing.T) {
	w, subs := subsWorld("")
	subs.confirmOK = true
	rec := w.post("/status/acme/confirm?t=GOOD", "", "192.0.2.1", "Accept-Language", "en")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Acme &lt;Services&gt;") || !strings.Contains(rec.Body.String(), "confirmed") {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	subs.confirmOK = false
	if rec := w.post("/status/acme/confirm?t=OLD", "", "192.0.2.1", "Accept-Language", "en"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "no longer valid") {
		t.Fatalf("stale confirm: %d %s", rec.Code, rec.Body.String())
	}
	one := w.post("/status/acme/unsubscribe?t=U1", "List-Unsubscribe=One-Click", "192.0.2.1")
	two := w.post("/status/other/unsubscribe?t=UNKNOWN", "", "192.0.2.1")
	if one.Code != http.StatusOK || one.Body.String() != two.Body.String() || !strings.Contains(one.Body.String(), "unsubscribed") {
		t.Fatalf("unsubscribe: %d %s / %s", one.Code, one.Body.String(), two.Body.String())
	}
	if fmt.Sprint(subs.confirmed) != "[GOOD OLD]" || fmt.Sprint(subs.unsubscribe) != "[U1 UNKNOWN]" {
		t.Fatalf("calls %v %v", subs.confirmed, subs.unsubscribe)
	}
}

// TestLinkPostsAreLimited (plan 5C-3 R7): 20 link POSTs a client address
// and 10 minutes.
func TestLinkPostsAreLimited(t *testing.T) {
	w, subs := subsWorld("")
	subs.valid = map[string]uuid.UUID{}
	for i := range 20 {
		if rec := w.post("/status/acme/unsubscribe?t=x", "", "192.0.2.7"); rec.Code != http.StatusOK {
			t.Fatalf("post %d: %d", i, rec.Code)
		}
	}
	if rec := w.post("/status/acme/confirm?t=x", "", "192.0.2.7"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("21st post: %d", rec.Code)
	}
}

// TestValidOneClickUnsubscribesAreNeverLimited (fix rounds 1 and 2, I2,
// N1): a mail provider's one-click POSTs come from few addresses; every
// one whose token names a subscriber is answered, past the link limit and
// the page's limit, even from an address that spent its budget on forged
// tokens; forged tokens are limited per address.
func TestValidOneClickUnsubscribesAreNeverLimited(t *testing.T) {
	w, subs := subsWorld("")
	subs.valid = map[string]uuid.UUID{}
	for i := range RateLimit + 10 {
		subs.valid[fmt.Sprintf("V%d", i)] = uuid.New()
	}
	for i := range LinkPostsPerAddress {
		if rec := w.post("/status/acme/unsubscribe?t=GUESS", "List-Unsubscribe=One-Click", "203.0.113.5"); rec.Code != http.StatusOK {
			t.Fatalf("guess %d: %d", i, rec.Code)
		}
	}
	if rec := w.post("/status/acme/unsubscribe?t=GUESS", "List-Unsubscribe=One-Click", "203.0.113.5"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("guess past the limit: %d", rec.Code)
	}
	for i := range RateLimit + 10 {
		rec := w.post(fmt.Sprintf("/status/acme/unsubscribe?t=V%d", i), "List-Unsubscribe=One-Click", "203.0.113.5")
		if rec.Code != http.StatusOK {
			t.Fatalf("valid one-click %d: %d", i, rec.Code)
		}
	}
	if len(subs.unsubscribe) != RateLimit+10 {
		t.Fatalf("%d unsubscribes reached the service, want only the valid ones", len(subs.unsubscribe))
	}
}

// TestReplayedTokenReadsAtMostThrice (fix round 2, N1): a burst of
// replays of one used token, from many addresses at once, reaches the
// database at most UnsubscribeReadsPerSubscriber times.
func TestReplayedTokenReadsAtMostThrice(t *testing.T) {
	w, subs := subsWorld("")
	subs.valid = map[string]uuid.UUID{"USED": uuid.New()}
	subs.used = map[string]bool{"USED": true}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.post("/status/acme/unsubscribe?t=USED", "List-Unsubscribe=One-Click", fmt.Sprintf("198.51.100.%d", 100+i))
		}()
	}
	wg.Wait()
	if n := len(subs.unsubscribe); n == 0 || n > UnsubscribeReadsPerSubscriber {
		t.Fatalf("%d reads for one used token, want 1 to %d", n, UnsubscribeReadsPerSubscriber)
	}
}

// TestFormActionIsThePage (fix round 1, M1): an answer with a form lets it
// post to that page's own URL and nowhere else; every other answer allows
// no form; a host or path no source can carry allows none either.
func TestFormActionIsThePage(t *testing.T) {
	w, _ := subsWorld("status.example.com")
	formAction := func(rec *httptest.ResponseRecorder) string {
		for _, d := range strings.Split(rec.Header().Get("Content-Security-Policy"), ";") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(d), "form-action "); ok {
				return v
			}
		}
		return ""
	}
	get := func(target string, tls bool, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if tls {
			req.TLS = &tlsState
		}
		if host != "" {
			req.Host = host
		}
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, req)
		return rec
	}
	for _, c := range []struct {
		target string
		tls    bool
		host   string
		want   string
	}{
		{"/status/acme", false, "", "http://example.com/status/acme"},
		{"/status/acme", true, "pages.example.org:8446", "https://pages.example.org:8446/status/acme"},
		{"http://acme.status.example.com/", false, "", "http://acme.status.example.com/"},
		{"/status/acme/confirm?t=x", false, "", "http://example.com/status/acme/confirm"},
		{"http://acme.status.example.com/unsubscribe?t=x", true, "", "https://acme.status.example.com/unsubscribe"},
		{"/status/nope", false, "", "'none'"},
		{"/status/acme/summary.json", false, "", "'none'"},
		{"/status/acme", false, "bad;host", "'none'"},
	} {
		if got := formAction(get(c.target, c.tls, c.host)); got != c.want {
			t.Errorf("%s (tls %v, host %q): form-action %s, want %s", c.target, c.tls, c.host, got, c.want)
		}
	}
	if got := formAction(w.post("/status/acme", "email=a%40example.com", "192.0.2.50")); got != "'none'" {
		t.Errorf("the subscribe answer: form-action %s", got)
	}
	w.pages.page.Subscribe = false
	w.now = w.now.Add(time.Minute)
	if got := formAction(get("/status/acme", false, "")); got != "'none'" {
		t.Errorf("a page without the form: form-action %s", got)
	}
}

var tlsState tls.ConnectionState

// TestOneClickUnsubscribe (plan Review Focus; fix round 1, M5): a mail
// program's RFC 8058 POST, with the body List-Unsubscribe=One-Click and no
// browser headers, unsubscribes on the path form and on a page host, and
// is never cached.
func TestOneClickUnsubscribe(t *testing.T) {
	w, subs := subsWorld("status.example.com")
	for _, target := range []string{"/status/acme/unsubscribe?t=ONE", "http://acme.status.example.com/unsubscribe?t=TWO"} {
		rec := w.post(target, "List-Unsubscribe=One-Click", "198.51.100.20")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d %q", target, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if fmt.Sprint(subs.unsubscribe) != "[ONE TWO]" {
		t.Fatalf("unsubscribed %v", subs.unsubscribe)
	}
}

// TestPathFormActionFromTheConfiguredAddresses (fix round 2, N2): on the
// path form the form's target comes from the configured base URLs, so a
// proxy that rewrites Host does not break it; page hosts keep their Host.
func TestPathFormActionFromTheConfiguredAddresses(t *testing.T) {
	w, subs := subsWorld("status.example.com")
	w.h = New(Deps{Pages: w.pages, Subscriptions: subs, Domain: "status.example.com", Clock: func() time.Time { return w.now },
		PathOrigins: []string{"https://status.example.org/", "https://pulsix.example.org:8443", "https://status.example.org", "javascript:x", "https://bad;host"}})
	for _, c := range []struct{ target, host, want string }{
		{"/status/acme", "pulsix:8080", "https://status.example.org/status/acme https://pulsix.example.org:8443/status/acme"},
		{"/status/acme/unsubscribe?t=x", "pulsix:8080", "https://status.example.org/status/acme/unsubscribe https://pulsix.example.org:8443/status/acme/unsubscribe"},
		{"http://acme.status.example.com/", "", "http://acme.status.example.com/"},
	} {
		req := httptest.NewRequest(http.MethodGet, c.target, nil)
		if c.host != "" {
			req.Host = c.host
		}
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, req)
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "form-action "+c.want+";") {
			t.Errorf("%s via %q: CSP %q, want form-action %s", c.target, c.host, csp, c.want)
		}
	}
}
