package jobs_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/jobs"
)

// flakyRenderer fails its first fails snapshots with err (every one when
// fails < 0), then renders the empty inventory. cancel, when set, is
// called before the failure: the caller hangs up during the build.
type flakyRenderer struct {
	fails  int64
	err    error
	cancel context.CancelFunc
	calls  atomic.Int64
}

func (r *flakyRenderer) Snapshot(ctx context.Context, org uuid.UUID, scope render.Scope) (render.Inventory, error) {
	n := r.calls.Add(1)
	if r.fails < 0 || n <= r.fails {
		if r.cancel != nil {
			r.cancel()
			return render.Inventory{}, fmt.Errorf("read hosts: %w", ctx.Err())
		}
		return render.Inventory{}, r.err
	}
	return emptySources{}.Snapshot(ctx, org, scope)
}

// errStoreFailure is a database failure as a port reports it: wrapped.
var errStoreFailure = fmt.Errorf("read hosts: %w", &pgconn.PgError{Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command"})

// claimRequeueFixture is one organization with a zone and a queue whose
// renderer is r.
type claimRequeueFixture struct {
	d     *db.DB
	org   uuid.UUID
	zone  uuid.UUID
	queue *jobs.SQLQueue
	store *jobs.SQLStore
}

func newClaimRequeueFixture(t *testing.T, d *db.DB, slug string, r jobs.SnapshotSource) claimRequeueFixture {
	t.Helper()
	org := seedOrg(t, gen.New(d.Pool()), slug)
	queue := jobs.NewSQLQueue(d, fakeSealer{}, r, emptySources{}, emptySources{}, emptySources{}, time.Now, rand.Reader)
	queue.SetKeyPins(emptyPins{})
	return claimRequeueFixture{d: d, org: org, zone: seedZone(t, d, org), queue: queue, store: jobs.NewSQLStore(d)}
}

// enqueue stores one queued job of kind with payload.
func (f claimRequeueFixture) enqueue(t *testing.T, kind jobs.Kind, payload json.RawMessage) jobs.Job {
	t.Helper()
	j := newJob(f.org, f.zone, kind, jobs.StatusQueued)
	if err := f.store.CreateJob(db.WithOrgScope(ctx, f.org), j, payload); err != nil {
		t.Fatal(err)
	}
	return j
}

// claimRow is what a claim leaves on the job row.
type claimRow struct {
	status                    string
	workerNull, claimedNull   bool
	startedNull, stopsNull    bool
	attempts                  int
	errText, payload          string
	finishedNull, payloadNull bool
}

func (f claimRequeueFixture) row(t *testing.T, id uuid.UUID) claimRow {
	t.Helper()
	var r claimRow
	var payload *string
	if err := f.d.Pool().QueryRow(context.Background(), `SELECT status, worker_id IS NULL, claimed_at IS NULL, started_at IS NULL,
		cancel_stops_play IS NULL, attempts, COALESCE(error, ''), payload::text, finished_at IS NULL FROM jobs WHERE id = $1`, id).Scan(
		&r.status, &r.workerNull, &r.claimedNull, &r.startedNull, &r.stopsNull, &r.attempts, &r.errText, &payload, &r.finishedNull); err != nil {
		t.Fatal(err)
	}
	r.payloadNull = payload == nil
	if payload != nil {
		r.payload = *payload
	}
	return r
}

func (f claimRequeueFixture) claim(t *testing.T, c context.Context) (*jobs.Claim, error) {
	t.Helper()
	return f.queue.Claim(c, f.org, []uuid.UUID{f.zone}, "v1")
}

// TestClaimRequeuesAJobWhoseBuildMetAStoreFailure: a database failure while
// the claimed job's payload is built sends the job back to the queue as it
// was before the claim — no worker, no claim or start time, its payload
// and error untouched — with the claim counted; the claim answers empty,
// and the next claim builds and ships it.
func TestClaimRequeuesAJobWhoseBuildMetAStoreFailure(t *testing.T) {
	r := &flakyRenderer{fails: 1, err: errStoreFailure}
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-requeue", r)
	j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
	before := f.row(t, j.ID)

	c, err := f.claim(t, ctx)
	if err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	got := f.row(t, j.ID)
	want := before
	want.attempts = 1
	if got != want {
		t.Fatalf("requeued row = %+v, want %+v", got, want)
	}

	c, err = f.claim(t, ctx)
	if err != nil || c == nil || c.Job.GetId() != j.ID.String() {
		t.Fatalf("second Claim = %v, %v; want job %s", c, err, j.ID)
	}
	if got := f.row(t, j.ID); got.status != "running" || got.attempts != 2 {
		t.Fatalf("re-claimed row = %+v, want running on attempt 2", got)
	}
	if err := f.queue.Finish(ctx, j.ID, jobs.StatusSucceeded, map[string]any{}, ""); err != nil {
		t.Fatal(err)
	}
}

// TestClaimFailsAJobWhoseBuildKeepsMeetingAStoreFailure: the requeue is
// bounded by the attempt limit: the claim that uses the last attempt fails
// the job through the terminal transition (finished, payload wiped) with a
// message that says why it gave up and what the last failure was.
func TestClaimFailsAJobWhoseBuildKeepsMeetingAStoreFailure(t *testing.T) {
	r := &flakyRenderer{fails: -1, err: errStoreFailure}
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-exhausted", r)
	f.queue.SetMaxAttempts(2)
	j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))

	for i := 1; i <= 2; i++ {
		if c, err := f.claim(t, ctx); err != nil || c != nil {
			t.Fatalf("Claim %d = %v, %v; want an empty answer", i, c, err)
		}
	}
	got := f.row(t, j.ID)
	if got.status != "error" || got.attempts != 2 || got.finishedNull || !got.payloadNull {
		t.Fatalf("exhausted row = %+v, want error after 2 attempts, finished, payload wiped", got)
	}
	for _, part := range []string{"2 claims", "database", "terminating connection due to administrator command"} {
		if !strings.Contains(got.errText, part) {
			t.Fatalf("error %q does not say %q", got.errText, part)
		}
	}
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim after the job failed = %v, %v; want an empty queue", c, err)
	}
	if n := r.calls.Load(); n != 2 {
		t.Fatalf("rendered %d times, want 2", n)
	}
}

// TestClaimStillFailsAnUnbuildableJobAtOnce: a build error that is not a
// database failure fails the job on its first claim, as before.
func TestClaimStillFailsAnUnbuildableJobAtOnce(t *testing.T) {
	r := &flakyRenderer{fails: -1, err: errors.New("the inventory is broken")}
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-unbuildable", r)
	j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	got := f.row(t, j.ID)
	if got.status != "error" || got.attempts != 1 || !strings.Contains(got.errText, "the inventory is broken") {
		t.Fatalf("unbuildable row = %+v, want error on attempt 1 naming the cause", got)
	}
}

// TestClaimRequeuesWhenTheCallerHangsUpDuringTheBuild: a worker whose claim
// call ends while the payload is built never gets it; the job goes back to
// the queue at once instead of waiting for the reaper, though the call's
// context is gone.
func TestClaimRequeuesWhenTheCallerHangsUpDuringTheBuild(t *testing.T) {
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	r := &flakyRenderer{fails: 1, cancel: cancel}
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-hangup", r)
	j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
	if c, err := f.claim(t, call); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	if got := f.row(t, j.ID); got.status != "queued" || !got.claimedNull || got.attempts != 1 {
		t.Fatalf("row = %+v, want queued after 1 attempt", got)
	}
}

// TestClaimGuardStoreFailureRequeues: a run whose claim guard could not
// read its run request because of the database goes back to the queue
// instead of failing as refused.
func TestClaimGuardStoreFailureRequeues(t *testing.T) {
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-guard-requeue", emptySources{})
	guard := &refuseGuard{reason: fmt.Errorf("look up the run request: %w", context.DeadlineExceeded)}
	f.queue.SetClaimGuard(guard)
	j := f.enqueue(t, jobs.KindRun, nil)
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	if got := f.row(t, j.ID); got.status != "queued" || got.attempts != 1 || got.errText != "" || guard.calls != 1 {
		t.Fatalf("row = %+v after %d guard calls, want queued after 1 attempt without an error", got, guard.calls)
	}
}

// TestClaimRequeueLeavesAJobThatMovedOn: a requeue applies only to the
// claim that failed; a job a cancel (or another claim) moved while its
// payload was built is left as it is, and the claim answers empty.
func TestClaimRequeueLeavesAJobThatMovedOn(t *testing.T) {
	var f claimRequeueFixture
	var id uuid.UUID
	r := &movingRenderer{move: func() {
		if _, err := f.d.Pool().Exec(context.Background(), `UPDATE jobs SET status = 'cancelling' WHERE id = $1`, id); err != nil {
			t.Error(err)
		}
	}}
	f = newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-requeue-moved", r)
	id = f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`)).ID
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	if got := f.row(t, id); got.status != "cancelling" || got.claimedNull || got.attempts != 1 {
		t.Fatalf("row = %+v, want it left cancelling", got)
	}
}

// movingRenderer runs move and then fails with a store failure.
type movingRenderer struct{ move func() }

func (r *movingRenderer) Snapshot(context.Context, uuid.UUID, render.Scope) (render.Inventory, error) {
	r.move()
	return render.Inventory{}, errStoreFailure
}

// TestSyncClaimSurvivesADatabaseFailureAtEveryStep fails each statement of
// a sync_repo claim in turn (testdb.QueryFailer.Sweep), among them the
// record of what the sync fetches: the job never ends in error. A failed
// claim answers the failure and leaves the job for the queue or the reaper;
// a claim that answered empty requeued it, and the next claim ships it.
func TestSyncClaimSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n, requeued := 0, 0
	var f claimRequeueFixture
	var job jobs.Job
	errEmpty := errors.New("the claim answered empty")
	steps := failer.Sweep(t, func() func() error {
		n++
		f = newClaimRequeueFixture(t, d, "jobs-sync-claim-sweep-"+strconv.Itoa(n), emptySources{})
		repoID := uuid.Must(uuid.NewV7())
		f.queue.SetRepoSource(fixedRepo{jobs.RepoRef{ID: repoID, URL: "https://git.example.com/acme/infra.git", Branch: "main"}})
		job = f.enqueue(t, jobs.KindSyncRepo, json.RawMessage(`{"repo_id":"`+repoID.String()+`"}`))
		return func() error {
			c, err := f.claim(t, ctx)
			if err == nil && c == nil {
				return errEmpty
			}
			return err
		}
	}, func(step int, err error) {
		got := f.row(t, job.ID)
		switch {
		case errors.Is(err, errEmpty): // the claim requeued the job
			requeued++
			if got.status != "queued" || !got.claimedNull || got.attempts != 1 || got.errText != "" {
				t.Errorf("step %d (%.80s) answered empty and left %+v, want it requeued", step, failer.FailedSQL(), got)
			}
			if c, err := f.claim(t, ctx); err != nil || c == nil {
				t.Errorf("step %d: the claim after the requeue = %v, %v", step, c, err)
			}
		case err != nil:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("step %d (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
			}
			if got.status != "queued" && got.status != "running" {
				t.Errorf("step %d (%.80s) failed the claim and left the job %s", step, failer.FailedSQL(), got.status)
			}
		}
	})
	if steps < 3 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	if requeued == 0 {
		t.Fatal("no step requeued the job; the sweep never failed a statement after the claim committed")
	}
}
