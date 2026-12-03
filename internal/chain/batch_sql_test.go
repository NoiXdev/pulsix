package chain_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/chain"
	"github.com/noixdev/pulsix/internal/jobs"
)

// dueBatch plans one follow-up of a succeeded run and locks it.
func dueBatch(t *testing.T, e *env) (chain.DueBatch, chain.FollowUp, uuid.UUID) {
	t.Helper()
	b := e.template("b")
	a := e.template("a", b)
	group, h1 := newID(), newID()
	e.plan(group, a, nil)
	e.job(group, "succeeded", []uuid.UUID{h1}, map[string][]uuid.UUID{"ok_hosts": {h1}})
	now := time.Now().Truncate(time.Microsecond)
	if err := e.store.ResolveGroup(e.scoped, e.org, group, jobs.StatusSucceeded, now); err != nil {
		t.Fatal(err)
	}
	batch, err := e.store.LockDue(ctx, now.Add(time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = batch.Rollback(context.Background()) })
	var mine []chain.FollowUp
	for _, r := range batch.Rows() {
		if r.OrgID == e.org {
			mine = append(mine, r)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("locked rows of the organization = %+v, want one", mine)
	}
	return batch, mine[0], group
}

// TestSQLBatchWrites: a row's outcome is written in a savepoint; an outcome
// the starter never decides, a row that is no longer due and an attempt
// counted on a row that is gone are refused with the row named, a counted
// attempt that keeps the row due writes nothing else, and a notification
// that fails loses only itself. After the batch ended, a commit fails with
// its own context; on an ended request the savepoints are not even begun.
func TestSQLBatchWrites(t *testing.T) {
	e := newEnv(t)
	batch, f, group := dueBatch(t, e)
	now := time.Now().Truncate(time.Microsecond)
	gone := chain.FollowUp{ID: newID(), OrgID: e.org}

	for _, tc := range []struct {
		name    string
		f       chain.FollowUp
		o       chain.Outcome
		wantMsg string
	}{
		{"not a starter state", f, chain.Outcome{State: "pending", At: now}, `follow-up outcome "pending" is not a starter state`},
		{"no longer due", gone, chain.Outcome{State: chain.StateSkipped, Reason: "x", At: now}, fmt.Sprintf("follow-up %s is no longer due", gone.ID)},
		{"attempt on a gone row", gone, chain.Outcome{State: chain.StateSkipped, Reason: "x", At: now, CountAttempt: true}, "count follow-up attempt: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := batch.Write(ctx, tc.f, tc.o, nil)
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("Write = %v, want prefix %q", err, tc.wantMsg)
			}
		})
	}

	// The batch is still usable: a counted attempt keeps the row due.
	if err := batch.Write(ctx, f, chain.Outcome{State: chain.StateDue, Reason: "queue down", At: now, NextAttemptAt: now.Add(time.Minute), CountAttempt: true}, nil); err != nil {
		t.Fatalf("counting an attempt: %v", err)
	}
	// A failing notification keeps the outcome.
	notified := false
	if err := batch.Write(ctx, f, chain.Outcome{State: chain.StateSkipped, Reason: "skipped by test", At: now},
		func(context.Context, pgx.Tx) error { notified = true; return errors.New("outbox full") }); err != nil {
		t.Fatalf("skip with a failing notification: %v", err)
	}
	if !notified {
		t.Fatal("the notification hook did not run")
	}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	if err := batch.Write(ended, f, chain.Outcome{State: chain.StateSkipped, At: now}, nil); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "begin follow-up savepoint: ") {
		t.Fatalf("Write on an ended request = %v", err)
	}
	if _, err := batch.TryLockTemplate(ended, e.org, newID()); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "begin template lock savepoint: ") {
		t.Fatalf("TryLockTemplate on an ended request = %v", err)
	}

	if err := batch.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	got := e.rows(group)[0]
	if got.State != chain.StateSkipped || got.Reason != "skipped by test" || got.Attempts != 1 {
		t.Fatalf("row after the batch = %s %q, %d attempts; want skipped by test after one counted attempt", got.State, got.Reason, got.Attempts)
	}
	if err := batch.Commit(ctx); err == nil || !strings.HasPrefix(err.Error(), "commit follow-up batch: ") {
		t.Fatalf("a second commit = %v, want the commit named", err)
	}
	if _, err := e.store.LockDue(ended, now, 10); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "begin follow-up batch: ") {
		t.Fatalf("LockDue on an ended request = %v", err)
	}
}

// TestSinkDefaultsAndFailure: a sink without a clock resolves on the wall
// clock, and a resolve that fails names the run group.
func TestSinkDefaultsAndFailure(t *testing.T) {
	e := newEnv(t)
	b := e.template("b")
	a := e.template("a", b)
	group, h1 := newID(), newID()
	e.plan(group, a, nil)
	e.job(group, "succeeded", []uuid.UUID{h1}, map[string][]uuid.UUID{"ok_hosts": {h1}})
	sink := chain.NewSink(e.store, nil, nil)

	ended, cancel := context.WithCancel(e.scoped)
	cancel()
	err := sink.RunGroupFinished(ended, jobs.RunGroupResult{OrgID: e.org, GroupID: group, Status: jobs.StatusSucceeded})
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "resolve follow-ups of run group "+group.String()+": ") {
		t.Fatalf("resolve on an ended request = %v", err)
	}

	before := time.Now()
	if err := sink.RunGroupFinished(e.scoped, jobs.RunGroupResult{OrgID: e.org, GroupID: group, Status: jobs.StatusSucceeded}); err != nil {
		t.Fatal(err)
	}
	r := e.rows(group)[0]
	if r.State != chain.StateDue || r.NextAttemptAt == nil || r.NextAttemptAt.Before(before.Add(-time.Second)) || r.NextAttemptAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("row = %+v, want due now on the wall clock", r)
	}
}
