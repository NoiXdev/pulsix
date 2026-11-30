package pairing

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// pageDo sends one request to the page as a loopback browser would.
func pageDo(t *testing.T, h http.Handler, method, target string, form url.Values, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.RemoteAddr = "127.0.0.1:50000"
	req.Host = "127.0.0.1:8742"
	for _, e := range edit {
		e(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// browser is one browser the hand-off opened: it holds the session
// cookie and sends it only below the cookie's path, as a browser does.
type browser struct {
	t      *testing.T
	s      *Service
	h      http.Handler
	cookie *http.Cookie
	base   string
}

// open follows a hand-off's URL for link ("" opens the paste form).
func open(t *testing.T, s *Service, link string) *browser {
	t.Helper()
	secret, err := s.Grant(link)
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	b := &browser{t: t, s: s, h: s.Handler()}
	rec := pageDo(t, b.h, "GET", "/pair?s="+url.QueryEscape(secret), nil)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			b.cookie = c
		}
	}
	if rec.Code != http.StatusSeeOther || b.cookie == nil || rec.Header().Get("Location") != b.cookie.Path {
		t.Fatalf("redeem = %d %v", rec.Code, rec.Header())
	}
	b.base = b.cookie.Path
	if link != "" {
		settle(t, s, b.request())
	}
	return b
}

// do sends a request with the cookie when the path lies below its path.
func (b *browser) do(method, target string, form url.Values, edit ...func(*http.Request)) *httptest.ResponseRecorder {
	b.t.Helper()
	withCookie := func(r *http.Request) {
		if strings.HasPrefix(r.URL.Path, b.cookie.Path) {
			r.AddCookie(&http.Cookie{Name: b.cookie.Name, Value: b.cookie.Value})
		}
	}
	return pageDo(b.t, b.h, method, target, form, append([]func(*http.Request){withCookie}, edit...)...)
}

func (b *browser) page() string { return b.do("GET", b.base, nil).Body.String() }

// request is the session's request, registered with its owner so settle
// can read it.
func (b *browser) request() string {
	id := b.s.SessionRequest(b.cookie.Value)
	if id != "" {
		owners.Store(id, b.cookie.Value)
	}
	return id
}

func TestPairPageFlow(t *testing.T) {
	p := &fakePairer{info: acmeInfo(true)}
	s, _ := newTestService(t, p)

	paste := open(t, s, "")
	body := paste.page()
	if !strings.Contains(body, `action="`+paste.base+`"`) || !strings.Contains(body, "<textarea") {
		t.Fatalf("paste form = %s", body)
	}
	if rec := paste.do("POST", paste.base, url.Values{"link": {goodLink}}); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != paste.base {
		t.Fatalf("paste = %d %v", rec.Code, rec.Header())
	}
	settle(t, s, paste.request())
	body = paste.page()
	for _, want := range []string{
		"Connect this device to <bdi>Acme</bdi> at <bdi>r.example</bdi>?",
		"This device will also check other hosts on your network.",
		"The device connects to <bdi>agents.example:8444</bdi>",
		`action="` + paste.base + `confirm"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("question lacks %q:\n%s", want, body)
		}
	}
	if rec := paste.do("POST", paste.base+"confirm", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("confirm = %d", rec.Code)
	}
	res := waitResult(t, s)
	if !res.Record.Probing {
		t.Fatal("the yes to the probing line did not record consent")
	}
	if body := paste.page(); !strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("connecting page = %s", body)
	}
	s.Enrolled(paste.request())
	if body := paste.page(); !strings.Contains(body, "This device is connected to <bdi>Acme</bdi>.") {
		t.Fatalf("connected page = %s", body)
	}
}

func TestPairPageGermanAndNoProbingLine(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	de := func(r *http.Request) { r.Header.Set("Accept-Language", "de-DE,de;q=0.9,en;q=0.5") }
	b := open(t, s, goodLink)
	body := b.do("GET", b.base, nil, de).Body.String()
	if !strings.Contains(body, "Dieses Gerät mit <bdi>Acme</bdi> auf <bdi>r.example</bdi> verbinden?") || strings.Contains(body, "prüft außerdem") {
		t.Fatalf("german question = %s", body)
	}
	paste := open(t, s, "")
	if rec := paste.do("POST", paste.base, url.Values{"link": {"nonsense"}}, de); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "keine gültige Verbindungszeichenfolge") {
		t.Fatalf("invalid paste = %d %s", rec.Code, rec.Body.String())
	}
}

// TestDisplayNameIsIsolated: the manager-supplied name is cleaned, escaped
// and rendered isolated, so it cannot reorder or forge the question
// (3.137b fix round 1, R27 note).
func TestDisplayNameIsIsolated(t *testing.T) {
	info := acmeInfo(false)
	info.DisplayName = CleanDisplayName("Evil\u202e<b>moc.knab</b>\u202c")
	s, _ := newTestService(t, &fakePairer{info: info})
	body := open(t, s, goodLink).page()
	if !strings.Contains(body, "<bdi>Evil&lt;b&gt;moc.knab&lt;/b&gt;</bdi>") || strings.Contains(body, "\u202e") {
		t.Fatalf("name not isolated:\n%s", body)
	}
}

// TestPairRoutesLoopbackOnly: neither the network nor a rebinding site
// reaches the page (plan R4).
func TestPairRoutesLoopbackOnly(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	b := open(t, s, "")
	for name, edit := range map[string]func(*http.Request){
		"network peer":    func(r *http.Request) { r.RemoteAddr = "192.0.2.10:4000" },
		"rebinding host":  func(r *http.Request) { r.Host = "evil.example:8742" },
		"no port in peer": func(r *http.Request) { r.RemoteAddr = "127.0.0.1" },
	} {
		if rec := b.do("POST", b.base, url.Values{"link": {goodLink}}, edit); rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("%s: %d", name, rec.Code)
		}
	}
	if rec := b.do("GET", b.base, nil, func(r *http.Request) { r.Host = "[::1]:8742"; r.RemoteAddr = "[::1]:5000" }); rec.Code != 200 {
		t.Fatalf("ipv6 loopback = %d", rec.Code)
	}
}

// TestPairRoutesRefuseCrossOrigin: another site's page cannot submit,
// confirm or cancel through the visitor's browser.
func TestPairRoutesRefuseCrossOrigin(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	ask := open(t, s, goodLink)
	paste := open(t, s, "")
	cross := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
	origin := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }
	sameSite := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }
	for _, edit := range []func(*http.Request){cross, origin, sameSite} {
		if rec := ask.do("POST", ask.base+"confirm", url.Values{}, edit); rec.Code != http.StatusForbidden {
			t.Fatalf("cross-origin confirm = %d", rec.Code)
		}
		if rec := paste.do("POST", paste.base, url.Values{"link": {goodLink}}, edit); rec.Code != http.StatusForbidden {
			t.Fatalf("cross-origin paste = %d", rec.Code)
		}
	}
	select {
	case r := <-s.Results():
		t.Fatalf("enrolled through a cross-origin post: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if pv, ex := p.count(); pv != 1 || ex != 0 {
		t.Fatalf("previews %d, exchanges %d", pv, ex)
	}
}

func TestPairPageStates(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	b := open(t, s, goodLink)
	if rec := b.do("POST", b.base+"cancel", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("cancel = %d", rec.Code)
	}
	if body := b.page(); !strings.Contains(body, "Nothing was connected") {
		t.Fatalf("cancelled = %s", body)
	}
	p.mu.Lock()
	p.previewErr = ErrMismatch
	p.mu.Unlock()
	if body := open(t, s, goodLink).page(); !strings.Contains(body, "did not come from the organization") {
		t.Fatalf("unusable = %s", body)
	}
	paste := open(t, s, "")
	s.SetActive(false)
	for _, rec := range []*httptest.ResponseRecorder{
		paste.do("GET", paste.base, nil),
		paste.do("POST", paste.base, url.Values{"link": {goodLink}}),
		pageDo(t, s.Handler(), "GET", "/pair", nil),
	} {
		if !strings.Contains(rec.Body.String(), "already connected") {
			t.Fatalf("enrolled = %d %s", rec.Code, rec.Body.String())
		}
	}
}

// TestWhyNamesTheCause: the page says which part failed (review finding 3).
func TestWhyNamesTheCause(t *testing.T) {
	for err, want := range map[error]string{
		ErrAgentUnreachable: "could not reach the server's agent connection",
		ErrCertName:         "certificate does not match its agent address",
		ErrEnrolFailed:      "refused to connect this device",
		ErrRefused:          "may have expired",
	} {
		if got := english.why(fmt.Errorf("%w: detail", err)); !strings.Contains(got, want) {
			t.Errorf("why(%v) = %q", err, got)
		}
		if german.why(err) == english.why(err) {
			t.Errorf("no German text for %v", err)
		}
	}
}

// TestPairPageNamesThePreviousConnection: an agent whose earlier pairing
// lapsed (its certificate expired) names it before it is paired again with
// the same server (review finding 10, owner decision on R20).
func TestPairPageNamesThePreviousConnection(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	s.SetLock(func() *Lock { return &Lock{DisplayName: "Old \u202eCorp", CAFingerprint: testCA} })
	if body := open(t, s, "").page(); !strings.Contains(body, "was connected to <bdi>Old Corp</bdi> before") {
		t.Fatalf("paste form lacks the hint:\n%s", body)
	}
	if body := open(t, s, goodLink).page(); !strings.Contains(body, "<bdi>Old Corp</bdi>") {
		t.Fatalf("question lacks the hint:\n%s", body)
	}
}
