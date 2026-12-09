package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestClaimFailureLeavesAJobThatMovedOn: a claim's own failure is bound to
// its attempt (backlog 2.164). When the claiming worker loses the job
// while its guard or its payload build runs — a revocation or the reaper
// requeues it and another worker claims it, its next attempt — a late
// failure of the first claim must not end the other worker's live run:
// an unbuildable payload, a claim that used its last attempt, a guard's
// refusal and a withdrawn approval all leave the job as the other claim
// has it, and the claim answers empty.
func TestClaimFailureLeavesAJobThatMovedOn(t *testing.T) {
	d := testdb.Open(t)
	for name, tc := range map[string]struct {
		kind        jobs.Kind
		buildErr    error // the payload build's failure, nil: none
		guardReason error // the guard's refusal, nil: no guard
		maxAttempts int
	}{
		"an unbuildable payload":  {kind: jobs.KindAdhoc, buildErr: errors.New("the inventory is broken")},
		"the last attempt":        {kind: jobs.KindAdhoc, buildErr: errStoreFailure, maxAttempts: 1},
		"a guard refusal":         {kind: jobs.KindRun, guardReason: errors.New("the run picture changed after the approval")},
		"a withdrawn approval":    {kind: jobs.KindRun, guardReason: jobs.ErrApprovalWithdrawn},
		"an unsettled withdrawal": {kind: jobs.KindRun, guardReason: jobs.ErrApprovalWithdrawn, maxAttempts: -1},
	} {
		t.Run(name, func(t *testing.T) {
			var f claimRequeueFixture
			var id, other uuid.UUID
			moved := false
			move := func() {
				if moved {
					return
				}
				moved = true
				if _, err := f.d.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'running', attempts = attempts + 1,
					worker_id = $2, claimed_at = now(), started_at = now() WHERE id = $1`, id, other); err != nil {
					t.Error(err)
				}
			}
			var r jobs.SnapshotSource = emptySources{}
			if tc.buildErr != nil {
				r = &movingFailRenderer{move: move, err: tc.buildErr}
			}
			f = newClaimRequeueFixture(t, d, "jobs-claim-moved-on-"+strings.ReplaceAll(name, " ", "-"), r)
			if tc.maxAttempts > 0 {
				f.queue.SetMaxAttempts(tc.maxAttempts)
			}
			if tc.guardReason != nil {
				// maxAttempts -1: the approval comes back between the
				// guard's rounds (ConfirmWithdrawn says no), so the guard
				// gives up as unsettled.
				f.queue.SetClaimGuard(&movingGuard{move: move, reason: tc.guardReason, confirm: tc.maxAttempts >= 0})
			}
			other = seedWorker(t, f)
			id = f.enqueue(t, tc.kind, json.RawMessage(`{"module":"shell","args":"uptime"}`)).ID

			if c, err := f.claim(t, ctx); err != nil || c != nil {
				t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
			}
			if !moved {
				t.Fatal("the scenario never moved the job")
			}
			got := f.row(t, id)
			if got.status != "running" || got.attempts != 2 || got.workerNull || got.errText != "" || !got.finishedNull || got.payloadNull {
				t.Fatalf("row = %+v, want the other worker's live run on attempt 2, untouched", got)
			}
			var owner uuid.UUID
			if err := d.Pool().QueryRow(ctx, `SELECT worker_id FROM jobs WHERE id = $1`, id).Scan(&owner); err != nil || owner != other {
				t.Fatalf("worker = %s, %v; want %s", owner, err, other)
			}
		})
	}
}

// seedWorker adds a second worker to f's zone and returns its id.
func seedWorker(t *testing.T, f claimRequeueFixture) uuid.UUID {
	t.Helper()
	worker := uuid.Must(uuid.NewV7())
	if _, err := f.d.Pool().Exec(ctx, `INSERT INTO workers (id, org_id, zone_id, name, cert_serial) VALUES ($1, $2, $3, 'w2', $4)`,
		worker, f.org, f.zone, "serial-"+worker.String()); err != nil {
		t.Fatal(err)
	}
	return worker
}

// movingFailRenderer runs move and then fails with err.
type movingFailRenderer struct {
	move func()
	err  error
}

func (r *movingFailRenderer) Snapshot(context.Context, uuid.UUID, render.Scope) (render.Inventory, error) {
	r.move()
	return render.Inventory{}, r.err
}

// movingGuard runs move and then refuses with reason; ConfirmWithdrawn
// answers confirm.
type movingGuard struct {
	move    func()
	reason  error
	confirm bool
}

func (g *movingGuard) CheckRunClaim(context.Context, uuid.UUID, uuid.UUID, jobs.ApprovedRun) error {
	g.move()
	return g.reason
}

func (g *movingGuard) ConfirmWithdrawn(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return g.confirm, nil
}

// TestSyncRecordIsBoundToItsAttempt: the record of what a sync's claim
// sends the worker to fetch (recordSyncedRef) is written only while the
// job is still on that claim's attempt (2.164 fix round 1). A claim that
// lost its job while it was being built — another claim took it and
// recorded its own ref — must not overwrite the other claim's record, or
// that sync's finish would store its sources against a ref it did not
// fetch.
func TestSyncRecordIsBoundToItsAttempt(t *testing.T) {
	var f claimRequeueFixture
	var id, other uuid.UUID
	repoID := uuid.Must(uuid.NewV7())
	repo := &movingRepo{ref: jobs.RepoRef{ID: repoID, URL: "https://git.example.com/acme/infra.git", Branch: "main"}, move: func() {
		if _, err := f.d.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'running', attempts = attempts + 1,
			worker_id = $2, claimed_at = now(), started_at = now(),
			payload = jsonb_set(payload, '{synced_ref}', to_jsonb('the other claim'::text)) WHERE id = $1`, id, other); err != nil {
			t.Error(err)
		}
	}}
	f = newClaimRequeueFixture(t, testdb.Open(t), "jobs-sync-record-moved-on", emptySources{})
	f.queue.SetRepoSource(repo)
	other = seedWorker(t, f)
	id = f.enqueue(t, jobs.KindSyncRepo, json.RawMessage(`{"repo_id":"`+repoID.String()+`"}`)).ID

	if _, err := f.claim(t, ctx); err != nil {
		t.Fatalf("Claim = %v", err)
	}
	var ref string
	if err := f.d.Pool().QueryRow(ctx, `SELECT COALESCE(payload->>'synced_ref', '') FROM jobs WHERE id = $1`, id).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if ref != "the other claim" {
		t.Fatalf("synced_ref = %q, want the other claim's record kept", ref)
	}
}

// movingRepo runs move once, then resolves to ref.
type movingRepo struct {
	ref   jobs.RepoRef
	move  func()
	moved bool
}

func (r *movingRepo) Get(context.Context, uuid.UUID, uuid.UUID) (jobs.RepoRef, error) {
	if !r.moved {
		r.moved = true
		r.move()
	}
	return r.ref, nil
}
