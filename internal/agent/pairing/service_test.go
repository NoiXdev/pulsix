package pairing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakePairer struct {
	mu         sync.Mutex
	info       Info
	previewErr error
	exErr      error
	exProbing  *bool
	previews   int
	exchanges  int
}

func (f *fakePairer) Preview(context.Context, Link) (Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previews++
	return f.info, f.previewErr
}

func (f *fakePairer) Exchange(context.Context, Link) (Exchanged, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exchanges++
	if f.exErr != nil {
		return Exchanged{}, f.exErr
	}
	info := f.info
	if f.exProbing != nil {
		info.ProbingAllowed = *f.exProbing
	}
	return Exchanged{Info: info, Token: "pxa1.token"}, nil
}

func (f *fakePairer) count() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.previews, f.exchanges
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

var goodLink = linkWith("https://r.example", testCode, "agents.example:8444", testCA)

func acmeInfo(probing bool) Info {
	return Info{DisplayName: "Acme", ManagerHost: "r.example", AgentAddress: "agents.example:8444", CAFingerprint: testCA, ProbingAllowed: probing}
}

func newTestService(t *testing.T, p Pairer) (*Service, *testClock) {
	t.Helper()
	clock := &testClock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	s := New(p, Options{Now: clock.Now})
	s.SetActive(true)
	t.Cleanup(s.Close)
	return s, clock
}

func waitResult(t *testing.T, s *Service) Result {
	t.Helper()
	select {
	case r := <-s.Results():
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no result")
	}
	return Result{}
}

func TestSubmitConfirmReport(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	v, ok := s.Get(owner(id), id)
	if !ok || v.Status != StatusAsk || v.Info.DisplayName != "Acme" {
		t.Fatalf("view = %+v, %v", v, ok)
	}
	if _, ex := p.count(); ex != 0 {
		t.Fatal("exchanged before the yes")
	}
	if err := s.Confirm(owner(id), id); err != nil {
		t.Fatal(err)
	}
	res := waitResult(t, s)
	if res.ID != id || res.Token != "pxa1.token" || res.Record.ManagerAddr != "agents.example:8444" ||
		res.Record.RolloutHost != "r.example" || res.Record.DisplayName != "Acme" || res.Record.Probing {
		t.Fatalf("result = %+v", res)
	}
	if v, _ := s.Get(owner(id), id); v.Status != StatusConnecting {
		t.Fatalf("status = %v", v.Status)
	}
	s.Report(id, nil)
	if v, _ := s.Get(owner(id), id); v.Status != StatusConnected {
		t.Fatalf("status = %v", v.Status)
	}
}

// TestNothingEnrolsWithoutConfirm: a submitted, previewed request hands the
// loop nothing until the user's yes (the spec's anti-goal "silent
// enrolment").
func TestNothingEnrolsWithoutConfirm(t *testing.T) {
	p := &fakePairer{info: acmeInfo(true)}
	s, _ := newTestService(t, p)
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(owner(id), id); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm(owner(id), id); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("confirm after the no = %v", err)
	}
	select {
	case r := <-s.Results():
		t.Fatalf("result without a yes: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	if _, ex := p.count(); ex != 0 {
		t.Fatalf("exchanged %d times", ex)
	}
}

// TestConsentNeedsPreviewAndExchange: probing consent is the yes to a
// question that named probing, and the link must still allow it (owner
// decision 1).
func TestConsentNeedsPreviewAndExchange(t *testing.T) {
	no, yes := false, true
	for _, tc := range []struct {
		name      string
		preview   bool
		exchange  *bool
		consented bool
	}{
		{"both allow", true, nil, true},
		{"never asked", false, &yes, false},
		{"withdrawn since", true, &no, false},
		{"neither", false, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &fakePairer{info: acmeInfo(tc.preview), exProbing: tc.exchange}
			s, _ := newTestService(t, p)
			id, _ := submitSettled(t, s, goodLink)
			if err := s.Confirm(owner(id), id); err != nil {
				t.Fatal(err)
			}
			if got := waitResult(t, s).Record.Probing; got != tc.consented {
				t.Fatalf("probing = %v, want %v", got, tc.consented)
			}
		})
	}
}

func TestSubmitRefusals(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, clock := newTestService(t, p)
	if _, err := s.Submit(newSession(t, s), "nonsense"); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("garbage = %v", err)
	}
	for i := 0; i < maxOpenRequests; i++ {
		if _, err := submitSettled(t, s, goodLink); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := submitSettled(t, s, goodLink); !errors.Is(err, ErrBusy) {
		t.Fatalf("one too many = %v", err)
	}
	clock.advance(requestTTL)
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	clock.advance(requestTTL)
	if _, ok := s.Get(owner(id), id); ok {
		t.Fatal("an expired request is still there")
	}
	if err := s.Confirm(owner(id), id); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("confirm expired = %v", err)
	}
}

// TestEnrolledAgentRefusesPairing: closed, the service takes nothing new
// and confirms nothing (plan R9).
func TestEnrolledAgentRefusesPairing(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false)}
	s, _ := newTestService(t, p)
	id, _ := submitSettled(t, s, goodLink)
	s.SetActive(false)
	if _, err := submitSettled(t, s, goodLink); !errors.Is(err, ErrEnrolled) {
		t.Fatalf("submit = %v", err)
	}
	if err := s.Confirm(owner(id), id); !errors.Is(err, ErrEnrolled) {
		t.Fatalf("confirm = %v", err)
	}
	if pv, _ := p.count(); pv != 1 {
		t.Fatalf("previews = %d", pv)
	}
}

func TestPreviewFailureLeavesAnUnusableRequest(t *testing.T) {
	p := &fakePairer{previewErr: ErrRefused}
	s, _ := newTestService(t, p)
	id, err := submitSettled(t, s, goodLink)
	if err != nil {
		t.Fatal(err)
	}
	v, _ := s.Get(owner(id), id)
	if v.Status != StatusUnusable || !errors.Is(v.Err, ErrRefused) {
		t.Fatalf("view = %+v", v)
	}
	if err := s.Confirm(owner(id), id); !errors.Is(err, ErrUnknownRequest) {
		t.Fatalf("confirm of an unusable request = %v", err)
	}
	if _, ex := p.count(); ex != 0 {
		t.Fatal("an unusable request was exchanged")
	}
}

func TestExchangeFailureAndOneAtATime(t *testing.T) {
	p := &fakePairer{info: acmeInfo(false), exErr: ErrRefused}
	s, _ := newTestService(t, p)
	a, _ := submitSettled(t, s, goodLink)
	if err := s.Confirm(owner(a), a); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _ := s.Get(owner(a), a)
		if v.Status == StatusFailed && errors.Is(v.Err, ErrRefused) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("view = %+v", v)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The failed exchange freed the slot; a second request goes through,
	// and while it waits for the loop a third is refused.
	p.mu.Lock()
	p.exErr = nil
	p.mu.Unlock()
	b, _ := submitSettled(t, s, goodLink)
	c, _ := submitSettled(t, s, goodLink)
	if err := s.Confirm(owner(b), b); err != nil {
		t.Fatal(err)
	}
	waitResult(t, s)
	if err := s.Confirm(owner(c), c); !errors.Is(err, ErrBusy) {
		t.Fatalf("second confirm = %v", err)
	}
	s.Report(b, ErrEnrolFailed)
	if v, _ := s.Get(owner(b), b); v.Status != StatusFailed {
		t.Fatalf("status = %v", v.Status)
	}
	if err := s.Confirm(owner(c), c); err != nil {
		t.Fatalf("after the report: %v", err)
	}
}

// slowPairer holds every preview until released.
type slowPairer struct {
	fakePairer
	release chan struct{}
}

func (p *slowPairer) Preview(ctx context.Context, l Link) (Info, error) {
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	return p.fakePairer.Preview(ctx, l)
}

// TestOpenRequestLimitIsAtomic: concurrent submits cannot overrun the
// limit while their previews run (review finding 7).
func TestOpenRequestLimitIsAtomic(t *testing.T) {
	p := &slowPairer{fakePairer: fakePairer{info: acmeInfo(false)}, release: make(chan struct{})}
	s, _ := newTestService(t, p)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, busy := 0, 0
	sessions := make([]string, 2*maxOpenRequests)
	for i := range sessions {
		sessions[i] = newSession(t, s)
	}
	for i := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Submit(sessions[i], goodLink)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrBusy):
				busy++
			}
		}()
	}
	wg.Wait()
	close(p.release)
	if ok != maxOpenRequests || busy != maxOpenRequests {
		t.Fatalf("accepted %d, busy %d", ok, busy)
	}
}

// submitSettled submits through a session of its own (one request per
// session) and waits for the preview to finish.
func submitSettled(t *testing.T, s *Service, raw string) (string, error) {
	t.Helper()
	session := newSession(t, s)
	id, err := s.Submit(session, raw)
	if err == nil {
		owners.Store(id, session)
		settle(t, s, id)
	}
	return id, err
}

// settle waits until a request's preview has finished.
func settle(t *testing.T, s *Service, id string) View {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, ok := s.Get(owner(id), id)
		if !ok && owner(id) == "" {
			t.Fatalf("settle: request %s has no known session", id)
		}
		if !ok || v.Status != StatusPreviewing {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("request %s still previewing", id)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// owners maps a request to the session that made it.
var owners sync.Map

// owner is the session that made request id.
func owner(id string) string {
	v, _ := owners.Load(id)
	str, _ := v.(string)
	return str
}

// newSession opens a session as a redeemed grant would.
func newSession(t *testing.T, s *Service) string {
	t.Helper()
	cookie, _, err := s.startSession()
	if err != nil {
		t.Fatal(err)
	}
	return cookie
}
