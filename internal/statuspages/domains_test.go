package statuspages

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
)

// fakeDomainStore is DomainStore in memory.
type fakeDomainStore struct {
	mu      sync.Mutex
	pages   map[uuid.UUID]Page
	domains map[uuid.UUID]Domain
	// onSave runs before a check is written (a test changes the claim).
	onSave func(d Domain)
}

func newFakeDomainStore(pages ...Page) *fakeDomainStore {
	f := &fakeDomainStore{pages: map[uuid.UUID]Page{}, domains: map[uuid.UUID]Domain{}}
	for _, p := range pages {
		f.pages[p.ID] = p
	}
	return f
}

func (f *fakeDomainStore) InTx(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

func (f *fakeDomainStore) LockPage(_ context.Context, orgID, pageID uuid.UUID) error {
	_, err := f.GetPage(context.Background(), orgID, pageID)
	return err
}

func (f *fakeDomainStore) GetPage(_ context.Context, orgID, id uuid.UUID) (Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.pages[id]
	if !ok || p.OrgID != orgID {
		return Page{}, ErrNotFound
	}
	return p, nil
}

func (f *fakeDomainStore) GetDomain(_ context.Context, orgID, pageID uuid.UUID) (Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.domains[pageID]
	if !ok || d.OrgID != orgID {
		return Domain{}, ErrNotFound
	}
	return d, nil
}

func (f *fakeDomainStore) UpsertDomain(_ context.Context, orgID, pageID uuid.UUID, domain, token string) (Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := Domain{OrgID: orgID, PageID: pageID, Domain: domain, Token: token}
	f.domains[pageID] = d
	return d, nil
}

func (f *fakeDomainStore) DeleteDomain(_ context.Context, orgID, pageID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.domains[pageID]; !ok || d.OrgID != orgID {
		return ErrNotFound
	}
	delete(f.domains, pageID)
	return nil
}

func sameTime(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func (f *fakeDomainStore) SaveDomainCheck(_ context.Context, d Domain, prev *time.Time) (bool, error) {
	if f.onSave != nil {
		f.onSave(d)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.domains[d.PageID]
	if !ok || cur.OrgID != d.OrgID || cur.Domain != d.Domain || cur.Token != d.Token || !sameTime(cur.CheckedAt, prev) {
		return false, nil
	}
	if d.Verified() {
		for id, o := range f.domains {
			if id != d.PageID && o.Domain == d.Domain && o.Verified() {
				return false, ErrDomainInUse
			}
		}
	}
	f.domains[d.PageID] = d
	return true, nil
}

func (f *fakeDomainStore) DueDomains(_ context.Context, due, dueError time.Time, limit int) ([]Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Domain
	for _, d := range f.domains {
		if d.CheckedAt == nil || !d.CheckedAt.After(due) || (d.LastResult == DomainError && !d.CheckedAt.After(dueError)) {
			out = append(out, d)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

type fakeAuditor struct {
	mu     sync.Mutex
	events []audit.Event
}

func (a *fakeAuditor) Record(_ context.Context, e audit.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	return nil
}

type domainLocker struct{ ok bool }

func (l domainLocker) TryLock(context.Context) (bool, error) { return l.ok, nil }
func (l domainLocker) Unlock(context.Context)                {}

var (
	domOrg  = uuid.MustParse("00000000-0000-4000-8000-00000000d001")
	domPage = uuid.MustParse("00000000-0000-4000-8000-00000000d002")
)

func domainFixture(t *testing.T, r Resolver, now func() time.Time) (*Domains, *fakeDomainStore, *int) {
	t.Helper()
	store := newFakeDomainStore(Page{ID: domPage, OrgID: domOrg, Name: "Acme"})
	svc := NewDomains(DomainsDeps{
		Store: store, Resolver: r, Now: now, Rand: bytes.NewReader(bytes.Repeat([]byte{7, 1, 200, 33}, 1000)),
		Rules: DomainRules{OwnHosts: []string{"https://pulsix.example.com"}, StatusDomain: "status.example.com"}, LookupTimeout: 50 * time.Millisecond,
	})
	changes := new(int)
	svc.OnChange(func() { *changes++ })
	return svc, store, changes
}

func TestDomainsSet(t *testing.T) {
	svc, _, changes := domainFixture(t, &fakeResolver{}, time.Now)
	ctx := context.Background()
	_, d, changed, err := svc.Set(ctx, domOrg, domPage, " Status.Acme.Example. ")
	if err != nil || !changed || d.Domain != "status.acme.example" || len(d.Token) != 26 || *changes != 1 {
		t.Fatalf("Set = %+v, %v, %v; changes %d", d, changed, err, *changes)
	}
	if strings.Trim(d.Token, "abcdefghijklmnopqrstuvwxyz234567") != "" {
		t.Fatalf("token %q is not lower-case base32", d.Token)
	}
	_, again, changed, err := svc.Set(ctx, domOrg, domPage, "status.acme.example")
	if err != nil || changed || again.Token != d.Token || *changes != 1 {
		t.Fatalf("same domain again = %+v, %v, %v; changes %d", again, changed, err, *changes)
	}
	_, other, changed, err := svc.Set(ctx, domOrg, domPage, "www.acme.example")
	if err != nil || !changed || other.Domain != "www.acme.example" || other.Verified() || *changes != 2 {
		t.Fatalf("other domain = %+v, %v, %v", other, changed, err)
	}
	for _, bad := range []string{"pulsix.example.com", "acme.status.example.com", "1.2.3.4", "xn--a.example"} {
		if _, _, _, err := svc.Set(ctx, domOrg, domPage, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("Set(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}
	if _, _, _, err := svc.Set(ctx, uuid.New(), domPage, "status.acme.example"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another organization's page = %v, want ErrNotFound", err)
	}
}

// TestDomainsSetDrawsANewToken: a different domain, or the same one after
// a removal, has a token of its own (plan R3).
func TestDomainsSetDrawsANewToken(t *testing.T) {
	store := newFakeDomainStore(Page{ID: domPage, OrgID: domOrg})
	svc := NewDomains(DomainsDeps{Store: store, Resolver: &fakeResolver{}})
	ctx := context.Background()
	_, a, _, _ := svc.Set(ctx, domOrg, domPage, "a.acme.example")
	_, b, _, _ := svc.Set(ctx, domOrg, domPage, "b.acme.example")
	if _, _, err := svc.Remove(ctx, domOrg, domPage); err != nil {
		t.Fatal(err)
	}
	_, c, _, _ := svc.Set(ctx, domOrg, domPage, "b.acme.example")
	if a.Token == b.Token || b.Token == c.Token {
		t.Fatalf("tokens repeat: %s %s %s", a.Token, b.Token, c.Token)
	}
}

func TestDomainsRemove(t *testing.T) {
	svc, store, changes := domainFixture(t, &fakeResolver{}, time.Now)
	ctx := context.Background()
	if _, _, err := svc.Remove(ctx, domOrg, domPage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove without a claim = %v", err)
	}
	if _, _, _, err := svc.Set(ctx, domOrg, domPage, "status.acme.example"); err != nil {
		t.Fatal(err)
	}
	_, gone, err := svc.Remove(ctx, domOrg, domPage)
	if err != nil || gone.Domain != "status.acme.example" || *changes != 2 || len(store.domains) != 0 {
		t.Fatalf("Remove = %+v, %v; changes %d", gone, err, *changes)
	}
}

func TestDomainsVerifyNow(t *testing.T) {
	r := &fakeResolver{records: map[string][]string{}}
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	now := t0
	svc, _, changes := domainFixture(t, r, func() time.Time { return now })
	ctx := context.Background()
	if _, _, _, err := svc.VerifyNow(ctx, domOrg, domPage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("VerifyNow without a claim = %v", err)
	}
	_, d, _, _ := svc.Set(ctx, domOrg, domPage, "status.acme.example")
	_, after, before, err := svc.VerifyNow(ctx, domOrg, domPage)
	if err != nil || after.State() != DomainPending || after.LastResult != DomainNotFound || before.LastResult != DomainUnchecked || *changes != 1 {
		t.Fatalf("VerifyNow without a record = %+v, %v", after, err)
	}
	r.records[TXTName(d.Domain)] = []string{"something else", d.Token}
	// Too soon after the last check (fix round 1, M1).
	now = t0.Add(DomainVerifyCooldown - time.Second)
	if _, _, _, err := svc.VerifyNow(ctx, domOrg, domPage); !errors.Is(err, ErrTooSoon) {
		t.Fatalf("VerifyNow within the cooldown = %v, want ErrTooSoon", err)
	}
	now = t0.Add(DomainVerifyCooldown)
	_, after, _, err = svc.VerifyNow(ctx, domOrg, domPage)
	if err != nil || after.State() != DomainVerified || !after.VerifiedAt.Equal(now) || *changes != 2 {
		t.Fatalf("VerifyNow with the record = %+v, %v; changes %d", after, err, *changes)
	}
	now = now.Add(time.Minute)
	_, after, _, err = svc.VerifyNow(ctx, domOrg, domPage)
	if err != nil || after.State() != DomainVerified || *changes != 2 {
		t.Fatalf("VerifyNow again = %+v, %v; changes %d", after, err, *changes)
	}
}

// TestSecondVerifiedClaimIsInUse (plan R2): a second page whose record
// matches too stays unverified with the result in_use.
func TestSecondVerifiedClaimIsInUse(t *testing.T) {
	other := uuid.MustParse("00000000-0000-4000-8000-00000000d003")
	store := newFakeDomainStore(Page{ID: domPage, OrgID: domOrg}, Page{ID: other, OrgID: uuid.New()})
	r := &fakeResolver{records: map[string][]string{}}
	svc := NewDomains(DomainsDeps{Store: store, Resolver: r})
	ctx := context.Background()
	_, a, _, _ := svc.Set(ctx, domOrg, domPage, "status.acme.example")
	_, b, _, _ := svc.Set(ctx, store.pages[other].OrgID, other, "status.acme.example")
	r.records[TXTName("status.acme.example")] = []string{a.Token, b.Token}
	if _, got, _, err := svc.VerifyNow(ctx, domOrg, domPage); err != nil || !got.Verified() {
		t.Fatalf("first = %+v, %v", got, err)
	}
	_, got, _, err := svc.VerifyNow(ctx, store.pages[other].OrgID, other)
	if err != nil || got.Verified() || got.LastResult != DomainInUse || got.Failures != 1 {
		t.Fatalf("second = %+v, %v", got, err)
	}
}

// TestDomainsRoundBoundsConcurrency (plan R6): at most DomainWorkers
// lookups at once, and a hanging one times out without stalling the
// others.
func TestDomainsRoundBoundsConcurrency(t *testing.T) {
	store := newFakeDomainStore()
	r := &countingResolver{fakeResolver: fakeResolver{records: map[string][]string{}, hang: map[string]bool{}}}
	for i := range 30 {
		p := Page{ID: uuid.New(), OrgID: uuid.New()}
		store.pages[p.ID] = p
		name := fmt.Sprintf("s%d.acme.example", i)
		tok := fmt.Sprintf("%026d", i)
		store.domains[p.ID] = Domain{OrgID: p.OrgID, PageID: p.ID, Domain: name, Token: tok}
		r.records[TXTName(name)] = []string{tok}
		if i == 3 {
			r.hang[TXTName(name)] = true
		}
	}
	audits := &fakeAuditor{}
	svc := NewDomains(DomainsDeps{Store: store, Resolver: r, Locker: domainLocker{ok: true}, Audit: audits, LookupTimeout: 200 * time.Millisecond})
	start := time.Now()
	res, err := svc.Round(context.Background())
	if err != nil || !res.Locked || res.Checked != 30 || res.Verified != 29 || res.Errors != 0 {
		t.Fatalf("Round = %+v, %v", res, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("round took %v", took)
	}
	if m := r.max.Load(); m > DomainWorkers || m < 2 {
		t.Fatalf("at most %d lookups at once, want 2..%d", m, DomainWorkers)
	}
	var hung Domain
	for _, d := range store.domains {
		if d.Domain == "s3.acme.example" {
			hung = d
		}
	}
	if hung.LastResult != DomainError || hung.Verified() {
		t.Fatalf("hanging claim = %+v", hung)
	}
	if len(audits.events) != 29 {
		t.Fatalf("%d audit events, want 29", len(audits.events))
	}
	// Nothing is due again until DomainRecheck has passed.
	if res, _ := svc.Round(context.Background()); res.Checked != 0 {
		t.Fatalf("second round checked %d", res.Checked)
	}
}

type countingResolver struct {
	fakeResolver
	cur, max atomic.Int64
}

func (c *countingResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	n := c.cur.Add(1)
	defer c.cur.Add(-1)
	for {
		m := c.max.Load()
		if n <= m || c.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(10 * time.Millisecond)
	return c.fakeResolver.LookupTXT(ctx, name)
}

func TestDomainsRoundSkipsWithoutTheLock(t *testing.T) {
	asked := make(chan string, 10)
	svc, store, _ := domainFixture(t, &fakeResolver{asked: asked}, time.Now)
	store.domains[domPage] = Domain{OrgID: domOrg, PageID: domPage, Domain: "status.acme.example", Token: "t"}
	svc.d.Locker = domainLocker{ok: false}
	res, err := svc.Round(context.Background())
	if err != nil || res.Locked || len(asked) != 0 {
		t.Fatalf("Round = %+v, %v; %d lookups", res, err, len(asked))
	}
}

// TestDomainsRoundUnverifiesAndAudits (plan R5, R8): the round gives a
// failing domain up and records it without the token.
func TestDomainsRoundUnverifiesAndAudits(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	svc, store, changes := domainFixture(t, &fakeResolver{}, func() time.Time { return now })
	audits := &fakeAuditor{}
	svc.d.Audit = audits
	verified, since, checked := now.Add(-72*time.Hour), now.Add(-30*time.Hour), now.Add(-7*time.Hour)
	tok := "secrettokensecrettokensecr"
	store.domains[domPage] = Domain{OrgID: domOrg, PageID: domPage, Domain: "status.acme.example", Token: tok,
		VerifiedAt: &verified, CheckedAt: &checked, Failures: 2, FailingSince: &since, LastResult: DomainNotFound}
	res, err := svc.Round(context.Background())
	if err != nil || res.Unverified != 1 {
		t.Fatalf("Round = %+v, %v", res, err)
	}
	d := store.domains[domPage]
	if d.State() != DomainUnverified || !d.UnverifiedAt.Equal(now) || *changes != 1 {
		t.Fatalf("claim = %+v; changes %d", d, *changes)
	}
	if len(audits.events) != 1 {
		t.Fatalf("%d events", len(audits.events))
	}
	e := audits.events[0]
	if e.Action != "statusPageDomainUnverified" || e.ActorKind != audit.ActorKindSystem || *e.OrgID != domOrg || e.ObjectID != domPage.String() {
		t.Fatalf("event = %+v", e)
	}
	if strings.Contains(fmt.Sprint(e), tok) {
		t.Fatalf("the token reached the audit event: %+v", e)
	}
}

// TestDomainsRoundSkipsAClaimChangedMeanwhile (plan R7).
func TestDomainsRoundSkipsAClaimChangedMeanwhile(t *testing.T) {
	r := &fakeResolver{records: map[string][]string{TXTName("old.acme.example"): {"t"}}}
	svc, store, changes := domainFixture(t, r, time.Now)
	store.domains[domPage] = Domain{OrgID: domOrg, PageID: domPage, Domain: "old.acme.example", Token: "t"}
	store.onSave = func(Domain) {
		store.mu.Lock()
		store.domains[domPage] = Domain{OrgID: domOrg, PageID: domPage, Domain: "new.acme.example", Token: "u"}
		store.mu.Unlock()
	}
	res, err := svc.Round(context.Background())
	if err != nil || res.Checked != 1 || res.Errors != 0 || res.Verified != 0 || *changes != 0 {
		t.Fatalf("Round = %+v, %v; changes %d", res, err, *changes)
	}
	if d := store.domains[domPage]; d.Domain != "new.acme.example" || d.CheckedAt != nil {
		t.Fatalf("claim = %+v", d)
	}
}

// TestDomainsVerifyNowLosesToAConcurrentCheck (fix round 1, M1): a check
// whose claim was checked by someone else meanwhile writes nothing and
// answers the claim as the other check left it.
func TestDomainsVerifyNowLosesToAConcurrentCheck(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	svc, store, _ := domainFixture(t, &fakeResolver{}, func() time.Time { return t0 })
	ctx := context.Background()
	if _, _, _, err := svc.Set(ctx, domOrg, domPage, "status.acme.example"); err != nil {
		t.Fatal(err)
	}
	other := t0.Add(-time.Second)
	store.onSave = func(Domain) {
		store.onSave = nil
		store.mu.Lock()
		d := store.domains[domPage]
		d.CheckedAt, d.Failures, d.LastResult = &other, 7, DomainMismatch
		store.domains[domPage] = d
		store.mu.Unlock()
	}
	_, after, _, err := svc.VerifyNow(ctx, domOrg, domPage)
	if err != nil || after.Failures != 7 || after.LastResult != DomainMismatch {
		t.Fatalf("VerifyNow = %+v, %v; want the other check's state", after, err)
	}
}
