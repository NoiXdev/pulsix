package jobs_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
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
// called before the failure (err, or else the ended call's own error): the
// caller hangs up during the build.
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
			if r.err != nil {
				return render.Inventory{}, r.err
			}
			return render.Inventory{}, fmt.Errorf("read hosts: %w", ctx.Err())
		}
		return render.Inventory{}, r.err
	}
	return emptySources{}.Snapshot(ctx, org, scope)
}

// errStoreFailure is a database failure as a port reports it: wrapped.
var errStoreFailure = fmt.Errorf("read hosts: %w", &pgconn.PgError{Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command"})

// offsetClock is the manager's clock in the claim tests: the wall clock
// moved by an offset the test sets and advances, so a requeue's backoff
// (backlog 2.164) passes without waiting and the manager's time can differ
// from the database's.
type offsetClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *offsetClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *offsetClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// claimRequeueFixture is one organization with a zone and a queue whose
// renderer is r, on the manager clock clock.
type claimRequeueFixture struct {
	d     *db.DB
	org   uuid.UUID
	zone  uuid.UUID
	queue *jobs.SQLQueue
	store *jobs.SQLStore
	clock *offsetClock
}

func newClaimRequeueFixture(t *testing.T, d *db.DB, slug string, r jobs.SnapshotSource) claimRequeueFixture {
	t.Helper()
	org := seedOrg(t, gen.New(d.Pool()), slug)
	clock := &offsetClock{}
	queue := jobs.NewSQLQueue(d, fakeSealer{}, r, emptySources{}, emptySources{}, emptySources{}, clock.Now, rand.Reader)
	queue.SetKeyPins(emptyPins{})
	return claimRequeueFixture{d: d, org: org, zone: seedZone(t, d, org), queue: queue, store: jobs.NewSQLStore(d), clock: clock}
}

// notBefore is the job's requeue backoff (jobs.not_before); ok is false
// for none.
func (f claimRequeueFixture) notBefore(t *testing.T, id uuid.UUID) (at time.Time, ok bool) {
	t.Helper()
	var v *time.Time
	if err := f.d.Pool().QueryRow(context.Background(), `SELECT not_before FROM jobs WHERE id = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v == nil {
		return time.Time{}, false
	}
	return *v, true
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

	f.clock.advance(jobs.RequeueDelay(1))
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

// TestClaimRequeueWaitsOutItsBackoff: a job requeued after a database
// failure at claim is not claimed again before its backoff has passed on
// the manager's clock — 30 s after the first failed claim, 60 s after the
// second (backlog 2.164) — and the claim that takes it clears the backoff.
// The manager's clock runs an hour behind or ahead of the database's: the
// database's own clock would let the job through at once (behind) or hold
// it for an hour (ahead).
func TestClaimRequeueWaitsOutItsBackoff(t *testing.T) {
	d := testdb.Open(t)
	for name, skew := range map[string]time.Duration{"behind": -time.Hour, "ahead": time.Hour} {
		t.Run("the manager clock "+name, func(t *testing.T) {
			r := &flakyRenderer{fails: 2, err: errStoreFailure}
			f := newClaimRequeueFixture(t, d, "jobs-claim-backoff-"+name, r)
			f.clock.advance(skew)
			j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))

			for attempt, delay := range []time.Duration{30 * time.Second, time.Minute} {
				attempt++
				before := f.clock.Now()
				if c, err := f.claim(t, ctx); err != nil || c != nil {
					t.Fatalf("claim %d = %v, %v; want an empty answer", attempt, c, err)
				}
				after := f.clock.Now()
				at, ok := f.notBefore(t, j.ID)
				if !ok || at.Before(before.Add(delay).Add(-time.Millisecond)) || at.After(after.Add(delay).Add(time.Millisecond)) {
					t.Fatalf("after claim %d not_before = %v (set %v), want %s after the claim's %v", attempt, at, ok, delay, before)
				}
				// Short of the backoff: the job is not claimed, not even
				// counted as an attempt.
				f.clock.advance(delay - 5*time.Second)
				if c, err := f.claim(t, ctx); err != nil || c != nil {
					t.Fatalf("a claim %s into the %s backoff = %v, %v; want an empty queue", delay-5*time.Second, delay, c, err)
				}
				if got := f.row(t, j.ID); got.status != "queued" || got.attempts != attempt {
					t.Fatalf("row during the backoff = %+v, want queued after %d attempts", got, attempt)
				}
				f.clock.advance(5 * time.Second)
			}
			c, err := f.claim(t, ctx)
			if err != nil || c == nil || c.Job.GetId() != j.ID.String() {
				t.Fatalf("the claim after the backoff = %v, %v; want job %s", c, err, j.ID)
			}
			if _, ok := f.notBefore(t, j.ID); ok {
				t.Fatal("the claim kept the backoff on the claimed job")
			}
			if got := f.row(t, j.ID); got.status != "running" || got.attempts != 3 {
				t.Fatalf("claimed row = %+v, want running on attempt 3", got)
			}
			if n := r.calls.Load(); n != 3 {
				t.Fatalf("rendered %d times, want 3", n)
			}
		})
	}
}

// TestClaimPassesOverABackedOffJob: a job waiting out its backoff does not
// hold up the queue behind it — the claim takes the next claimable job.
func TestClaimPassesOverABackedOffJob(t *testing.T) {
	r := &flakyRenderer{fails: 1, err: errStoreFailure}
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-backoff-next", r)
	first := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	second := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
	c, err := f.claim(t, ctx)
	if err != nil || c == nil || c.Job.GetId() != second.ID.String() {
		t.Fatalf("Claim = %v, %v; want the job behind the backed-off %s", c, err, first.ID)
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
		f.clock.advance(jobs.RequeueDelay(i))
	}
	got := f.row(t, j.ID)
	if got.status != "error" || got.attempts != 2 || got.finishedNull || !got.payloadNull {
		t.Fatalf("exhausted row = %+v, want error after 2 attempts, finished, payload wiped", got)
	}
	for _, part := range []string{"claimed 2 times without completing", "the database failed", "giving up", "terminating connection due to administrator command"} {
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

// claimCallEnded is the text of the answer of a claim whose call ended
// before it was settled: the claim checked the call and wrote nothing, not
// merely failed a write on the ended context.
const claimCallEnded = "the claim's call ended before the claim was settled; the reaper takes the job back"

// TestClaimLeavesAJobToTheReaperWhenTheCallerHangsUp: a claim whose call
// ended while the payload was built writes nothing more, whatever the
// build's error: the ended call is no database failure, and nothing that
// ends a claim may outlive the call that made it (a stack shutting down
// cancels it, backlog 2.160's e2e deadlock). The job stays claimed, its
// payload never left the manager, and the reaper requeues it once the
// claim is stale, as it does for any worker that went away.
func TestClaimLeavesAJobToTheReaperWhenTheCallerHangsUp(t *testing.T) {
	d := testdb.Open(t)
	for name, cause := range map[string]error{
		"the build met the ended call": nil,
		"the build failed on its own":  errors.New("the inventory is broken"),
	} {
		t.Run(name, func(t *testing.T) {
			call, cancel := context.WithCancel(ctx)
			defer cancel()
			r := &flakyRenderer{fails: 1, cancel: cancel, err: cause}
			f := newClaimRequeueFixture(t, d, "jobs-claim-hangup-"+strings.ReplaceAll(name, " ", "-"), r)
			j := f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`))
			c, err := f.claim(t, call)
			if c != nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), claimCallEnded) {
				t.Fatalf("Claim = %v, %v; want the ended call, settled by nothing", c, err)
			}
			if got := f.row(t, j.ID); got.status != "running" || got.claimedNull || got.attempts != 1 || got.errText != "" {
				t.Fatalf("row = %+v, want it left claimed on attempt 1 for the reaper", got)
			}
		})
	}
}

// TestClaimGuardStoreFailureRequeues: a run whose claim guard could not
// read its run request because of the database goes back to the queue
// instead of failing as refused.
func TestClaimGuardStoreFailureRequeues(t *testing.T) {
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-guard-requeue", emptySources{})
	guard := &refuseGuard{reason: fmt.Errorf("look up the run request: %w", context.DeadlineExceeded)}
	f.queue.SetClaimGuard(guard)
	tokens := &revokeCounter{}
	f.queue.SetEnrollment(tokens, nil)
	j := f.enqueue(t, jobs.KindRun, nil)
	if c, err := f.claim(t, ctx); err != nil || c != nil {
		t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
	}
	if got := f.row(t, j.ID); got.status != "queued" || got.attempts != 1 || got.errText != "" || guard.calls != 1 {
		t.Fatalf("row = %+v after %d guard calls, want queued after 1 attempt without an error", got, guard.calls)
	}
	// The requeue revokes the run's unused enrollment tokens with it, as
	// the reaper's requeue does: the next claim mints its own.
	if got := tokens.revoked(); len(got) != 1 || got[0] != j.ID {
		t.Fatalf("revoked the tokens of %v, want once for %s", got, j.ID)
	}
}

// revokeCounter is an EnrollmentTokens that mints nothing and records
// whose tokens were revoked.
type revokeCounter struct {
	mu   sync.Mutex
	jobs []uuid.UUID
}

func (r *revokeCounter) MintJobTokens(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, []jobs.EnrollTarget, time.Time) ([]jobs.EnrollToken, error) {
	return nil, errors.New("not minting")
}

func (r *revokeCounter) RevokeJobTokens(_ context.Context, _, jobID uuid.UUID) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jobs = append(r.jobs, jobID)
	return 0, nil
}

func (r *revokeCounter) revoked() []uuid.UUID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.jobs)
}

// TestClaimGuardRefusalAfterTheCallerHungUpIsLeftToTheReaper: a guard
// that refuses a run as the worker's claim call ends writes nothing; the
// run stays claimed for the reaper, like any claim whose call ended.
func TestClaimGuardRefusalAfterTheCallerHungUpIsLeftToTheReaper(t *testing.T) {
	f := newClaimRequeueFixture(t, testdb.Open(t), "jobs-claim-guard-hangup", emptySources{})
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	f.queue.SetClaimGuard(&cancellingGuard{cancel: cancel, reason: errors.New("the run's request is not approved")})
	j := f.enqueue(t, jobs.KindRun, nil)
	c, err := f.claim(t, call)
	if c != nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), claimCallEnded) {
		t.Fatalf("Claim = %v, %v; want the ended call, settled by nothing", c, err)
	}
	if got := f.row(t, j.ID); got.status != "running" || got.attempts != 1 || got.errText != "" {
		t.Fatalf("row = %+v, want it left claimed for the reaper", got)
	}
}

// cancellingGuard ends the claim call, then refuses with reason.
type cancellingGuard struct {
	cancel context.CancelFunc
	reason error
}

func (g *cancellingGuard) CheckRunClaim(context.Context, uuid.UUID, uuid.UUID, jobs.ApprovedRun) error {
	g.cancel()
	return g.reason
}

func (g *cancellingGuard) ConfirmWithdrawn(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return true, nil
}

// TestClaimRequeueLeavesAJobThatMovedOn: a requeue applies only to the
// claim that failed. A job moved while its payload was built — cancelled,
// or taken back by the reaper or a revocation and claimed by another
// worker (its next attempt) — is left as it is, and the claim answers
// empty: the late requeue must never take a live run from the worker that
// now runs it.
func TestClaimRequeueLeavesAJobThatMovedOn(t *testing.T) {
	d := testdb.Open(t)
	for name, tc := range map[string]struct {
		move     string
		status   string
		attempts int
		other    bool
	}{
		"cancelled": {`UPDATE jobs SET status = 'cancelling' WHERE id = $1 AND $2::uuid IS NOT NULL`, "cancelling", 1, false},
		"re-claimed by another worker": {`UPDATE jobs SET status = 'running', attempts = attempts + 1, worker_id = $2,
			claimed_at = now(), started_at = now() WHERE id = $1`, "running", 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			var f claimRequeueFixture
			var id, worker uuid.UUID
			r := &movingRenderer{move: func() {
				if _, err := f.d.Pool().Exec(context.Background(), tc.move, id, worker); err != nil {
					t.Error(err)
				}
			}}
			f = newClaimRequeueFixture(t, d, "jobs-claim-requeue-moved-"+strings.ReplaceAll(name, " ", "-"), r)
			worker = uuid.Must(uuid.NewV7())
			if _, err := d.Pool().Exec(ctx, `INSERT INTO workers (id, org_id, zone_id, name, cert_serial) VALUES ($1, $2, $3, 'w2', $4)`,
				worker, f.org, f.zone, "serial-"+worker.String()); err != nil {
				t.Fatal(err)
			}
			id = f.enqueue(t, jobs.KindAdhoc, json.RawMessage(`{"module":"shell","args":"uptime"}`)).ID
			if c, err := f.claim(t, ctx); err != nil || c != nil {
				t.Fatalf("Claim = %v, %v; want an empty answer", c, err)
			}
			got := f.row(t, id)
			if got.status != tc.status || got.claimedNull || got.attempts != tc.attempts || got.workerNull == tc.other {
				t.Fatalf("row = %+v, want it left %s on attempt %d (another worker's: %v)", got, tc.status, tc.attempts, tc.other)
			}
			if tc.other {
				var owner uuid.UUID
				if err := d.Pool().QueryRow(ctx, `SELECT worker_id FROM jobs WHERE id = $1`, id).Scan(&owner); err != nil || owner != worker {
					t.Fatalf("worker = %s, %v; want %s", owner, err, worker)
				}
			}
		})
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
			f.clock.advance(jobs.RequeueDelay(1))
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
