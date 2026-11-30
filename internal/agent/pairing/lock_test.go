package pairing

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

// otherCA is a CA fingerprint that is not testCA.
const otherCA = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"

// TestLapsedPairingOnlyWithItsServer: an agent whose earlier pairing lapsed
// takes a link only from the server it was paired with; a record without
// a CA takes none until it is forgotten (owner decision on R20,
// 2026-11-30).
func TestLapsedPairingOnlyWithItsServer(t *testing.T) {
	for name, tc := range map[string]struct {
		lock *Lock
		ok   bool
	}{
		"no earlier pairing": {nil, true},
		"same server":        {&Lock{DisplayName: "Old Corp", CAFingerprint: testCA}, true},
		"other server":       {&Lock{DisplayName: "Old Corp", CAFingerprint: otherCA}, false},
		"record without CA":  {&Lock{DisplayName: "Old Corp"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := &fakePairer{info: acmeInfo(false)}
			s, _ := newTestService(t, p)
			lock := tc.lock
			s.SetLock(func() *Lock { return lock })
			_, err := s.Submit(newSession(t, s), goodLink)
			if tc.ok && err != nil {
				t.Fatalf("Submit = %v", err)
			}
			if !tc.ok {
				if !errors.Is(err, ErrPairedElsewhere) {
					t.Fatalf("Submit = %v, want ErrPairedElsewhere", err)
				}
				if pv, _ := p.count(); pv != 0 {
					t.Fatal("a refused link was previewed")
				}
			}
		})
	}
}

// TestLapsedPairingPageSaysHowToForget: the refusal names the old
// organization and the command that forgets it.
func TestLapsedPairingPageSaysHowToForget(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	clock := &testClock{}
	s := New(p, Options{Now: clock.Now, ForgetCommand: "sudo /Library/PulsixAgent/pulsix-agent pair --forget"})
	s.SetActive(true)
	t.Cleanup(s.Close)
	s.SetLock(func() *Lock { return &Lock{DisplayName: "Old \u202eCorp", CAFingerprint: otherCA} })

	b := open(t, s, "")
	rec := b.do("POST", b.base, url.Values{"link": {goodLink}})
	body := rec.Body.String()
	if rec.Code != 409 || !strings.Contains(body, "This device belongs to <bdi>Old Corp</bdi>.") ||
		!strings.Contains(body, "<code>sudo /Library/PulsixAgent/pulsix-agent pair --forget</code>") {
		t.Fatalf("paste of another server's link = %d %s", rec.Code, body)
	}
	// Through the hand-off the same.
	secret, err := s.Grant(goodLink)
	if err != nil {
		t.Fatal(err)
	}
	if body := pageDo(t, s.Handler(), "GET", "/pair?s="+url.QueryEscape(secret), nil).Body.String(); !strings.Contains(body, "This device belongs to") {
		t.Fatalf("hand-off of another server's link = %s", body)
	}
	// Forgotten (the record is gone): any link.
	s.SetLock(func() *Lock { return nil })
	if _, err := s.Submit(newSession(t, s), goodLink); err != nil {
		t.Fatalf("after --forget = %v", err)
	}
}

// TestExchangeRecordsTheCA: the pairing record keeps the server's CA, so a
// lapsed device knows its server again.
func TestExchangeRecordsTheCA(t *testing.T) {
	s, _ := newTestService(t, &fakePairer{info: acmeInfo(false)})
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(owner(id), id); err != nil {
		t.Fatal(err)
	}
	if res := waitResult(t, s); res.Record.CAFingerprint != testCA {
		t.Fatalf("record CA = %q", res.Record.CAFingerprint)
	}
}
