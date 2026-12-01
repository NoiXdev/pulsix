package statuspages_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// txtRecords is a Resolver answering from a map.
type txtRecords struct {
	mu sync.Mutex
	m  map[string][]string
}

func (r *txtRecords) set(domain string, values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[statuspages.TXTName(domain)] = values
}

func (r *txtRecords) LookupTXT(_ context.Context, name string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.m[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func domainsOf(w *world, r statuspages.Resolver) *statuspages.Domains {
	return statuspages.NewDomains(statuspages.DomainsDeps{Store: w.store, Resolver: r, Rules: statuspages.DomainRules{StatusDomain: "status.example.com"}})
}

func publish(t *testing.T, w *world, p statuspages.Page, on bool) {
	t.Helper()
	if _, _, err := w.svc.UpdatePage(w.ctx, w.org, p.ID, statuspages.PageInput{Name: p.Name, Slug: p.Slug, Published: on}); err != nil {
		t.Fatal(err)
	}
}

// TestSQLDomainLifecycle: a claim is set, kept when set again, replaced
// with a fresh token and state, and removed.
func TestSQLDomainLifecycle(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-life")
	p := w.page(t, "dom-life")
	r := &txtRecords{m: map[string][]string{}}
	doms := domainsOf(w, r)
	_, d, changed, err := doms.Set(w.ctx, w.org, p.ID, "Status.Life.Example")
	if err != nil || !changed || d.Domain != "status.life.example" || len(d.Token) != 26 || d.Verified() {
		t.Fatalf("Set = %+v %v %v", d, changed, err)
	}
	r.set("status.life.example", d.Token)
	if _, got, _, err := doms.VerifyNow(w.ctx, w.org, p.ID); err != nil || !got.Verified() || got.LastResult != statuspages.DomainOK {
		t.Fatalf("VerifyNow = %+v %v", got, err)
	}
	_, got, err := doms.Get(w.ctx, w.org, p.ID)
	if err != nil || got == nil || !got.Verified() || got.CheckedAt == nil || got.Token != d.Token {
		t.Fatalf("Get = %+v %v", got, err)
	}
	if _, again, changed, err := doms.Set(w.ctx, w.org, p.ID, "status.life.example"); err != nil || changed || !again.Verified() {
		t.Fatalf("same again = %+v %v %v", again, changed, err)
	}
	_, other, changed, err := doms.Set(w.ctx, w.org, p.ID, "www.life.example")
	if err != nil || !changed || other.Verified() || other.CheckedAt != nil || other.Token == d.Token || other.LastResult != statuspages.DomainUnchecked {
		t.Fatalf("other = %+v %v %v", other, changed, err)
	}
	if _, gone, err := doms.Remove(w.ctx, w.org, p.ID); err != nil || gone.Domain != "www.life.example" {
		t.Fatalf("Remove = %+v %v", gone, err)
	}
	if _, got, err := doms.Get(w.ctx, w.org, p.ID); err != nil || got != nil {
		t.Fatalf("after Remove = %+v %v", got, err)
	}
	// A page deleted takes its claim with it.
	if _, _, _, err := doms.Set(w.ctx, w.org, p.ID, "status.life.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DeletePage(w.ctx, w.org, p.ID); err != nil {
		t.Fatal(err)
	}
	claims, err := w.svc.PublicDomains(bg)
	if err != nil || len(claims) != 0 {
		t.Fatalf("claims after the page was deleted = %v %v", claims, err)
	}
}

// TestPublishedPageByDomainNeedsTheVerifiedClaim (plan R9, R13): only a
// verified claim of a published page finds it, and always its own page,
// whatever another organization claims.
func TestPublishedPageByDomainNeedsTheVerifiedClaim(t *testing.T) {
	d := testdb.Open(t)
	a, b := newWorld(t, d, "org-dom-a"), newWorld(t, d, "org-dom-b")
	pa, pb := a.page(t, "dom-a"), b.page(t, "dom-b")
	publish(t, a, pa, true)
	publish(t, b, pb, true)
	r := &txtRecords{m: map[string][]string{}}
	da, db := domainsOf(a, r), domainsOf(b, r)
	_, ca, _, err := da.Set(a.ctx, a.org, pa.ID, "status.shared.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := db.Set(b.ctx, b.org, pb.ID, "status.shared.example"); err != nil {
		t.Fatalf("a pending claim never collides (plan R2): %v", err)
	}
	if _, err := a.svc.PublicPageByDomain(bg, "status.shared.example", pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("unverified = %v", err)
	}
	// Never verified: routes nothing (fix round 1, C1).
	claims, _ := a.svc.PublicDomains(bg)
	if _, ok := claims["status.shared.example"]; ok {
		t.Fatalf("claims = %v", claims)
	}
	r.set("status.shared.example", ca.Token)
	if _, got, _, err := da.VerifyNow(a.ctx, a.org, pa.ID); err != nil || !got.Verified() {
		t.Fatalf("verify = %+v %v", got, err)
	}
	// B's claim does not match: B never gets the domain.
	if _, got, _, err := db.VerifyNow(b.ctx, b.org, pb.ID); err != nil || got.Verified() || got.LastResult != statuspages.DomainMismatch {
		t.Fatalf("B verify = %+v %v", got, err)
	}
	pub, err := a.svc.PublicPageByDomain(bg, "status.shared.example", pa.ID)
	if err != nil || pub.Name != pa.Name {
		t.Fatalf("by domain = %+v %v", pub, err)
	}
	// Asked for another page, the domain finds nothing (fix round 1, I1).
	if _, err := a.svc.PublicPageByDomain(bg, "status.shared.example", pb.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("by domain for B's page = %v", err)
	}
	if claims, _ := a.svc.PublicDomains(bg); claims["status.shared.example"] != pa.ID {
		t.Fatalf("claims = %v, want A's page", claims)
	}
	if _, err := a.svc.PublicLogoByDomain(bg, "status.shared.example", pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("logo without one = %v", err)
	}
	if _, _, err := a.svc.SetLogo(a.ctx, a.org, pa.ID, pngOf(t, 4, 4)); err != nil {
		t.Fatal(err)
	}
	if logo, err := a.svc.PublicLogoByDomain(bg, "status.shared.example", pa.ID); err != nil || len(logo) == 0 {
		t.Fatalf("logo = %d bytes, %v", len(logo), err)
	}
	// Unpublished: the domain finds nothing, logo included.
	publish(t, a, pa, false)
	if _, err := a.svc.PublicPageByDomain(bg, "status.shared.example", pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("unpublished = %v", err)
	}
	if _, err := a.svc.PublicLogoByDomain(bg, "status.shared.example", pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("unpublished logo = %v", err)
	}
	// B cannot read or remove A's claim.
	if _, _, err := db.Remove(b.ctx, b.org, pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("B removing A's claim = %v", err)
	}
	if _, got, err := db.Get(b.ctx, b.org, pa.ID); !errors.Is(err, statuspages.ErrNotFound) || got != nil {
		t.Fatalf("B reading A's claim = %+v %v", got, err)
	}
}

// TestSQLSecondVerifiedClaimIsInUse (plan R2): the index lets one page
// serve a domain; a second matching claim reads in_use.
func TestSQLSecondVerifiedClaimIsInUse(t *testing.T) {
	d := testdb.Open(t)
	a, b := newWorld(t, d, "org-dom-use-a"), newWorld(t, d, "org-dom-use-b")
	pa, pb := a.page(t, "dom-use-a"), b.page(t, "dom-use-b")
	r := &txtRecords{m: map[string][]string{}}
	da, db := domainsOf(a, r), domainsOf(b, r)
	_, ca, _, _ := da.Set(a.ctx, a.org, pa.ID, "status.use.example")
	_, cb, _, _ := db.Set(b.ctx, b.org, pb.ID, "status.use.example")
	r.set("status.use.example", ca.Token, cb.Token)
	if _, got, _, err := da.VerifyNow(a.ctx, a.org, pa.ID); err != nil || !got.Verified() {
		t.Fatalf("A = %+v %v", got, err)
	}
	_, got, _, err := db.VerifyNow(b.ctx, b.org, pb.ID)
	if err != nil || got.Verified() || got.LastResult != statuspages.DomainInUse {
		t.Fatalf("B = %+v %v", got, err)
	}
	if _, stored, _ := db.Get(b.ctx, b.org, pb.ID); stored.Verified() || stored.LastResult != statuspages.DomainInUse {
		t.Fatalf("B stored = %+v", stored)
	}
}

// TestSQLDomainCheckSkipsAChangedClaim (plan R7).
func TestSQLDomainCheckSkipsAChangedClaim(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-skip")
	p := w.page(t, "dom-skip")
	doms := domainsOf(w, &txtRecords{m: map[string][]string{}})
	_, old, _, _ := doms.Set(w.ctx, w.org, p.ID, "old.skip.example")
	if _, _, _, err := doms.Set(w.ctx, w.org, p.ID, "new.skip.example"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old.VerifiedAt, old.CheckedAt, old.LastResult = &now, &now, statuspages.DomainOK
	var saved bool
	err := w.store.InTx(w.ctx, w.org, func(ctx context.Context) error {
		var err error
		saved, err = w.store.SaveDomainCheck(ctx, old, nil)
		return err
	})
	if err != nil || saved {
		t.Fatalf("save on a changed claim = %v %v", saved, err)
	}
	if _, cur, _ := doms.Get(w.ctx, w.org, p.ID); cur.Verified() || cur.Domain != "new.skip.example" {
		t.Fatalf("claim = %+v", cur)
	}
}

// TestSQLDomainsRound: the round reads every organization's due claims
// unscoped and writes each under its own organization.
func TestSQLDomainsRound(t *testing.T) {
	d := testdb.Open(t)
	a, b := newWorld(t, d, "org-dom-round-a"), newWorld(t, d, "org-dom-round-b")
	pa, pb := a.page(t, "dom-round-a"), b.page(t, "dom-round-b")
	r := &txtRecords{m: map[string][]string{}}
	_, ca, _, _ := domainsOf(a, r).Set(a.ctx, a.org, pa.ID, "a.round.example")
	if _, _, _, err := domainsOf(b, r).Set(b.ctx, b.org, pb.ID, "b.round.example"); err != nil {
		t.Fatal(err)
	}
	r.set("a.round.example", ca.Token)
	round := statuspages.NewDomains(statuspages.DomainsDeps{Store: statuspages.NewSQLStore(d), Resolver: r})
	res, err := round.Round(bg)
	if err != nil || res.Checked != 2 || res.Verified != 1 || res.Errors != 0 {
		t.Fatalf("Round = %+v %v", res, err)
	}
	if _, got, _ := domainsOf(b, r).Get(b.ctx, b.org, pb.ID); got.LastResult != statuspages.DomainNotFound || got.Failures != 1 {
		t.Fatalf("B = %+v", got)
	}
	if res, _ := round.Round(bg); res.Checked != 0 {
		t.Fatalf("second round checked %d", res.Checked)
	}
}

// TestSQLDomainClaimsAreProvenOnly (fix round 1, C1): only a domain whose
// control was proven routes; a lapsed one stays in the index without a
// page, and a claim set anew starts unproven.
func TestSQLDomainClaimsAreProvenOnly(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-proven")
	p := w.page(t, "dom-proven")
	r := &txtRecords{m: map[string][]string{}}
	doms := domainsOf(w, r)
	_, d, _, _ := doms.Set(w.ctx, w.org, p.ID, "status.proven.example")
	if claims, _ := w.svc.PublicDomains(bg); len(claims) != 0 {
		t.Fatalf("a pending claim routes: %v", claims)
	}
	r.set("status.proven.example", d.Token)
	if _, got, _, err := doms.VerifyNow(w.ctx, w.org, p.ID); err != nil || !got.Verified() {
		t.Fatalf("verify = %+v %v", got, err)
	}
	// Given up: kept in the index, served by nobody.
	_, cur, _ := doms.Get(w.ctx, w.org, p.ID)
	lapsed := *cur
	now := time.Now()
	lapsed.VerifiedAt, lapsed.UnverifiedAt = nil, &now
	if err := w.store.InTx(w.ctx, w.org, func(ctx context.Context) error {
		_, err := w.store.SaveDomainCheck(ctx, lapsed, cur.CheckedAt)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if claims, _ := w.svc.PublicDomains(bg); len(claims) != 1 || claims["status.proven.example"] != uuid.Nil {
		t.Fatalf("lapsed = %v", claims)
	}
	if _, _, _, err := doms.Set(w.ctx, w.org, p.ID, "www.proven.example"); err != nil {
		t.Fatal(err)
	}
	if claims, _ := w.svc.PublicDomains(bg); len(claims) != 0 {
		t.Fatalf("after a new domain = %v", claims)
	}
}

// TestSQLDomainCheckNeedsTheCheckItRead (fix round 1, M1): two checks
// computed from the same read cannot both write.
func TestSQLDomainCheckNeedsTheCheckItRead(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-race")
	p := w.page(t, "dom-race")
	doms := domainsOf(w, &txtRecords{m: map[string][]string{}})
	_, read, _, _ := doms.Set(w.ctx, w.org, p.ID, "status.race.example")
	save := func(failures int) bool {
		t.Helper()
		d := read
		now := time.Now()
		d.CheckedAt, d.Failures, d.LastResult = &now, failures, statuspages.DomainNotFound
		var saved bool
		if err := w.store.InTx(w.ctx, w.org, func(ctx context.Context) error {
			var err error
			saved, err = w.store.SaveDomainCheck(ctx, d, read.CheckedAt)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	if !save(1) || save(2) {
		t.Fatal("both checks from one read wrote")
	}
	if _, cur, _ := doms.Get(w.ctx, w.org, p.ID); cur.Failures != 1 {
		t.Fatalf("failures = %d", cur.Failures)
	}
}

// TestDeletePageReportsDomainChange (fix round 1, M3): deleting a page
// takes its claim with it, so the public listener is told at once.
func TestDeletePageReportsDomainChange(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-delete")
	p := w.page(t, "dom-delete")
	n := 0
	w.svc.OnDomainsChanged(func() { n++ })
	if _, err := w.svc.DeletePage(w.ctx, w.org, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DeletePage(w.ctx, w.org, p.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if n != 1 {
		t.Fatalf("told %d times, want 1", n)
	}
}

// TestSQLFailedLookupsAreRecheckedSooner (fix round 1, M5): a claim whose
// last lookup failed (the resolver, not the record) is due again after
// DomainErrorRecheck, not DomainRecheck, so domains come back soon after
// a resolver outage.
func TestSQLFailedLookupsAreRecheckedSooner(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "org-dom-recheck")
	doms := domainsOf(w, &txtRecords{m: map[string][]string{}})
	now := time.Now()
	checked := now.Add(-statuspages.DomainErrorRecheck - time.Minute)
	for slug, result := range map[string]statuspages.DomainResult{"dom-err": statuspages.DomainError, "dom-miss": statuspages.DomainNotFound} {
		p := w.page(t, slug)
		_, d, _, err := doms.Set(w.ctx, w.org, p.ID, slug+".recheck.example")
		if err != nil {
			t.Fatal(err)
		}
		d.CheckedAt, d.LastResult, d.Failures = &checked, result, 1
		if err := w.store.InTx(w.ctx, w.org, func(ctx context.Context) error {
			_, err := w.store.SaveDomainCheck(ctx, d, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	due, err := w.store.DueDomains(bg, now.Add(-statuspages.DomainRecheck), now.Add(-statuspages.DomainErrorRecheck), 10)
	if err != nil || len(due) != 1 || due[0].Domain != "dom-err.recheck.example" {
		t.Fatalf("due = %+v %v", due, err)
	}
}
