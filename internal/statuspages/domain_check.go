package statuspages

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
)

// A custom domain's claim and its verification (backlog 5.2; plan 5C-2
// R3-R5): the TXT lookup and the pure state machine a check's result
// moves a claim through.

// Verification timing (spec "5C-2").
const (
	// DomainRecheck is how old a check may get before the round repeats it.
	DomainRecheck = 6 * time.Hour
	// DomainFailLimit failed checks in a row, spanning at least
	// DomainFailSpan, give a verified domain up.
	DomainFailLimit = 3
	DomainFailSpan  = 24 * time.Hour
	// DomainLapseRouting is how long a domain given up keeps the web
	// interface away from its host (status routes or the one 404 only);
	// after it the host is any host again (fix round 2, N1).
	DomainLapseRouting = 30 * 24 * time.Hour
	// DomainErrorRecheck is how soon a claim whose last lookup failed (the
	// resolver, not the record) is checked again, so domains come back
	// soon after a resolver outage (fix round 1, M5).
	DomainErrorRecheck = 30 * time.Minute
	// DomainLookupTimeout bounds one TXT lookup.
	DomainLookupTimeout = 5 * time.Second
)

// DomainResult is a check's outcome (plan R4).
type DomainResult string

const (
	// DomainUnchecked is a claim no check has seen yet.
	DomainUnchecked DomainResult = ""
	DomainOK        DomainResult = "ok"
	// DomainNotFound is no TXT record at the name.
	DomainNotFound DomainResult = "not_found"
	// DomainMismatch is TXT records, none holding the token.
	DomainMismatch DomainResult = "mismatch"
	// DomainError is a lookup that failed or timed out.
	DomainError DomainResult = "error"
	// DomainInUse is a matching record for a domain another page serves.
	DomainInUse DomainResult = "in_use"
)

// DomainState is how the editor shows a claim.
type DomainState string

const (
	// DomainPending was never verified (or was set anew).
	DomainPending DomainState = "pending"
	// DomainVerified is served, the last check good.
	DomainVerified DomainState = "verified"
	// DomainFailing is still served, but its last checks failed.
	DomainFailing DomainState = "failing"
	// DomainUnverified was verified, then given up: served no longer.
	DomainUnverified DomainState = "unverified"
)

// Domain is a page's custom domain claim.
type Domain struct {
	OrgID, PageID uuid.UUID
	Domain        string
	// Token is the TXT record's value; never shown publicly.
	Token string
	// VerifiedAt is set while the domain is served.
	VerifiedAt *time.Time
	// UnverifiedAt is when a verified domain was last given up.
	UnverifiedAt *time.Time
	CheckedAt    *time.Time
	// Failures counts failed checks in a row since FailingSince.
	Failures     int
	FailingSince *time.Time
	LastResult   DomainResult
	CreatedAt    time.Time
}

// Verified reports whether the domain is served.
func (d Domain) Verified() bool { return d.VerifiedAt != nil }

// State is the claim as the editor shows it.
func (d Domain) State() DomainState {
	switch {
	case d.Verified() && d.Failures > 0:
		return DomainFailing
	case d.Verified():
		return DomainVerified
	case d.UnverifiedAt != nil:
		return DomainUnverified
	}
	return DomainPending
}

// nextDomainState is the claim after a check with result at now (plan
// R5): a good check verifies (keeping the first verification), a failed
// one counts, and a verified domain is given up once DomainFailLimit
// failures in a row span DomainFailSpan.
func nextDomainState(d Domain, result DomainResult, now time.Time) Domain {
	d.CheckedAt, d.LastResult = &now, result
	if result == DomainOK {
		if d.VerifiedAt == nil {
			d.VerifiedAt = &now
		}
		d.UnverifiedAt, d.Failures, d.FailingSince = nil, 0, nil
		return d
	}
	d.Failures++
	if d.FailingSince == nil {
		d.FailingSince = &now
	}
	if d.VerifiedAt != nil && d.Failures >= DomainFailLimit && now.Sub(*d.FailingSince) >= DomainFailSpan {
		d.VerifiedAt, d.UnverifiedAt = nil, &now
	}
	return d
}

// Resolver looks TXT records up; *net.Resolver satisfies it.
type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// lookupDomain checks whether the TXT record at TXTName(domain) holds
// token, within timeout.
func lookupDomain(ctx context.Context, r Resolver, domain, token string, timeout time.Duration) DomainResult {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	records, err := r.LookupTXT(ctx, TXTName(domain))
	var dnsErr *net.DNSError
	switch {
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		return DomainNotFound
	case err != nil:
		return DomainError
	case len(records) == 0:
		return DomainNotFound
	}
	for _, rec := range records {
		if strings.TrimSpace(rec) == token {
			return DomainOK
		}
	}
	return DomainMismatch
}
