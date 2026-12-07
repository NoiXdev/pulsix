package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestServiceReportsEveryStatementFailure fails each statement of each
// service call in turn (testdb.QueryFailer.SweepEach), on the real store:
// enrolment tokens created, listed and revoked, job tokens revoked, facts
// recorded, and every read of the organization's agents. Every failure
// reaches the caller with its cause.
func TestServiceReportsEveryStatementFailure(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	svc := agents.NewService(agents.NewSQLStore(d), agents.WithCA(pinnedCA{}))
	org := seedOrg(t, q, "agents-sweep")
	zone := seedZone(t, q, org, "default")
	host := createHost(t, d, org, zone, "web-1").ID
	ctx := db.WithOrgScope(context.Background(), org)
	expires := time.Now().Add(time.Hour)
	token := func() agents.TokenInput {
		return agents.TokenInput{ZoneID: zone, NameHint: "edge", MaxUses: 5, ExpiresAt: expires}
	}
	ignoreNotFound := func(err error) error {
		if errors.Is(err, agents.ErrNotFound) {
			return nil
		}
		return err
	}
	steps := failer.SweepEach(t, map[string]func() error{
		"CreateToken": func() error { _, err := svc.CreateToken(ctx, org, token()); return err },
		"ListTokens":  func() error { _, err := svc.ListTokens(ctx, org); return err },
		"RevokeToken": func() error {
			tok, err := svc.CreateToken(ctx, org, token())
			if err != nil {
				return err
			}
			list, err := svc.ListTokens(ctx, org)
			if err != nil {
				return err
			}
			for _, l := range list {
				if l.ID == tok.ID {
					return svc.RevokeToken(ctx, org, l.ID)
				}
			}
			return nil
		},
		"RevokeJobTokens":    func() error { _, err := svc.RevokeJobTokens(ctx, org, uuid.Must(uuid.NewV7())); return err },
		"RecordFacts":        func() error { return svc.RecordFacts(ctx, org, host, map[string]string{"os": "linux"}) },
		"List":               func() error { _, err := svc.List(ctx, org); return err },
		"ListView":           func() error { _, err := svc.ListView(ctx, org); return err },
		"ViewByHost":         func() error { _, err := svc.ViewByHost(ctx, org, host); return ignoreNotFound(err) },
		"OnlineProbeAgents":  func() error { _, err := svc.OnlineProbeAgents(ctx, org); return err },
		"SecretsByHost":      func() error { _, err := svc.SecretsByHost(ctx, org, host); return ignoreNotFound(err) },
		"LocalChecksByHost":  func() error { _, err := svc.LocalChecksByHost(ctx, org, host); return ignoreNotFound(err) },
		"LocalChecksByHosts": func() error { _, err := svc.LocalChecksByHosts(ctx, org, []uuid.UUID{host}); return err },
		"HostsWithAgent":     func() error { _, err := svc.HostsWithAgent(ctx, org, []uuid.UUID{host}); return err },
		"GetByHost":          func() error { _, err := svc.GetByHost(ctx, org, host); return ignoreNotFound(err) },
	})
	for name, n := range steps {
		if n == 0 {
			t.Errorf("%s ran no statement", name)
		}
	}
}
