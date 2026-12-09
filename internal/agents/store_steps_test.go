package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSQLStoreNamesEveryFailingStatement: each statement of the registry
// fails in turn (testdb.QueryFailer, so statements inside a transaction
// are reached too) and the call answers behind its own wrap text; the
// agent and its token are as they were afterwards.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	org := seedOrg(t, q, "agents-steps")
	zone := seedZone(t, q, org, "default")
	host := createHost(t, d, org, zone, "steps-host")
	store := agents.NewSQLStore(d)
	scoped := db.WithOrgScope(context.Background(), org)
	now := time.Now()

	agent := agents.Agent{OrgID: org, HostID: host.ID, AgentName: "steps", CertSerial: "serial-1", Version: "1.0.0", CertNotBefore: now.Add(-time.Hour)}
	if err := store.Register(scoped, agent); err != nil {
		t.Fatal(err)
	}
	tok, err := store.CreateToken(scoped, agents.Token{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, MaxUses: 1, ExpiresAt: now.Add(time.Hour)}, []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	claim := func(context.Context, agents.Token, []byte) error { return nil }
	renewed := agent
	renewed.CertSerial = "serial-2"

	for _, c := range []struct {
		query, want string
		call        func() error
	}{
		{"CreateAgentEnrollment", "create enrollment: ", func() error {
			_, err := store.CreateToken(scoped, agents.Token{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, MaxUses: 1, ExpiresAt: now.Add(time.Hour)}, []byte("h"))
			return err
		}},
		{"ListPendingAgentEnrollments", "list enrollments: ", func() error { _, err := store.ListTokens(scoped, org, now); return err }},
		{"DeleteAgentEnrollment", "delete enrollment: ", func() error { return store.RevokeToken(scoped, org, tok.ID) }},
		{"DeleteUnusedJobAgentEnrollments", "revoke job enrollments: ", func() error { _, err := store.RevokeJobTokens(scoped, org, uuid.New()); return err }},
		{"GetAgentEnrollmentOrg", "find enrollment: ", func() error { _, err := store.EnrollmentOrg(context.Background(), tok.ID); return err }},
		{"GetAgentEnrollmentOrg", "find enrollment: ", func() error { return store.Claim(scoped, org, tok.ID, time.Now(), claim) }},
		{"LockAgentEnrollment", "lock enrollment: ", func() error { return store.Claim(scoped, org, tok.ID, time.Now(), claim) }},
		{"ConsumeAgentEnrollmentUse", "consume enrollment use: ", func() error { return store.Claim(scoped, org, tok.ID, time.Now(), claim) }},
		{"LockLiveAgentCertificate", "lock renewed agent certificate: ", func() error { return store.Renew(scoped, renewed, "serial-1") }},
		{"UpsertHostAgent", "upsert agent: ", func() error { return store.Renew(scoped, renewed, "serial-1") }},
		{"RevokeAgentCertificates", "revoke previous agent certificate: ", func() error { return store.Renew(scoped, renewed, "serial-1") }},
		{"InsertAgentCertificate", "insert agent certificate: ", func() error { return store.Renew(scoped, renewed, "serial-1") }},
		{"LookupAgentSerial", "look up agent serial: ", func() error { _, err := store.GetBySerial(context.Background(), "serial-1"); return err }},
		{"TouchAgentBySerial", "touch agent: ", func() error { return store.Touch(context.Background(), "serial-1", "1.0.0") }},
		{"RecordAgentHeartbeat", "record agent heartbeat: ", func() error {
			_, err := store.Heartbeat(context.Background(), "serial-1", "1.0.0", agents.SecretsReport{}, agents.LocalChecksReport{}, false, nil, agents.ResultDrops{})
			return err
		}},
		{"RecordAgentConfigCheck", "record agent config check: ", func() error { return store.RecordConfigCheck(context.Background(), "serial-1", "a", "b") }},
		{"ListHostAgents", "list agents: ", func() error { _, err := store.List(scoped, org); return err }},
		{"GetHostAgent", "get host agent: ", func() error { _, err := store.GetByHost(scoped, org, host.ID); return err }},
		{"RevokeAgentCertificates", "revoke agent certificates: ", func() error { return store.Revoke(scoped, org, host.ID) }},
		{"DeleteHostAgent", "delete agent: ", func() error { return store.Revoke(scoped, org, host.ID) }},
		{"UpsertHostFacts", "merge host facts: ", func() error { return store.RecordFacts(scoped, org, host.ID, map[string]string{"os": "linux"}) }},
		{"UpsertFactTag", "upsert fact tag: ", func() error { return store.RecordFacts(scoped, org, host.ID, map[string]string{"os": "linux"}) }},
	} {
		t.Run(c.query+"/"+strings.TrimSuffix(c.want, ": "), func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	got, err := store.GetByHost(scoped, org, host.ID)
	if err != nil || got.CertSerial != "serial-1" {
		t.Fatalf("agent after the failures = %+v, %v; want serial-1 still live", got, err)
	}
	toks, err := store.ListTokens(scoped, org, now)
	if err != nil || len(toks) != 1 || toks[0].ID != tok.ID || toks[0].Uses != 0 {
		t.Fatalf("tokens after the failures = %+v, %v; want the one, unused", toks, err)
	}
}

// TestClaimOfAnotherOrganizationsTokenIsInvalid: a token is invisible to
// every organization but its own.
func TestClaimOfAnotherOrganizationsTokenIsInvalid(t *testing.T) {
	_, store, d, org, zone := newAgentWorld(t, "agents-claim-other")
	other := seedOrg(t, gen.New(d.Pool()), "agents-claim-other-2")
	scoped := db.WithOrgScope(context.Background(), org)
	tok, err := store.CreateToken(scoped, agents.Token{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, MaxUses: 1, ExpiresAt: time.Now().Add(time.Hour)}, []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = store.Claim(db.WithOrgScope(context.Background(), other), other, tok.ID, time.Now(), func(context.Context, agents.Token, []byte) error {
		called = true
		return nil
	})
	if !errors.Is(err, agents.ErrTokenInvalid) || called {
		t.Fatalf("claim from another organization = %v (claim ran: %v), want ErrTokenInvalid", err, called)
	}
}
