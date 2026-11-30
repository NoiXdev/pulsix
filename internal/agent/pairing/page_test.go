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
// anonymous marks a request sent without the test's session cookie.
func anonymous(r *http.Request) { r.Header.Set("X-Test-Anonymous", "1") }

// sessionHandler is s's page with the test's session cookie on every
// request not marked anonymous.
func sessionHandler(t *testing.T, s *Service) http.Handler {
	t.Helper()
	session := sess(t, s)
	h := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Anonymous") == "" {
			if _, err := r.Cookie(sessionCookie); err != nil {
				r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
			}
		}
		r.Header.Del("X-Test-Anonymous")
		h.ServeHTTP(w, r)
	})
}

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

func requestID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || u.Path != "/pair" || u.Query().Get("r") == "" {
		t.Fatalf("location = %q", rec.Header().Get("Location"))
	}
	return u.Query().Get("r")
}

func TestPairPageFlow(t *testing.T) {
	p := &fakePairer{info: acmeInfo(true)}
	s, _ := newTestService(t, p)
	h := sessionHandler(t, s)

	rec := pageDo(t, h, "GET", "/pair", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `action="/pair"`) ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("paste form = %d %s", rec.Code, rec.Body.String())
	}
	id := requestID(t, pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}))
	settle(t, s, id)
	body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String()
	for _, want := range []string{
		"Connect this device to <bdi>Acme</bdi> at <bdi>r.example</bdi>?",
		"This device will also check other hosts on your network.",
		"The device connects to <bdi>agents.example:8444</bdi>",
		`action="/pair/confirm"`, `value="` + id + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("question lacks %q:\n%s", want, body)
		}
	}
	if requestID(t, pageDo(t, h, "POST", "/pair/confirm", url.Values{"r": {id}})) != id {
		t.Fatal("confirm went elsewhere")
	}
	res := waitResult(t, s)
	if !res.Record.Probing {
		t.Fatal("the yes to the probing line did not record consent")
	}
	if rec := pageDo(t, h, "GET", "/pair?r="+id, nil); !strings.Contains(rec.Body.String(), `http-equiv="refresh"`) {
		t.Fatalf("connecting page = %s", rec.Body.String())
	}
	s.Report(id, nil)
	if body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String(); !strings.Contains(body, "This device is connected to <bdi>Acme</bdi>.") {
		t.Fatalf("connected page = %s", body)
	}
}

func TestPairPageGermanAndNoProbingLine(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	h := sessionHandler(t, s)
	de := func(r *http.Request) { r.Header.Set("Accept-Language", "de-DE,de;q=0.9,en;q=0.5") }
	id := requestID(t, pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}, de))
	settle(t, s, id)
	body := pageDo(t, h, "GET", "/pair?r="+id, nil, de).Body.String()
	if !strings.Contains(body, "Dieses Gerät mit <bdi>Acme</bdi> auf <bdi>r.example</bdi> verbinden?") || strings.Contains(body, "prüft außerdem") {
		t.Fatalf("german question = %s", body)
	}
	if rec := pageDo(t, h, "POST", "/pair", url.Values{"link": {"nonsense"}}, de); rec.Code != 400 ||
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
	h := sessionHandler(t, s)
	id := requestID(t, pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}))
	settle(t, s, id)
	body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String()
	if !strings.Contains(body, "<bdi>Evil&lt;b&gt;moc.knab&lt;/b&gt;</bdi>") || strings.Contains(body, "\u202e") {
		t.Fatalf("name not isolated:\n%s", body)
	}
}

// TestPairRoutesLoopbackOnly: neither the network nor a rebinding site
// reaches the page (plan R4).
func TestPairRoutesLoopbackOnly(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	h := sessionHandler(t, s)
	for name, edit := range map[string]func(*http.Request){
		"network peer":    func(r *http.Request) { r.RemoteAddr = "192.0.2.10:4000" },
		"rebinding host":  func(r *http.Request) { r.Host = "evil.example:8742" },
		"no port in peer": func(r *http.Request) { r.RemoteAddr = "127.0.0.1" },
	} {
		if rec := pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}, edit); rec.Code != http.StatusMisdirectedRequest {
			t.Fatalf("%s: %d", name, rec.Code)
		}
	}
	if rec := pageDo(t, h, "GET", "/pair", nil, func(r *http.Request) { r.Host = "[::1]:8742"; r.RemoteAddr = "[::1]:5000" }); rec.Code != 200 {
		t.Fatalf("ipv6 loopback = %d", rec.Code)
	}
}

// TestPairRoutesRefuseCrossOrigin: another site's page cannot submit,
// confirm or cancel through the visitor's browser.
func TestPairRoutesRefuseCrossOrigin(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	h := sessionHandler(t, s)
	id, _ := submitSettled(t, s, goodLink)
	cross := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
	origin := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }
	for _, edit := range []func(*http.Request){cross, origin} {
		if rec := pageDo(t, h, "POST", "/pair/confirm", url.Values{"r": {id}}, edit); rec.Code != http.StatusForbidden {
			t.Fatalf("cross-origin confirm = %d", rec.Code)
		}
		if rec := pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}, edit); rec.Code != http.StatusForbidden {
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
	h := sessionHandler(t, s)
	if rec := pageDo(t, h, "GET", "/pair?r=unknown", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "expired") {
		t.Fatalf("unknown = %d %s", rec.Code, rec.Body.String())
	}
	id := requestID(t, pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}))
	settle(t, s, id)
	requestID(t, pageDo(t, h, "POST", "/pair/cancel", url.Values{"r": {id}}))
	if body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String(); !strings.Contains(body, "Nothing was connected") {
		t.Fatalf("cancelled = %s", body)
	}
	p.mu.Lock()
	p.previewErr = ErrMismatch
	p.mu.Unlock()
	id = requestID(t, pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}))
	settle(t, s, id)
	if body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String(); !strings.Contains(body, "did not come from the organization") {
		t.Fatalf("unusable = %s", body)
	}
	s.SetActive(false)
	for _, rec := range []*httptest.ResponseRecorder{
		pageDo(t, h, "GET", "/pair", nil),
		pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}),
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
// lapsed (its certificate expired) says so before it is paired again
// (review finding 10).
func TestPairPageNamesThePreviousConnection(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	s.SetPrevious("Old \u202eCorp")
	h := sessionHandler(t, s)
	for _, path := range []string{"/pair"} {
		body := pageDo(t, h, "GET", path, nil).Body.String()
		if !strings.Contains(body, "was connected to <bdi>Old Corp</bdi> before") {
			t.Fatalf("%s lacks the hint:\n%s", path, body)
		}
	}
	id, _ := submitSettled(t, s, goodLink)
	if body := pageDo(t, h, "GET", "/pair?r="+id, nil).Body.String(); !strings.Contains(body, "<bdi>Old Corp</bdi>") {
		t.Fatalf("question lacks the hint:\n%s", body)
	}
}
