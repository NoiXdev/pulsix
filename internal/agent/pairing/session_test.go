package pairing

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestPairPageNeedsSession: without the session the hand-off starts, or
// with another one, the page creates, shows and decides nothing (review
// finding 1: another local account cannot pair the device).
func TestPairPageNeedsSession(t *testing.T) {
	p := &fakePairer{info: acmeInfo(true)}
	s, _ := newTestService(t, p)
	h := sessionHandler(t, s)
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	wrong := func(r *http.Request) {
		anonymous(r)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "not-a-session"})
	}
	for name, edit := range map[string]func(*http.Request){"no cookie": anonymous, "wrong cookie": wrong} {
		t.Run(name, func(t *testing.T) {
			if rec := pageDo(t, h, "GET", "/pair", nil, edit); rec.Code != http.StatusForbidden ||
				!strings.Contains(rec.Body.String(), "open the Pulsix Agent app") || strings.Contains(rec.Body.String(), `action="/pair"`) {
				t.Fatalf("GET /pair = %d %s", rec.Code, rec.Body.String())
			}
			if rec := pageDo(t, h, "POST", "/pair", url.Values{"link": {goodLink}}, edit); rec.Code != http.StatusForbidden {
				t.Fatalf("paste = %d", rec.Code)
			}
			for _, path := range []string{"/pair/confirm", "/pair/cancel"} {
				if rec := pageDo(t, h, "POST", path, url.Values{"r": {id}}, edit); rec.Code != http.StatusForbidden {
					t.Fatalf("%s = %d", path, rec.Code)
				}
			}
			if rec := pageDo(t, h, "GET", "/pair?r="+id, nil, edit); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Acme") {
				t.Fatalf("view = %d %s", rec.Code, rec.Body.String())
			}
		})
	}
	// Another session (another browser the hand-off also opened) sees
	// and decides only its own requests.
	secret, _ := s.Grant("")
	other, _, err := s.Redeem(secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(other, id); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("confirm from another session = %v", err)
	}
	if v, _ := s.Get(sess(t, s), id); v.Status != StatusAsk {
		t.Fatalf("status = %v", v.Status)
	}
	if _, ex := p.count(); ex != 0 {
		t.Fatal("exchanged without the owner's yes")
	}
	// A same-site page (another port on localhost) is refused as well.
	if rec := pageDo(t, h, "POST", "/pair/confirm", url.Values{"r": {id}}, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }); rec.Code != http.StatusForbidden {
		t.Fatalf("same-site confirm = %d", rec.Code)
	}
}

// TestPairPageRedeemsTheSecret: the hand-off's URL sets the session cookie
// (HttpOnly, SameSite=Strict, Path=/pair) and opens the request it carried.
func TestPairPageRedeemsTheSecret(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	h := s.Handler()
	secret, err := s.Grant(goodLink)
	if err != nil {
		t.Fatal(err)
	}
	if pv, _ := p.count(); pv != 0 {
		t.Fatal("a grant contacted the manager")
	}
	rec := pageDo(t, h, "GET", "/pair?s="+url.QueryEscape(secret), nil)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/pair?r=") {
		t.Fatalf("redeem = %d %v", rec.Code, rec.Header())
	}
	var c *http.Cookie
	for _, k := range rec.Result().Cookies() {
		if k.Name == sessionCookie {
			c = k
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/pair" || c.Value == "" {
		t.Fatalf("cookie = %+v", c)
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/pair?r=")
	settleFor(t, s, c.Value, id)
	body := pageDo(t, h, "GET", "/pair?r="+id, nil, func(r *http.Request) { r.AddCookie(c) }).Body.String()
	if !strings.Contains(body, "<bdi>Acme</bdi>") {
		t.Fatalf("question = %s", body)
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
	// Sessions expire.
	session := sess(t, s)
	clock.advance(sessionTTL)
	if s.HasSession(session) {
		t.Fatal("a session outlived its time")
	}
	s.SetActive(false)
	if _, err := s.Grant(""); !errors.Is(err, ErrEnrolled) {
		t.Fatalf("enrolled = %v", err)
	}
}

func settleFor(t *testing.T, s *Service, session, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if v, ok := s.Get(session, id); !ok || v.Status != StatusPreviewing {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("still previewing")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
