package chain_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/chain"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// newTracedEnv is newEnv on a database whose statements a
// testdb.QueryFailer can fail one at a time.
func newTracedEnv(t *testing.T, failer *testdb.QueryFailer) *env {
	t.Helper()
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	o, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: newID(), Slug: "chain-steps-" + uuid.NewString()[:8], Name: "chain"})
	if err != nil {
		t.Fatal(err)
	}
	inline := "- hosts: all\n  tasks: []\n"
	pb, err := q.CreatePlaybook(ctx, gen.CreatePlaybookParams{ID: newID(), OrgID: o.ID, Inline: &inline, Source: "editor"})
	if err != nil {
		t.Fatal(err)
	}
	zone := newID()
	if _, err := d.Pool().Exec(ctx, `INSERT INTO zones (id, org_id, slug, name) VALUES ($1,$2,'z','z')`, zone, o.ID); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, d: d, org: o.ID, store: chain.NewSQLStore(d), scoped: db.WithOrgScope(ctx, o.ID), pb: pb.ID, zone: zone}
}

// TestSQLStoreNamesEveryFailingStatement: each statement of planning,
// copying, clearing, resolving, sweeping and dismissing follow-ups fails
// in turn (testdb.QueryFailer); the call answers behind that statement's
// wrap text, and the planned follow-up is still pending afterwards.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	e := newTracedEnv(t, failer)
	follow := e.template("follow")
	root := e.template("root", follow)
	group := newID()
	e.plan(group, root, nil)
	e.job(group, "succeeded", nil, nil)
	cc := jobs.ChainContext{RootTrigger: "manual", Depth: 1, Path: []uuid.UUID{root}}
	now := time.Now()
	later := now.Add(time.Hour)

	for _, c := range []struct {
		name, query, want string
		call              func() error
	}{
		{"plan", "PlanTemplateFollowUps", "plan template follow-ups: ", func() error {
			return e.store.PlanFollowUps(e.scoped, e.org, newID(), root, nil, cc)
		}},
		{"plan override", "InsertRunFollowUp", "plan override follow-up: ", func() error {
			return e.store.PlanFollowUps(e.scoped, e.org, newID(), root, &[]uuid.UUID{follow}, cc)
		}},
		{"copy", "CopyRunFollowUps", "copy follow-ups: ", func() error {
			return e.store.CopyFollowUps(e.scoped, e.org, group, newID(), nil, nil)
		}},
		{"clear", "ClearUnstartedRunFollowUps", "clear unstarted follow-ups: ", func() error { return e.store.ClearUnstarted(e.scoped, e.org, newID()) }},
		{"resolve", "HasPendingFollowUps", "check pending follow-ups: ", func() error {
			return e.store.ResolveGroup(e.scoped, e.org, group, jobs.StatusSucceeded, now)
		}},
		{"resolve", "PlayedHosts", "read played hosts: ", func() error {
			return e.store.ResolveGroup(e.scoped, e.org, group, jobs.StatusSucceeded, now)
		}},
		{"resolve", "ResolvePendingFollowUps", "resolve follow-ups: ", func() error {
			return e.store.ResolveGroup(e.scoped, e.org, group, jobs.StatusFailed, now)
		}},
		{"sweep", "ListStalePendingFollowUps", "list stale follow-ups: ", func() error { _, err := e.store.SweepStale(ctx, later, 10); return err }},
		{"dismiss", "DismissPendingFollowUps", "dismiss follow-ups: ", func() error {
			_, err := e.store.Dismiss(e.scoped, e.org, group, "a person dismissed it", now)
			return err
		}},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	// A group whose outcome cannot be read is left pending by the sweep,
	// which goes on and reports it unresolved.
	failer.Fail("RunGroupOutcome", 1)
	n, err := e.store.SweepStale(ctx, later, 10)
	failer.Reset()
	if err != nil || n != 0 {
		t.Fatalf("sweep with an unreadable group = %d, %v; want 0 resolved", n, err)
	}
	rows := e.rows(group)
	if len(rows) != 1 || rows[0].State != chain.StatePending {
		t.Fatalf("follow-ups after the failures = %+v, want the one pending", rows)
	}
}
