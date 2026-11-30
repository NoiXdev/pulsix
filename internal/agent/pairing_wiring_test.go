package agent

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/noixdev/pulsix/internal/agent/pairing"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// fakeRollout is the manager's pairing calls as the loop sees them: the
// exchange hands out a token pinned to the harness CA.
type fakeRollout struct {
	mu      sync.Mutex
	token   string
	probing bool
	calls   int
}

func newFakeRollout(caInst *ca.CA, probing bool) *fakeRollout {
	_, caCert := caInst.Pool()
	tok := enrolltoken.Token{ID: testTokenID, Secret: []byte(strings.Repeat("p", 32)), CAPin: enrolltoken.Pin(caCert.Raw)}
	return &fakeRollout{token: enrolltoken.AgentString(tok), probing: probing}
}

func (f *fakeRollout) info() pairing.Info {
	return pairing.Info{DisplayName: "Acme", ManagerHost: "rollout.example", AgentAddress: "paired.example:8444",
		CAFingerprint: strings.Repeat("ab", 32), ProbingAllowed: f.probing}
}

func (f *fakeRollout) Preview(context.Context, pairing.Link) (pairing.Info, error) {
	return f.info(), nil
}

func (f *fakeRollout) Exchange(context.Context, pairing.Link) (pairing.Exchanged, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return pairing.Exchanged{Info: f.info(), Token: f.token}, nil
}

const pairingLink = "pulsix-agent://enroll?v=1&url=https%3A%2F%2Frollout.example&code=pxp1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
	"&agent=paired.example%3A8444&ca=abababababababababababababababababababababababababababababababab"

// pairingLoopTest is a loop started with --pairing and nothing else: no
// manager, no token, the page on an ephemeral loopback port, no socket.
func pairingLoopTest(t *testing.T) *loopTest {
	t.Helper()
	lt := newLoopTest(t)
	lt.cfg.ManagerAddr = ""
	lt.cfg.Pairing = true
	return lt
}

func ephemeralListen(ctx context.Context, network, _ string) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, network, "127.0.0.1:0")
}

func (lt *loopTest) newPairingLoop(p pairing.Pairer, extra ...LoopOption) *Loop {
	opts := append(lt.options(), withPairer(p), withHandoff("", nil), withStatusPageListen(ephemeralListen))
	return NewLoop(lt.cfg, lt.dialer, lt.facts, append(opts, extra...)...)
}

// confirmPairing opens the link through a grant, as the hand-off and the
// page would, and says yes; it returns the session and the request.
func confirmPairing(t *testing.T, l *Loop) (string, string) {
	t.Helper()
	return confirmPairingWith(t, l, nil)
}

// confirmPairingWith is confirmPairing that tells seen the session and the
// request before the yes.
func confirmPairingWith(t *testing.T, l *Loop, seen func(session, id string)) (string, string) {
	t.Helper()
	waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() && l.pairing.PageURL() != "" })
	secret, err := l.pairing.Grant(pairingLink)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := l.pairing.Redeem(secret)
	if err != nil {
		t.Fatal(err)
	}
	id := l.pairing.SessionRequest(session)
	waitFor(t, 2*time.Second, func() bool { v, _ := l.pairing.Get(session, id); return v.Status == pairing.StatusAsk })
	if seen != nil {
		seen(session, id)
	}
	if err := l.pairing.Confirm(session, id); err != nil {
		t.Fatal(err)
	}
	return session, id
}

// TestLoopPairsAndEnrols: an agent without token and manager waits; the
// confirmed pairing's token enrols it at the address the pairing named,
// the record is kept, pairing closes, and probing stays off without
// consent (plan 3.137c R1, R2, R7, R8).
func TestLoopPairsAndEnrols(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	rollout := newFakeRollout(caInst, false)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, nil)}
	stream := newFakeStream()
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	l := lt.newPairingLoop(rollout)
	cancel, done := runLoop(t, l)

	// Waiting: nothing dialled, the page serves /pair on loopback.
	waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() && l.statusPage.LoopbackURL() != "" })
	if lt.dialer.enrollDialCount() != 0 {
		t.Fatal("enrolled before any pairing")
	}
	session, id := confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool { return len(stream.sentMessages()) > 0 })

	reqs := lt.dialer.enrollConn.recorded()
	if len(reqs) != 1 || reqs[0].GetToken() != rollout.token {
		t.Fatalf("enroll requests = %v", reqs)
	}
	if got := l.managerAddr(); got != "paired.example:8444" {
		t.Fatalf("manager = %q", got)
	}
	rec, err := pairing.LoadRecord(lt.dir)
	if err != nil || rec == nil || rec.ManagerAddr != "paired.example:8444" || rec.Probing || rec.RolloutHost != "rollout.example" {
		t.Fatalf("record = %+v, %v", rec, err)
	}
	if v, _ := l.pairing.Get(session, id); v.Status != pairing.StatusConnected {
		t.Fatalf("request = %+v", v)
	}
	if l.pairing.Active() {
		t.Fatal("pairing still open after enrolment")
	}
	if l.probes.Enabled() {
		t.Fatal("a paired agent probes without consent")
	}
	if _, err := l.pairing.Grant(pairingLink); !errors.Is(err, pairing.ErrEnrolled) {
		t.Fatalf("pairing an enrolled agent = %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
}

// TestLoopReturnsToPairingOnRefusal: a refused enrolment of a paired token
// is not the end of the agent: the page says why, and it waits again.
func TestLoopReturnsToPairingOnRefusal(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, status.Error(codes.Unauthenticated, "enrollment refused"))}
	l := lt.newPairingLoop(newFakeRollout(caInst, true))
	cancel, done := runLoop(t, l)
	session, id := confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool {
		v, _ := l.pairing.Get(session, id)
		return v.Status == pairing.StatusFailed && errors.Is(v.Err, pairing.ErrEnrolFailed) && l.pairing.Active()
	})
	if l.managerAddr() != "" {
		t.Fatalf("manager still %q", l.managerAddr())
	}
	// It waits for the next pairing, which goes through.
	lt.dialer.enrollConn.setRespond(enrollResponder(caInst, nil, nil))
	stream := newFakeStream()
	lt.dialer.setAgentConn(&fakeAgentConn{streams: []*fakeStream{stream}})
	_, _ = confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool { return len(stream.sentMessages()) > 0 })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
}

// TestPairedAgentProbesOnlyWithConsent: a restart reads the record; probing
// follows the user's answer, and agent.yaml can still turn it off.
func TestPairedAgentProbesOnlyWithConsent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		consent bool
		yaml    string
		want    bool
	}{
		{"no consent", false, "", false},
		{"consent", true, "", true},
		{"consent, file says no", true, "probes:\n  enabled: false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lt := pairingLoopTest(t)
			lt.withIdentity()
			if err := pairing.SaveRecord(lt.dir, pairing.Record{ManagerAddr: "paired.example:8444", Probing: tc.consent}); err != nil {
				t.Fatal(err)
			}
			if tc.yaml != "" {
				writeSecretsFile(t, lt.cfg.SecretsPath, tc.yaml)
			}
			stream := newFakeStream()
			lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
			l := lt.newPairingLoop(&fakeRollout{})
			cancel, done := runLoop(t, l)
			waitFor(t, 2*time.Second, func() bool { return len(stream.sentMessages()) > 0 })
			if l.managerAddr() != "paired.example:8444" || lt.dialer.enrollDialCount() != 0 || l.pairing.Active() {
				t.Fatalf("manager %q, enroll dials %d, pairing %v", l.managerAddr(), lt.dialer.enrollDialCount(), l.pairing.Active())
			}
			if got := l.probes.Enabled(); got != tc.want {
				t.Fatalf("probing = %v, want %v", got, tc.want)
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("Run = %v", err)
			}
		})
	}
}

// TestLoopPairedIdentityNeedsItsRecord: an identity with neither a manager
// in the environment nor a pairing record cannot connect anywhere.
func TestLoopPairedIdentityNeedsItsRecord(t *testing.T) {
	lt := pairingLoopTest(t)
	lt.withIdentity()
	l := lt.newPairingLoop(&fakeRollout{})
	if err := l.Run(context.Background()); !errors.Is(err, ErrSetupFailed) || !strings.Contains(err.Error(), envManagerAddr) {
		t.Fatalf("Run = %v", err)
	}
}

// TestLoopWithEnvironmentNeverPairs: --pairing with the install script's
// environment behaves as before (plan R1): no page, no waiting.
func TestLoopWithEnvironmentNeverPairs(t *testing.T) {
	lt := newLoopTest(t)
	lt.cfg.Pairing = true
	l := lt.newPairingLoop(&fakeRollout{})
	if err := l.Run(context.Background()); !errors.Is(err, ErrNoEnrollment) {
		t.Fatalf("Run = %v", err)
	}
	if l.pairable {
		t.Fatal("an agent with a manager address awaits pairing")
	}
}

// TestLoopPairingPageOverHTTP: the default listener serves the pairing
// page on loopback while pairing is open (plan R4).
func TestLoopPairingPageOverHTTP(t *testing.T) {
	lt := pairingLoopTest(t)
	l := lt.newPairingLoop(newFakeRollout(newTestCA(t), false))
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() && l.statusPage.LoopbackURL() != "" })
	// Opened without the hand-off, the page only points to the app.
	resp, body := httpGet(t, l.statusPage.LoopbackURL()+"/")
	if resp != 403 || !strings.Contains(body, "Pulsix Agent app") || strings.Contains(body, `action="/pair"`) {
		t.Fatalf("/ = %d %s", resp, body)
	}
}

func httpGet(t *testing.T, raw string) (int, string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// One request, following the page's one redirect by hand.
	get := func(path string) (int, string, string) {
		c, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte("GET " + path + " HTTP/1.0\r\nHost: " + u.Host + "\r\n\r\n"))
		b := make([]byte, 0, 64<<10)
		buf := make([]byte, 4096)
		for {
			n, err := c.Read(buf)
			b = append(b, buf[:n]...)
			if err != nil {
				break
			}
		}
		head, body, _ := strings.Cut(string(b), "\r\n\r\n")
		code := 0
		if f := strings.Fields(head); len(f) > 1 {
			code = atoiOr(f[1])
		}
		loc := ""
		for _, line := range strings.Split(head, "\r\n") {
			if v, ok := strings.CutPrefix(line, "Location: "); ok {
				loc = v
			}
		}
		return code, loc, body
	}
	code, loc, body := get(u.Path)
	if code == 303 && loc != "" {
		code, _, body = get(loc)
	}
	return code, body
}

func atoiOr(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// TestPairingHandoffThroughTheLoop: the URL handler's socket opens while
// pairing is open and closes once the agent is enrolled (plan R3, R9).
func TestPairingHandoffThroughTheLoop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hand-off socket is Unix-only: pairing.ListenHandoff and RequestPage refuse on Windows (pairing/handoff_windows.go)")
	}
	dir, err := os.MkdirTemp("", "pxl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, nil)}
	stream := newFakeStream()
	lt.dialer.agentConn = &fakeAgentConn{streams: []*fakeStream{stream}}
	opts := append(lt.options(), withPairer(newFakeRollout(caInst, false)), withStatusPageListen(ephemeralListen),
		withHandoff(sock, func(uint32) bool { return true }))
	l := NewLoop(lt.cfg, lt.dialer, lt.facts, opts...)
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() && l.statusPage.LoopbackURL() != "" })
	var page string
	waitFor(t, 2*time.Second, func() bool {
		page, err = pairing.RequestPage(context.Background(), sock, pairingLink)
		return err == nil
	})
	u, _ := url.Parse(page)
	session, _, err := l.pairing.Redeem(u.Query().Get("s"))
	if err != nil {
		t.Fatal(err)
	}
	id := l.pairing.SessionRequest(session)
	waitFor(t, 2*time.Second, func() bool { v, _ := l.pairing.Get(session, id); return v.Status == pairing.StatusAsk })
	if err := l.pairing.Confirm(session, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return len(stream.sentMessages()) > 0 })
	if _, err := pairing.RequestPage(context.Background(), sock, pairingLink); err == nil {
		t.Fatal("the socket still answers after enrolment")
	}
}

func (f *fakeEnrollConn) setRespond(fn func(*agentpb.EnrollRequest) (*agentpb.EnrollResponse, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = fn
}

func (f *fakeDialer) setAgentConn(c *fakeAgentConn) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agentConn = c
}

func (f *fakeDialer) enrollDialCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enrollDials
}

// movableClock is a test clock the test moves while the loop runs.
type movableClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *movableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *movableClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// TestPairedEnrolmentGivesUp: a paired enrolment that cannot reach the
// agent endpoint stops after its deadline, says so on the page and frees
// pairing for the next try, without a restart (review finding 3).
func TestPairedEnrolmentGivesUp(t *testing.T) {
	lt := pairingLoopTest(t)
	clock := &movableClock{now: time.Now()}
	lt.setNow(clock.Now)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, status.Error(codes.Unavailable, "connection refused"))}
	l := lt.newPairingLoop(newFakeRollout(caInst, false))
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	session, id := confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool { return len(lt.dialer.enrollConn.recorded()) >= 2 })
	if v, _ := l.pairing.Get(session, id); v.Status != pairing.StatusConnecting {
		t.Fatalf("status before the deadline = %v", v.Status)
	}
	// The page refreshes meanwhile, which keeps its session.
	clock.advance(pairingEnrolTimeout / 2)
	l.pairing.Get(session, id)
	clock.advance(pairingEnrolTimeout / 2)
	waitFor(t, 2*time.Second, func() bool {
		v, _ := l.pairing.Get(session, id)
		return v.Status == pairing.StatusFailed && errors.Is(v.Err, pairing.ErrAgentUnreachable)
	})
	waitFor(t, 2*time.Second, func() bool { return l.managerAddr() == "" && l.pairing.Active() })
	// A new pairing is possible at once.
	secret, err := l.pairing.Grant(pairingLink)
	if err != nil {
		t.Fatal(err)
	}
	s2, _, err := l.pairing.Redeem(secret)
	if err != nil {
		t.Fatal(err)
	}
	id2 := l.pairing.SessionRequest(s2)
	waitFor(t, 2*time.Second, func() bool { v, _ := l.pairing.Get(s2, id2); return v.Status == pairing.StatusAsk })
	if err := l.pairing.Confirm(s2, id2); err != nil {
		t.Fatalf("the next pairing is blocked: %v", err)
	}
}

// TestPairedEnrolmentCertificateNameFailsAtOnce: a certificate that names
// another host is a setting, not a passing fault: no retries, and the page
// says which.
func TestPairedEnrolmentCertificateNameFailsAtOnce(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, status.Error(codes.Unavailable,
		"connection error: desc = \"transport: authentication handshake failed: verify server certificate against the pinned CA: x509: certificate is valid for pulsix-manager, not paired.example\""))}
	l := lt.newPairingLoop(newFakeRollout(caInst, false))
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	session, id := confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool {
		v, _ := l.pairing.Get(session, id)
		return v.Status == pairing.StatusFailed && errors.Is(v.Err, pairing.ErrCertName)
	})
	if n := len(lt.dialer.enrollConn.recorded()); n != 1 {
		t.Fatalf("enrol attempts = %d, want 1", n)
	}
}

// TestPairedEnrolmentCanBeCancelled: Cancel while connecting stops the
// retries at the next attempt and frees pairing.
func TestPairedEnrolmentCanBeCancelled(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, status.Error(codes.Unavailable, "connection refused"))}
	l := lt.newPairingLoop(newFakeRollout(caInst, false))
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	session, id := confirmPairing(t, l)
	waitFor(t, 2*time.Second, func() bool { return len(lt.dialer.enrollConn.recorded()) >= 1 })
	if err := l.pairing.Cancel(session, id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool { return l.managerAddr() == "" && l.pairing.Active() })
	if v, _ := l.pairing.Get(session, id); v.Status != pairing.StatusCancelled {
		t.Fatalf("status = %v", v.Status)
	}
	n := len(lt.dialer.enrollConn.recorded())
	time.Sleep(50 * time.Millisecond)
	if m := len(lt.dialer.enrollConn.recorded()); m != n {
		t.Fatalf("still enrolling after the cancel: %d -> %d", n, m)
	}
}

// TestExpiredPairedAgentWaitsAgain: a paired agent whose certificate
// expired waits to be paired again after a restart, but only by the server
// it was paired with; once the record is forgotten, by any (owner decision
// on R20, 2026-11-30).
func TestExpiredPairedAgentWaitsAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		ca     string
		accept bool
	}{
		"same server":               {strings.Repeat("ab", 32), true},
		"other server":              {strings.Repeat("cd", 32), false},
		"record from before the CA": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			lt := pairingLoopTest(t)
			lt.withExpiredIdentity()
			if err := pairing.SaveRecord(lt.dir, pairing.Record{ManagerAddr: "paired.example:8444", DisplayName: "Old Corp", CAFingerprint: tc.ca}); err != nil {
				t.Fatal(err)
			}
			l := lt.newPairingLoop(newFakeRollout(newTestCA(t), false))
			cancel, done := runLoop(t, l)
			defer stopLoop(t, cancel, done)
			waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() })
			if l.managerAddr() != "" {
				t.Fatalf("manager %q", l.managerAddr())
			}
			secret, err := l.pairing.Grant(pairingLink)
			if err != nil {
				t.Fatal(err)
			}
			session, _, err := l.pairing.Redeem(secret)
			if tc.accept != (err == nil) || (!tc.accept && !errors.Is(err, pairing.ErrPairedElsewhere)) {
				t.Fatalf("Redeem = %v, accept %v", err, tc.accept)
			}
			if tc.accept {
				return
			}
			// --forget removes the record: the next link is taken at once.
			if err := os.Remove(filepath.Join(lt.dir, pairing.RecordFile)); err != nil {
				t.Fatal(err)
			}
			if _, err := l.pairing.Submit(session, pairingLink); err != nil {
				t.Fatalf("after forgetting = %v", err)
			}
		})
	}
}

// TestCancelDuringBackoffStopsTheNextAttempt: a cancel that arrives while
// the loop waits between attempts wins over the next attempt, even one
// that would succeed (re-review B).
func TestCancelDuringBackoffStopsTheNextAttempt(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	var calls int
	var mu sync.Mutex
	lt.dialer.enrollConn = &fakeEnrollConn{respond: func(req *agentpb.EnrollRequest) (*agentpb.EnrollResponse, error) {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			return nil, status.Error(codes.Unavailable, "connection refused")
		}
		return enrollResponder(caInst, nil, nil)(req)
	}}
	var session, id string
	var cancelOnce sync.Once
	sleep := WithSleep(func(ctx context.Context, _ time.Duration) error {
		cancelOnce.Do(func() {
			mu.Lock()
			sess, rid := session, id
			mu.Unlock()
			if err := lt.pairingLoop.pairing.Cancel(sess, rid); err != nil {
				t.Errorf("cancel: %v", err)
			}
		})
		return ctx.Err()
	})
	l := lt.newPairingLoop(newFakeRollout(caInst, false), sleep)
	lt.pairingLoop = l
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	s, i := confirmPairingWith(t, l, func(s, i string) { mu.Lock(); session, id = s, i; mu.Unlock() })
	waitFor(t, 2*time.Second, func() bool {
		v, _ := l.pairing.Get(s, i)
		return v.Status == pairing.StatusCancelled && l.pairing.Active() && l.managerAddr() == ""
	})
	time.Sleep(50 * time.Millisecond)
	if n := len(lt.dialer.enrollConn.recorded()); n != 1 {
		t.Fatalf("enrol attempts = %d, want 1", n)
	}
	if id, _ := LoadIdentity(lt.dir); id != nil {
		t.Fatal("enrolled after the cancel")
	}
}

// TestCancelBeforeEnrolmentEnrolsNothing: a cancel between the exchange's
// result and the enrolment leaves no record and dials nothing.
func TestCancelBeforeEnrolmentEnrolsNothing(t *testing.T) {
	lt := pairingLoopTest(t)
	caInst := newTestCA(t)
	lt.dialer.enrollConn = &fakeEnrollConn{respond: enrollResponder(caInst, nil, nil)}
	var mu sync.Mutex
	var session, id string
	hook := withAfterPairingResult(func() {
		mu.Lock()
		defer mu.Unlock()
		if err := lt.pairingLoop.pairing.Cancel(session, id); err != nil {
			t.Errorf("cancel: %v", err)
		}
	})
	l := lt.newPairingLoop(newFakeRollout(caInst, false), hook)
	lt.pairingLoop = l
	cancel, done := runLoop(t, l)
	defer stopLoop(t, cancel, done)
	s, i := confirmPairingWith(t, l, func(s, i string) { mu.Lock(); session, id = s, i; mu.Unlock() })
	waitFor(t, 2*time.Second, func() bool { v, _ := l.pairing.Get(s, i); return v.Status == pairing.StatusCancelled })
	waitFor(t, 2*time.Second, func() bool { return l.pairing.Active() })
	time.Sleep(50 * time.Millisecond)
	if n := lt.dialer.enrollDialCount(); n != 0 {
		t.Fatalf("enrol dials = %d", n)
	}
	if rec, _ := pairing.LoadRecord(lt.dir); rec != nil {
		t.Fatalf("a pairing record was written: %+v", rec)
	}
}
