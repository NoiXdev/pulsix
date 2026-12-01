package statuspages

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/db"
)

// Custom domains of status pages (backlog 5.2; plan 5C-2): a person sets,
// removes and verifies a page's domain; the round re-checks every claim
// every DomainRecheck, one manager at a time.

// ErrDomainInUse is a domain another page of the installation serves.
var ErrDomainInUse = errors.New("the domain is served by another status page")

// ErrTooSoon is a "Verify now" within DomainVerifyCooldown of the claim's
// last check (fix round 1, M1).
var ErrTooSoon = errors.New("the domain was checked moments ago; try again in a few seconds")

// DomainVerifyCooldown is the least time between a claim's last check
// and a "Verify now" (fix round 1, M1): each check is a lookup, a write
// and an audit entry.
const DomainVerifyCooldown = 15 * time.Second

// The re-check round (plan R6).
const (
	// DomainRoundInterval is the period between rounds.
	DomainRoundInterval = 5 * time.Minute
	// DomainRoundBatch is the most claims one round checks.
	DomainRoundBatch = 200
	// DomainWorkers is how many lookups run at once.
	DomainWorkers = 8
	// DomainLockKey is the round's pg_try_advisory_lock key. Arbitrary but
	// must never change; next to the roll-up's 8321.
	DomainLockKey = int64(8322)
	// domainRoundTimeout bounds one round.
	domainRoundTimeout = 4 * time.Minute
)

// DomainStore is the custom domains' database port.
type DomainStore interface {
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error
	LockPage(ctx context.Context, orgID, pageID uuid.UUID) error
	GetPage(ctx context.Context, orgID, id uuid.UUID) (Page, error)
	// GetDomain reads a page's claim; ErrNotFound without one.
	GetDomain(ctx context.Context, orgID, pageID uuid.UUID) (Domain, error)
	// UpsertDomain claims domain for the page with token, replacing any
	// earlier claim and its state.
	UpsertDomain(ctx context.Context, orgID, pageID uuid.UUID, domain, token string) (Domain, error)
	// DeleteDomain removes a page's claim; ErrNotFound without one.
	DeleteDomain(ctx context.Context, orgID, pageID uuid.UUID) error
	// SaveDomainCheck writes d's check state to the claim with d's domain
	// and token whose last check is still prev, answering false when that
	// claim is gone (plan R7) or another check wrote it meanwhile (fix
	// round 1, M1), and ErrDomainInUse when d is verified and another
	// page serves the domain.
	SaveDomainCheck(ctx context.Context, d Domain, prev *time.Time) (bool, error)
	// DueDomains lists, across organizations, up to limit claims never
	// checked, last checked at or before due, or at or before dueError
	// when that lookup failed, oldest first.
	DueDomains(ctx context.Context, due, dueError time.Time, limit int) ([]Domain, error)
}

// Auditor records the round's system events; *audit.Recorder satisfies
// it.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
}

// DomainsDeps wires Domains.
type DomainsDeps struct {
	Store    DomainStore
	Resolver Resolver
	Rules    DomainRules
	// Locker holds the round to one manager; nil skips locking (tests).
	Locker Locker
	// Audit records the round's verified-state changes; nil records none.
	Audit Auditor
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Rand is the tokens' entropy; nil is crypto/rand.
	Rand io.Reader
	// LookupTimeout bounds one lookup; zero is DomainLookupTimeout.
	LookupTimeout time.Duration
	Log           *slog.Logger
}

// Domains manages custom domains.
type Domains struct {
	d       DomainsDeps
	mu      sync.Mutex
	changed []func()
}

// NewDomains wires the service.
func NewDomains(d DomainsDeps) *Domains {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	if d.LookupTimeout == 0 {
		d.LookupTimeout = DomainLookupTimeout
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Domains{d: d}
}

// OnChange registers fn to run after a claim changes which domains are
// served or claimed on this manager: a set, a removal, a verification
// gained or lost (plan R11).
func (s *Domains) OnChange(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed = append(s.changed, fn)
}

func (s *Domains) notify() {
	s.mu.Lock()
	fns := append([]func(){}, s.changed...)
	s.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// Get reads a page and its claim; the claim is nil without one.
func (s *Domains) Get(ctx context.Context, orgID, pageID uuid.UUID) (Page, *Domain, error) {
	p, err := s.d.Store.GetPage(ctx, orgID, pageID)
	if err != nil {
		return Page{}, nil, err
	}
	d, err := s.d.Store.GetDomain(ctx, orgID, pageID)
	if errors.Is(err, ErrNotFound) {
		return p, nil, nil
	}
	if err != nil {
		return Page{}, nil, err
	}
	return p, &d, nil
}

// Set claims raw (normalised, plan R1) for the page. The same domain
// again keeps the claim as it is (changed false); another one replaces
// the old claim with a new token, unverified (plan R3).
func (s *Domains) Set(ctx context.Context, orgID, pageID uuid.UUID, raw string) (p Page, out Domain, changed bool, err error) {
	name, err := NormalizeDomain(raw, s.d.Rules)
	if err != nil {
		return Page{}, Domain{}, false, err
	}
	token, err := newDomainToken(s.d.Rand)
	if err != nil {
		return Page{}, Domain{}, false, err
	}
	err = s.d.Store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.d.Store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		if p, err = s.d.Store.GetPage(ctx, orgID, pageID); err != nil {
			return err
		}
		cur, err := s.d.Store.GetDomain(ctx, orgID, pageID)
		switch {
		case err == nil && cur.Domain == name:
			out = cur
			return nil
		case err != nil && !errors.Is(err, ErrNotFound):
			return err
		}
		changed = true
		out, err = s.d.Store.UpsertDomain(ctx, orgID, pageID, name, token)
		return err
	})
	if err != nil {
		return Page{}, Domain{}, false, err
	}
	if changed {
		s.notify()
	}
	return p, out, changed, nil
}

// Remove deletes the page's claim; ErrNotFound without one. The domain
// stops being served at once (plan R11).
func (s *Domains) Remove(ctx context.Context, orgID, pageID uuid.UUID) (p Page, gone Domain, err error) {
	err = s.d.Store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.d.Store.LockPage(ctx, orgID, pageID); err != nil {
			return err
		}
		if p, err = s.d.Store.GetPage(ctx, orgID, pageID); err != nil {
			return err
		}
		if gone, err = s.d.Store.GetDomain(ctx, orgID, pageID); err != nil {
			return err
		}
		return s.d.Store.DeleteDomain(ctx, orgID, pageID)
	})
	if err != nil {
		return Page{}, Domain{}, err
	}
	s.notify()
	return p, gone, nil
}

// VerifyNow checks the page's claim at once ("Verify now") and answers
// the claim before and after; ErrNotFound without one, ErrTooSoon within
// DomainVerifyCooldown of its last check. The lookup runs outside any
// transaction; when another check wrote the claim meanwhile, the answer
// is the claim as that check left it (fix round 1, M1).
func (s *Domains) VerifyNow(ctx context.Context, orgID, pageID uuid.UUID) (p Page, after, before Domain, err error) {
	if p, err = s.d.Store.GetPage(ctx, orgID, pageID); err != nil {
		return Page{}, Domain{}, Domain{}, err
	}
	if before, err = s.d.Store.GetDomain(ctx, orgID, pageID); err != nil {
		return Page{}, Domain{}, Domain{}, err
	}
	if c := before.CheckedAt; c != nil && s.d.Now().Sub(*c) < DomainVerifyCooldown {
		return Page{}, Domain{}, Domain{}, ErrTooSoon
	}
	after, err = s.check(ctx, before)
	if errors.Is(err, ErrNotFound) {
		cur, gerr := s.d.Store.GetDomain(ctx, orgID, pageID)
		if gerr == nil && cur.Domain == before.Domain && cur.Token == before.Token {
			return p, cur, before, nil
		}
	}
	if err != nil {
		return Page{}, Domain{}, Domain{}, err
	}
	return p, after, before, nil
}

// check looks d up and writes the result; a claim changed or removed
// meanwhile answers ErrNotFound.
func (s *Domains) check(ctx context.Context, d Domain) (Domain, error) {
	result := lookupDomain(ctx, s.d.Resolver, d.Domain, d.Token, s.d.LookupTimeout)
	now := s.d.Now()
	next := nextDomainState(d, result, now)
	saved, err := s.save(ctx, next, d.CheckedAt)
	if errors.Is(err, ErrDomainInUse) {
		next = nextDomainState(d, DomainInUse, now)
		saved, err = s.save(ctx, next, d.CheckedAt)
	}
	if err != nil {
		return Domain{}, err
	}
	if !saved {
		return Domain{}, ErrNotFound
	}
	if next.Verified() != d.Verified() {
		s.notify()
	}
	return next, nil
}

func (s *Domains) save(ctx context.Context, d Domain, prev *time.Time) (bool, error) {
	var saved bool
	err := s.d.Store.InTx(ctx, d.OrgID, func(ctx context.Context) error {
		var err error
		saved, err = s.d.Store.SaveDomainCheck(ctx, d, prev)
		return err
	})
	return saved, err
}

// DomainRoundResult is what one round did.
type DomainRoundResult struct {
	// Locked is false when another manager held the round.
	Locked bool
	// Checked counts the claims looked up; Verified and Unverified the
	// changes of verified state; Errors the claims whose result could not
	// be written.
	Checked, Verified, Unverified, Errors int
}

// Run checks the due claims every DomainRoundInterval until ctx ends,
// starting with a round at once. A panicking round is logged and the loop
// goes on.
func (s *Domains) Run(ctx context.Context) {
	t := time.NewTicker(DomainRoundInterval)
	defer t.Stop()
	for {
		s.safeRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Domains) safeRound(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			s.d.Log.ErrorContext(ctx, "status domain round panicked", "panic", v, "stack", string(debug.Stack()))
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, domainRoundTimeout)
	defer cancel()
	if _, err := s.Round(rctx); err != nil && ctx.Err() == nil {
		s.d.Log.ErrorContext(ctx, "status domain round", "err", err)
	}
}

// Round checks up to DomainRoundBatch due claims with DomainWorkers
// lookups at once, each bounded by its own timeout, so one slow answer
// holds one worker and nothing else (plan R6).
func (s *Domains) Round(ctx context.Context) (DomainRoundResult, error) {
	var res DomainRoundResult
	if s.d.Locker != nil {
		ok, err := s.d.Locker.TryLock(ctx)
		if err != nil {
			return res, fmt.Errorf("lock the status domain round: %w", err)
		}
		if !ok {
			return res, nil
		}
		defer s.d.Locker.Unlock(context.WithoutCancel(ctx))
	}
	res.Locked = true
	now := s.d.Now()
	due, err := s.d.Store.DueDomains(ctx, now.Add(-DomainRecheck), now.Add(-DomainErrorRecheck), DomainRoundBatch)
	if err != nil {
		return res, fmt.Errorf("list due status domains: %w", err)
	}
	var mu sync.Mutex
	work := make(chan Domain)
	var wg sync.WaitGroup
	for range min(DomainWorkers, len(due)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range work {
				after, err := s.check(ctx, d)
				mu.Lock()
				res.Checked++
				switch {
				case errors.Is(err, ErrNotFound):
					// Changed or removed meanwhile: nothing to write.
				case err != nil:
					res.Errors++
					s.d.Log.ErrorContext(ctx, "status domain check", "org", d.OrgID, "page", d.PageID, "err", err)
				case after.Verified() && !d.Verified():
					res.Verified++
				case !after.Verified() && d.Verified():
					res.Unverified++
				}
				mu.Unlock()
				if err == nil {
					s.auditChange(ctx, d, after)
				}
			}
		}()
	}
	for _, d := range due {
		select {
		case work <- d:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(work)
	wg.Wait()
	return res, ctx.Err()
}

// auditChange records a verified-state change the round made (plan R8);
// the token never reaches the event.
func (s *Domains) auditChange(ctx context.Context, before, after Domain) {
	if s.d.Audit == nil || before.Verified() == after.Verified() {
		return
	}
	action, summary := "statusPageDomainVerified", fmt.Sprintf("the custom domain %s of a status page was verified: its TXT record was found", after.Domain)
	if !after.Verified() {
		action = "statusPageDomainUnverified"
		summary = fmt.Sprintf("the custom domain %s of a status page is no longer served: %d checks in a row over %s failed (%s)",
			after.Domain, after.Failures, DomainFailSpan, after.LastResult)
	}
	org := after.OrgID
	if err := s.d.Audit.Record(db.WithOrgScope(ctx, org), audit.Event{
		OrgID: &org, ActorKind: audit.ActorKindSystem, Action: action, ObjectType: "status_page", ObjectID: after.PageID.String(),
		Summary: summary, Meta: map[string]any{"domain": after.Domain, "result": string(after.LastResult)},
	}); err != nil {
		s.d.Log.ErrorContext(ctx, "audit a status domain change", "org", org, "err", err)
	}
}

// domainTokenEncoding is lower-case base32 without padding.
var domainTokenEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// newDomainToken draws a claim's token: 128 bits, 26 characters (plan R3).
func newDomainToken(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("draw a domain token: %w", err)
	}
	return strings.ToLower(domainTokenEncoding.EncodeToString(b[:])), nil
}
