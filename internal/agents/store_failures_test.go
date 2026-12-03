package agents_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
)

// TestAdoptCertificateStoreFailures: a database failure after the
// adoption was allowed is returned with the failing step named, and a
// serial another organization's certificate holds is refused as unknown,
// with the registry untouched either way.
func TestAdoptCertificateStoreFailures(t *testing.T) {
	w := newAdoptWorld(t)
	store := agents.NewSQLStore(w.d)
	before := w.registry(t)

	// The certificate the database already holds for web-1 is registered:
	// the adoption only reads the agent back.
	live := w.first.SerialNumber.String()
	tests := []struct {
		name, serial, wantMsg string
	}{
		{name: "registering a new serial", serial: "adopt-new-serial", wantMsg: "upsert agent: "},
		{name: "reading the adopted agent back", serial: live, wantMsg: "read adopted agent: "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, cancel := context.WithCancel(ctx)
			defer cancel()
			_, err := store.AdoptCertificate(c, agents.Agent{OrgID: w.org, AgentName: "web-1", CertSerial: tc.serial},
				func(agents.AdoptionState) error { cancel(); return nil })
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("AdoptCertificate = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
			if got := w.registry(t); got != before {
				t.Fatalf("registry changed:\n%s\n%s", before, got)
			}
		})
	}

	t.Run("a serial another organization holds", func(t *testing.T) {
		other := seedOrg(t, w.q, "adopt-other-org")
		h := createHost(t, w.d, other, seedZone(t, w.q, other, "default"), "db-9")
		if err := w.svc.Register(ctx, registrationOf(other, h.ID, "db-9", "v1", "adopt-shared-serial")); err != nil {
			t.Fatal(err)
		}
		before := w.registry(t)
		_, err := store.AdoptCertificate(ctx, agents.Agent{OrgID: w.org, AgentName: "web-1", CertSerial: "adopt-shared-serial"},
			func(agents.AdoptionState) error { return nil })
		if !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("AdoptCertificate = %v; want ErrNotFound", err)
		}
		if got := w.registry(t); got != before {
			t.Fatalf("registry changed:\n%s\n%s", before, got)
		}
	})
}

// TestLocalChecksReadBackTheStoredShapes: the columns' edge shapes read
// back as a known report with lists that are never nil, and a column that
// does not decode names the host and the check.
func TestLocalChecksReadBackTheStoredShapes(t *testing.T) {
	svc, _, d, org, zone := newAgentWorld(t, "agent-local-shapes")
	h := createHost(t, d, org, zone, "shapes")
	if err := svc.Register(ctx, registrationOf(org, h.ID, "agent-shapes", "v1", "9701")); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	set := func(t *testing.T, checks string, problems []string) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, `UPDATE host_agents SET local_checks = $2::jsonb, local_check_problems = $3 WHERE host_id = $1`,
			h.ID, checks, problems); err != nil {
			t.Fatal(err)
		}
	}

	set(t, `[{"key":"local-null","plugin":"cpu","params":null,"interval_seconds":60},{"key":"local-bare","plugin":"cpu","interval_seconds":30}]`, nil)
	got, err := svc.LocalChecksByHosts(scoped, org, []uuid.UUID{h.ID})
	if err != nil {
		t.Fatal(err)
	}
	r := got[h.ID]
	if !r.Known || r.Problems == nil || len(r.Problems) != 0 || len(r.Checks) != 2 {
		t.Fatalf("report = %+v", r)
	}
	for _, c := range r.Checks {
		if c.Params == nil || len(c.Params) != 0 {
			t.Fatalf("check %q params = %#v; want an empty object", c.Key, c.Params)
		}
	}
	if keys := []string{r.Checks[0].Key, r.Checks[1].Key}; !slices.Equal(keys, []string{"local-null", "local-bare"}) {
		t.Fatalf("keys = %v", keys)
	}

	tests := []struct {
		name, checks, wantMsg string
	}{
		{name: "not a list", checks: `{"key":"x"}`, wantMsg: "host " + h.ID.String() + ": decode local checks: "},
		{name: "params not an object", checks: `[{"key":"local-text","plugin":"cpu","params":"text"}]`,
			wantMsg: "host " + h.ID.String() + `: decode params of local check "local-text": `},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set(t, tc.checks, []string{})
			if _, err := svc.LocalChecksByHosts(scoped, org, []uuid.UUID{h.ID}); err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("LocalChecksByHosts = %v; want %q…", err, tc.wantMsg)
			}
		})
	}
}

// TestHostReadsSurfaceStoreFailures: the per-host reads hand a database
// failure back, wrapped with the read it was.
func TestHostReadsSurfaceStoreFailures(t *testing.T) {
	svc, _, _, org, _ := newAgentWorld(t, "agent-read-failures")
	c, cancel := context.WithCancel(db.WithOrgScope(ctx, org))
	cancel()
	hosts := []uuid.UUID{uuid.New()}
	tests := []struct {
		name, wantMsg string
		call          func() error
	}{
		{name: "local checks", wantMsg: "list agent local checks: ", call: func() error {
			_, err := svc.LocalChecksByHosts(c, org, hosts)
			return err
		}},
		{name: "hosts with an agent", wantMsg: "list hosts with an agent: ", call: func() error {
			_, err := svc.HostsWithAgent(c, org, hosts)
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v; want %q… wrapping context.Canceled", err, tc.wantMsg)
			}
		})
	}
}
