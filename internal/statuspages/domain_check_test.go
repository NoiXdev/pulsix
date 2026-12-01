package statuspages

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// TestNextDomainState pins plan 5C-2 R5 on a fake clock.
func TestNextDomainState(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	type step struct {
		hour   int
		result DomainResult
		want   DomainState
	}
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{"pending stays pending on failures", []step{{0, DomainNotFound, DomainPending}, {6, DomainMismatch, DomainPending}, {48, DomainError, DomainPending}, {96, DomainNotFound, DomainPending}}},
		{"a good check verifies", []step{{0, DomainNotFound, DomainPending}, {1, DomainOK, DomainVerified}}},
		{"three failures under 24 h keep it served", []step{{0, DomainOK, DomainVerified}, {6, DomainNotFound, DomainFailing}, {12, DomainNotFound, DomainFailing}, {18, DomainNotFound, DomainFailing}, {29, DomainNotFound, DomainFailing}}},
		{"three failures over 24 h give it up", []step{{0, DomainOK, DomainVerified}, {6, DomainNotFound, DomainFailing}, {12, DomainError, DomainFailing}, {18, DomainMismatch, DomainFailing}, {30, DomainNotFound, DomainUnverified}}},
		{"two failures over 24 h keep it served", []step{{0, DomainOK, DomainVerified}, {6, DomainNotFound, DomainFailing}, {40, DomainNotFound, DomainFailing}}},
		{"many quick clicks keep it served", []step{{0, DomainOK, DomainVerified}, {1, DomainNotFound, DomainFailing}, {1, DomainNotFound, DomainFailing}, {1, DomainNotFound, DomainFailing}, {1, DomainNotFound, DomainFailing}, {2, DomainNotFound, DomainFailing}}},
		{"a good check in between resets the run", []step{{0, DomainOK, DomainVerified}, {6, DomainNotFound, DomainFailing}, {12, DomainNotFound, DomainFailing}, {18, DomainOK, DomainVerified}, {24, DomainNotFound, DomainFailing}, {30, DomainNotFound, DomainFailing}, {36, DomainNotFound, DomainFailing}}},
		{"in use counts as a failure", []step{{0, DomainOK, DomainVerified}, {6, DomainInUse, DomainFailing}, {12, DomainInUse, DomainFailing}, {30, DomainInUse, DomainUnverified}}},
		{"an unverified domain comes back", []step{{0, DomainOK, DomainVerified}, {1, DomainError, DomainFailing}, {2, DomainError, DomainFailing}, {25, DomainError, DomainUnverified}, {31, DomainNotFound, DomainUnverified}, {37, DomainOK, DomainVerified}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var d Domain
			var firstVerified *time.Time
			for i, s := range c.steps {
				d = nextDomainState(d, s.result, at(s.hour))
				if got := d.State(); got != s.want {
					t.Fatalf("step %d (%dh %s): state %s, want %s", i, s.hour, s.result, got, s.want)
				}
				if d.LastResult != s.result || d.CheckedAt == nil || !d.CheckedAt.Equal(at(s.hour)) {
					t.Fatalf("step %d: result %q checked %v", i, d.LastResult, d.CheckedAt)
				}
				if d.Verified() && firstVerified == nil {
					firstVerified = d.VerifiedAt
				}
				if d.Verified() && d.State() != DomainVerified && !d.VerifiedAt.Equal(*firstVerified) {
					t.Fatalf("step %d: verified_at moved to %v", i, d.VerifiedAt)
				}
				if !d.Verified() {
					firstVerified = nil
				}
			}
		})
	}
}

// TestNextDomainStateKeepsTheFirstVerification: a good check of a
// verified domain does not move verified_at.
func TestNextDomainStateKeepsTheFirstVerification(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d := nextDomainState(Domain{}, DomainOK, t0)
	d = nextDomainState(d, DomainOK, t0.Add(6*time.Hour))
	if !d.VerifiedAt.Equal(t0) {
		t.Fatalf("verified_at = %v, want %v", d.VerifiedAt, t0)
	}
}

// fakeResolver answers TXT lookups from a map; a name in hang blocks
// until the lookup's context ends.
type fakeResolver struct {
	records map[string][]string
	errs    map[string]error
	hang    map[string]bool
	asked   chan string
}

func (f *fakeResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if f.asked != nil {
		f.asked <- name
	}
	if f.hang[name] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := f.errs[name]; err != nil {
		return nil, err
	}
	if recs, ok := f.records[name]; ok {
		return recs, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func TestLookupDomain(t *testing.T) {
	name := TXTName("status.customer.example")
	for _, c := range []struct {
		name string
		r    *fakeResolver
		want DomainResult
	}{
		{"match", &fakeResolver{records: map[string][]string{name: {"other", " tok "}}}, DomainOK},
		{"mismatch", &fakeResolver{records: map[string][]string{name: {"other", "tok2", "TOK"}}}, DomainMismatch},
		{"no records", &fakeResolver{records: map[string][]string{name: {}}}, DomainNotFound},
		{"nxdomain", &fakeResolver{}, DomainNotFound},
		{"servfail", &fakeResolver{errs: map[string]error{name: &net.DNSError{Err: "server misbehaving", Name: name, IsTemporary: true}}}, DomainError},
		{"other error", &fakeResolver{errs: map[string]error{name: errors.New("boom")}}, DomainError},
		{"timeout", &fakeResolver{hang: map[string]bool{name: true}}, DomainError},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := lookupDomain(context.Background(), c.r, "status.customer.example", "tok", 20*time.Millisecond); got != c.want {
				t.Fatalf("lookupDomain = %q, want %q", got, c.want)
			}
		})
	}
}
