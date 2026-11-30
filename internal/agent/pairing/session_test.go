package pairing

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestPairPageNeedsSession: without the session the hand-off starts, with
// another one, or on another path, the page creates, shows and decides
// nothing (review finding 1, re-review A).
func TestPairPageNeedsSession(t *testing.T) {
	p := &fakePairer{info: acmeInfo(true)}
	s, _ := newTestService(t, p)
	ask := open(t, s, goodLink)
	h := s.Handler()
	other := open(t, s, "")
	for name, edit := range map[string]func(*http.Request){
		"no cookie":    func(*http.Request) {},
		"wrong cookie": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "not-a-session"}) },
		// A live cookie of another session, sent to this session's path.
		"other session": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: other.cookie.Value}) },
	} {
		t.Run(name, func(t *testing.T) {
			for _, rq := range []struct {
				method, path string
				form         url.Values
			}{
				{"GET", ask.base, nil},
				{"POST", ask.base, url.Values{"link": {goodLink}}},
				{"POST", ask.base + "confirm", url.Values{}},
				{"POST", ask.base + "cancel", url.Values{}},
			} {
				rec := pageDo(t, h, rq.method, rq.path, rq.form, edit)
				if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Acme") {
					t.Fatalf("%s %s = %d %s", rq.method, rq.path, rec.Code, rec.Body.String())
				}
			}
		})
	}
	if rec := pageDo(t, h, "GET", "/pair", nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "open the Pulsix Agent app") {
		t.Fatalf("GET /pair = %d %s", rec.Code, rec.Body.String())
	}
	if v, _ := s.Get(ask.cookie.Value, ask.request()); v.Status != StatusAsk {
		t.Fatalf("status = %v", v.Status)
	}
	if _, ex := p.count(); ex != 0 {
		t.Fatal("exchanged without the owner's yes")
	}
}

// TestSessionCookieStaysOnItsPath: the cookie is HttpOnly, SameSite=Strict
// and scoped to the session's own secret path, so a page on another
// loopback port of the same browser never receives it (re-review A).
func TestSessionCookieStaysOnItsPath(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	b := open(t, s, goodLink)
	c := b.cookie
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != int(sessionTTL/time.Second) {
		t.Fatalf("cookie = %+v", c)
	}
	path, _ := s.SessionPath(c.Value)
	if c.Path != "/pair/"+path+"/" || len(path) < 20 || c.Path == "/pair" {
		t.Fatalf("cookie path = %q", c.Path)
	}
	if sessionTTL > 10*time.Minute {
		t.Fatalf("session lifetime %v", sessionTTL)
	}
}

// TestSessionMakesOneRequest: a session makes one request; one that came
// with a link pastes nothing; and once its request has finished it can
// only show the outcome (re-review A).
func TestSessionMakesOneRequest(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)

	linked := open(t, s, goodLink)
	if rec := linked.do("POST", linked.base, url.Values{"link": {goodLink}}); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "already used") {
		t.Fatalf("a second link = %d %s", rec.Code, rec.Body.String())
	}

	paste := open(t, s, "")
	paste.do("POST", paste.base, url.Values{"link": {goodLink}})
	if _, err := s.Submit(paste.cookie.Value, goodLink); !errors.Is(err, ErrSessionUsed) {
		t.Fatalf("a second request = %v", err)
	}

	// Cancelled: the outcome shows, nothing else is possible.
	settle(t, s, linked.request())
	linked.do("POST", linked.base+"cancel", url.Values{})
	if body := linked.page(); !strings.Contains(body, "Nothing was connected") {
		t.Fatalf("outcome = %s", body)
	}
	if err := s.Confirm(linked.cookie.Value, linked.request()); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("confirm after cancel = %v", err)
	}

	// Failed: the same.
	settle(t, s, paste.request())
	if err := s.Confirm(paste.cookie.Value, paste.request()); err != nil {
		t.Fatal(err)
	}
	waitResult(t, s)
	s.Report(paste.request(), ErrAgentUnreachable)
	if err := s.Cancel(paste.cookie.Value, paste.request()); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("cancel after the failure = %v", err)
	}
	if body := paste.page(); !strings.Contains(body, "Connecting failed") {
		t.Fatalf("outcome = %s", body)
	}
	if _, ex := p.count(); ex != 1 {
		t.Fatalf("exchanges = %d", ex)
	}
}

// TestPairPageRedeemsTheSecret: a hand-off's secret works once.
func TestPairPageRedeemsTheSecret(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	secret, err := s.Grant(goodLink)
	if err != nil {
		t.Fatal(err)
	}
	if pv, _ := p.count(); pv != 0 {
		t.Fatal("a grant contacted the manager")
	}
	h := s.Handler()
	if rec := pageDo(t, h, "GET", "/pair?s="+url.QueryEscape(secret), nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("redeem = %d", rec.Code)
	}
	if rec := pageDo(t, h, "GET", "/pair?s="+url.QueryEscape(secret), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("second use = %d", rec.Code)
	}
}

func TestGrantLimits(t *testing.T) {
	s, clock := newTestService(t, &fakePairer{info: acmeInfo(false)})
	if _, err := s.Grant("nonsense"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("bad link = %v", err)
	}
	secret, _ := s.Grant("")
	clock.advance(grantTTL)
	if _, _, err := s.Redeem(secret); !errors.Is(err, ErrNoSession) {
		t.Fatalf("expired grant = %v", err)
	}
	for i := 0; i < maxGrants; i++ {
		if _, err := s.Grant(""); err != nil {
			t.Fatalf("grant %d: %v", i, err)
		}
	}
	if _, err := s.Grant(""); !errors.Is(err, ErrBusy) {
		t.Fatalf("one grant too many = %v", err)
	}
	// Redeemed grants free their slot, but the per-minute cap holds.
	clock.advance(grantTTL)
	for i := 0; i < grantsPerMinute; i++ {
		secret, err := s.Grant("")
		if err != nil {
			t.Fatalf("grant %d: %v", i, err)
		}
		if _, _, err := s.Redeem(secret); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Grant(""); !errors.Is(err, ErrBusy) {
		t.Fatalf("over the minute's cap = %v", err)
	}
	clock.advance(time.Minute)
	if _, err := s.Grant(""); err != nil {
		t.Fatalf("after a minute: %v", err)
	}
	// Sessions end ten minutes after their last use.
	session := newSession(t, s)
	clock.advance(sessionTTL / 2)
	if _, ok := s.SessionPath(session); !ok {
		t.Fatal("a used session ended early")
	}
	clock.advance(sessionTTL - time.Second)
	if _, ok := s.SessionPath(session); !ok {
		t.Fatal("use did not extend the session")
	}
	clock.advance(sessionTTL)
	if _, ok := s.SessionPath(session); ok {
		t.Fatal("an idle session outlived its time")
	}
	s.SetActive(false)
	if _, err := s.Grant(""); !errors.Is(err, ErrEnrolled) {
		t.Fatalf("enrolled = %v", err)
	}
}
