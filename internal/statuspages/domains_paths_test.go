package statuspages

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
)

var errDown = errors.New("store down")

// failingDomainStore is the in-memory store with one method failing
// (errDown) or panicking.
type failingDomainStore struct {
	*fakeDomainStore
	fail     string
	panicOn  string
	dueCalls int
}

func (f *failingDomainStore) check(name string) error {
	if name == f.panicOn {
		panic("store exploded")
	}
	if name == f.fail {
		return errDown
	}
	return nil
}

func (f *failingDomainStore) GetPage(ctx context.Context, orgID, id uuid.UUID) (Page, error) {
	if err := f.check("GetPage"); err != nil {
		return Page{}, err
	}
	return f.fakeDomainStore.GetPage(ctx, orgID, id)
}

func (f *failingDomainStore) GetDomain(ctx context.Context, orgID, pageID uuid.UUID) (Domain, error) {
	if err := f.check("GetDomain"); err != nil {
		return Domain{}, err
	}
	return f.fakeDomainStore.GetDomain(ctx, orgID, pageID)
}

func (f *failingDomainStore) SaveDomainCheck(ctx context.Context, d Domain, prev *time.Time) (bool, error) {
	if err := f.check("SaveDomainCheck"); err != nil {
		return false, err
	}
	return f.fakeDomainStore.SaveDomainCheck(ctx, d, prev)
}

func (f *failingDomainStore) DueDomains(ctx context.Context, due, dueError time.Time, limit int) ([]Domain, error) {
	f.dueCalls++
	if err := f.check("DueDomains"); err != nil {
		return nil, err
	}
	return f.fakeDomainStore.DueDomains(ctx, due, dueError, limit)
}

// errLocker cannot reach the lock.
type errLocker struct{}

func (errLocker) TryLock(context.Context) (bool, error) { return false, errDown }
func (errLocker) Unlock(context.Context)                {}

// failingAuditor refuses every event.
type failingAuditor struct{}

func (failingAuditor) Record(context.Context, audit.Event) error { return errDown }

// emptyReader is entropy that has run out.
type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

const claimed = "status.acme.example"

// domainPaths is a Domains over a failing store holding one claim for
// domPage, logging to log.
func domainPaths(t *testing.T, r Resolver, log *bytes.Buffer) (*Domains, *failingDomainStore) {
	t.Helper()
	store := &failingDomainStore{fakeDomainStore: newFakeDomainStore(Page{ID: domPage, OrgID: domOrg, Name: "Acme"})}
	store.domains[domPage] = Domain{OrgID: domOrg, PageID: domPage, Domain: claimed, Token: "tok"}
	svc := NewDomains(DomainsDeps{
		Store: store, Resolver: r, LookupTimeout: 50 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(log, nil)),
	})
	return svc, store
}

// TestDomainsHandStoreFailuresBack: a failing read or write ends the
// operation with the store's error, which the service passes on as it is
// (the store names the step).
func TestDomainsHandStoreFailuresBack(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name, fail string
		call       func(*Domains) error
	}{
		{"get: page", "GetPage", func(s *Domains) error { _, _, err := s.Get(ctx, domOrg, domPage); return err }},
		{"get: claim", "GetDomain", func(s *Domains) error { _, _, err := s.Get(ctx, domOrg, domPage); return err }},
		{"set: page", "GetPage", func(s *Domains) error { _, _, _, err := s.Set(ctx, domOrg, domPage, "www.acme.example"); return err }},
		{"set: claim", "GetDomain", func(s *Domains) error { _, _, _, err := s.Set(ctx, domOrg, domPage, "www.acme.example"); return err }},
		{"remove: page", "GetPage", func(s *Domains) error { _, _, err := s.Remove(ctx, domOrg, domPage); return err }},
		{"verify: page", "GetPage", func(s *Domains) error { _, _, _, err := s.VerifyNow(ctx, domOrg, domPage); return err }},
		{"verify: claim", "GetDomain", func(s *Domains) error { _, _, _, err := s.VerifyNow(ctx, domOrg, domPage); return err }},
		{"verify: save", "SaveDomainCheck", func(s *Domains) error { _, _, _, err := s.VerifyNow(ctx, domOrg, domPage); return err }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, store := domainPaths(t, &fakeResolver{}, &bytes.Buffer{})
			store.fail = c.fail
			changes := 0
			svc.OnChange(func() { changes++ })
			if err := c.call(svc); !errors.Is(err, errDown) {
				t.Fatalf("err = %v, want the store's error", err)
			}
			if changes != 0 {
				t.Fatalf("%d change notifications for a failed operation", changes)
			}
		})
	}
}

// TestDomainsSetWithoutEntropy: no token can be drawn, so nothing is
// claimed.
func TestDomainsSetWithoutEntropy(t *testing.T) {
	store := newFakeDomainStore(Page{ID: domPage, OrgID: domOrg})
	svc := NewDomains(DomainsDeps{Store: store, Resolver: &fakeResolver{}, Rand: emptyReader{}})
	_, _, _, err := svc.Set(context.Background(), domOrg, domPage, claimed)
	if err == nil || !strings.HasPrefix(err.Error(), "draw a domain token: ") {
		t.Fatalf("err = %v, want it under %q", err, "draw a domain token: ")
	}
	if len(store.domains) != 0 {
		t.Fatalf("claims %v, want none", store.domains)
	}
}

// TestDomainRoundRefusals: a lock that cannot be reached and a due list
// that cannot be read end the round, named; a claim whose result cannot be
// written is counted and logged, and the round goes on.
func TestDomainRoundRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("lock", func(t *testing.T) {
		svc, _ := domainPaths(t, &fakeResolver{}, &bytes.Buffer{})
		svc.d.Locker = errLocker{}
		res, err := svc.Round(ctx)
		if !errors.Is(err, errDown) || !strings.HasPrefix(err.Error(), "lock the status domain round: ") || res.Locked {
			t.Fatalf("round = %+v, %v", res, err)
		}
	})
	t.Run("due list", func(t *testing.T) {
		svc, store := domainPaths(t, &fakeResolver{}, &bytes.Buffer{})
		store.fail = "DueDomains"
		res, err := svc.Round(ctx)
		if !errors.Is(err, errDown) || !strings.HasPrefix(err.Error(), "list due status domains: ") || res.Checked != 0 {
			t.Fatalf("round = %+v, %v", res, err)
		}
	})
	t.Run("a claim that cannot be written", func(t *testing.T) {
		var log bytes.Buffer
		svc, store := domainPaths(t, &fakeResolver{}, &log)
		store.fail = "SaveDomainCheck"
		res, err := svc.Round(ctx)
		if err != nil || res.Checked != 1 || res.Errors != 1 {
			t.Fatalf("round = %+v, %v", res, err)
		}
		if !strings.Contains(log.String(), "status domain check") || !strings.Contains(log.String(), errDown.Error()) {
			t.Fatalf("log %q does not name the failed check", log.String())
		}
	})
}

// TestDomainRoundStopsWhenItsContextEnds: an ended round hands out no more
// claims and answers the context's error.
func TestDomainRoundStopsWhenItsContextEnds(t *testing.T) {
	svc, store := domainPaths(t, &fakeResolver{}, &bytes.Buffer{})
	for range 20 {
		p := uuid.New()
		store.domains[p] = Domain{OrgID: domOrg, PageID: p, Domain: p.String()[:8] + ".acme.example", Token: "tok"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := svc.Round(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !res.Locked || res.Checked > 1 {
		t.Fatalf("round = %+v, want at most one claim handed out", res)
	}
}

// TestDomainRoundLogsAFailedAudit: a verification the audit log refuses is
// still made, and the refusal is logged.
func TestDomainRoundLogsAFailedAudit(t *testing.T) {
	var log bytes.Buffer
	svc, store := domainPaths(t, &fakeResolver{records: map[string][]string{TXTName(claimed): {"tok"}}}, &log)
	svc.d.Audit = failingAuditor{}
	res, err := svc.Round(context.Background())
	if err != nil || res.Verified != 1 {
		t.Fatalf("round = %+v, %v", res, err)
	}
	if !store.domains[domPage].Verified() {
		t.Fatal("the claim was not verified")
	}
	if !strings.Contains(log.String(), "audit a status domain change") {
		t.Fatalf("log %q does not name the failed audit", log.String())
	}
}

// TestDomainsRunAndSafeRound: Run makes a round at once and returns when
// its context has ended; a failing round is logged, and a panicking one
// is logged with its stack instead of ending the loop.
func TestDomainsRunAndSafeRound(t *testing.T) {
	t.Run("run", func(t *testing.T) {
		svc, store := domainPaths(t, &fakeResolver{records: map[string][]string{TXTName(claimed): {"tok"}}}, &bytes.Buffer{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		svc.Run(ctx) // returns: the context has ended
		if store.dueCalls != 1 {
			t.Fatalf("Run made %d rounds, want the one at once", store.dueCalls)
		}
	})
	t.Run("failing round", func(t *testing.T) {
		var log bytes.Buffer
		svc, store := domainPaths(t, &fakeResolver{}, &log)
		store.fail = "DueDomains"
		svc.safeRound(context.Background())
		if !strings.Contains(log.String(), `msg="status domain round"`) || !strings.Contains(log.String(), "list due status domains") {
			t.Fatalf("log %q", log.String())
		}
	})
	t.Run("failing round after the context ended", func(t *testing.T) {
		var log bytes.Buffer
		svc, store := domainPaths(t, &fakeResolver{}, &log)
		store.fail = "DueDomains"
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		svc.safeRound(ctx)
		if log.Len() != 0 {
			t.Fatalf("a round ended by shutdown logged %q", log.String())
		}
	})
	t.Run("panicking round", func(t *testing.T) {
		var log bytes.Buffer
		svc, store := domainPaths(t, &fakeResolver{}, &log)
		store.panicOn = "DueDomains"
		svc.safeRound(context.Background())
		if !strings.Contains(log.String(), "status domain round panicked") || !strings.Contains(log.String(), "store exploded") {
			t.Fatalf("log %q", log.String())
		}
	})
}
