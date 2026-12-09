// The end of a claim that could not be completed after its commit (backlog
// 2.160): the claim guard or the payload build failed. A database failure
// gives the job back to the queue while it has attempts left; anything
// else — a payload that cannot be built — fails it at once.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// errClaimCallEnded marks a claim whose call ended (the worker hung up, or
// the manager is shutting down) before it could be settled: nothing more is
// written, and the reaper requeues the job once its claim is stale.
var errClaimCallEnded = errors.New("the claim's call ended before the claim was settled; the reaper takes the job back")

// callEnded is the answer for a claim whose call ctx ended: the job is left
// claimed and nothing is written, so no write that ends a claim outlives
// the call that made it.
func callEnded(ctx context.Context, job Job, step string, cause error) error {
	return fmt.Errorf("job %s (%s: %v): %w: %w", job.ID, step, cause, errClaimCallEnded, ctx.Err())
}

// The backoff of a requeue after a database failure at claim (backlog
// 2.164): the requeued job is claimable again only once requeueDelay has
// passed on the manager's clock. It doubles from firstRequeueDelay with
// each claim that met a failure and stops at maxRequeueDelay: 30 s, 1 min,
// 2 min, 4 min, then 5 min. With the default three attempts a job waits
// 30 s and then 60 s, so a database outage of about a minute and a half
// after the first failed claim still ends with the job built.
const (
	firstRequeueDelay = 30 * time.Second
	maxRequeueDelay   = 5 * time.Minute
)

// requeueDelay is the backoff after the claim on attempt (1 for the
// first claim) met a database failure.
func requeueDelay(attempt int) time.Duration {
	delay := firstRequeueDelay
	for i := 1; i < attempt && delay < maxRequeueDelay; i++ {
		delay *= 2
	}
	return min(delay, maxRequeueDelay)
}

// SetMaxAttempts sets how often a job may be claimed (PULSIX_JOB_MAX_ATTEMPTS,
// the limit the reaper and the revocation requeue use): a claim whose build
// meets a database failure on the last attempt fails the job instead of
// requeuing it. n <= 0 keeps DefaultMaxAttempts.
func (q *SQLQueue) SetMaxAttempts(n int) { q.maxAttempts = n }

// attemptLimit is the configured attempt limit, DefaultMaxAttempts unset.
func (q *SQLQueue) attemptLimit() int {
	if q.maxAttempts <= 0 {
		return DefaultMaxAttempts
	}
	return q.maxAttempts
}

// settleUnbuilt ends a committed claim of job whose step ("guard",
// "payload", "record") failed with cause, and returns an error only when
// that could not be written — the job then stays claimed for the reaper.
//
// A claim whose call already ended writes nothing (callEnded): the ended
// call is no database failure, its cause may be the ending itself, and a
// write after it could outlive a manager's shutdown. The job stays claimed,
// its payload never left the manager, and the reaper requeues it.
//
// Otherwise a database failure (isStoreFailure) requeues the job while it
// has attempts left, keeping its sealed payload and running no sink: it is
// not a terminal transition, and a claim builds it again once its backoff
// (requeueDelay, backlog 2.164) has passed. On the
// last attempt it fails the job, saying it gave up. Any other cause fails
// the job at once with the cause (failJob).
func (q *SQLQueue) settleUnbuilt(ctx context.Context, job Job, step string, cause error) error {
	if ctx.Err() != nil {
		return callEnded(ctx, job, step, cause)
	}
	if !isStoreFailure(cause) {
		if err := q.failJob(ctx, job, cause); err != nil {
			return fmt.Errorf("fail unbuildable job %s (%s: %v): %w", job.ID, step, cause, err)
		}
		return nil
	}
	if limit := q.attemptLimit(); job.Attempts >= limit {
		exhausted := fmt.Errorf("the job was claimed %s without completing, and its last claim could not be prepared because the database failed; giving up (%w)", claimedTimes(job.Attempts), cause)
		if err := q.failJob(ctx, job, exhausted); err != nil {
			return fmt.Errorf("fail exhausted job %s (%s: %v): %w", job.ID, step, cause, err)
		}
		return nil
	}
	delay := requeueDelay(job.Attempts)
	notBefore := q.now().Add(delay).Truncate(time.Microsecond)
	requeued, err := q.requeueUnbuilt(ctx, job, notBefore)
	if err != nil {
		return fmt.Errorf("requeue job %s (%s: %v): %w", job.ID, step, cause, err)
	}
	if requeued {
		slog.WarnContext(ctx, "a database failure stopped a claim; the job is queued again after a backoff",
			"job", job.ID, "org", job.OrgID, "attempt", job.Attempts, "step", step, "err", cause,
			"retry_in", delay, "not_before", notBefore)
	}
	return nil
}

// claimedTimes spells how often a job was claimed: "once", "2 times".
// The attempts count every claim, whatever ended it (a vanished or
// revoked worker as well as a database failure).
func claimedTimes(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

// requeueUnbuilt gives job back to the queue in one transaction bound to
// its organization, together with the revocation of a run's enrollment
// tokens (as the reaper's requeue does; the next claim mints its own). No
// claim takes it before notBefore on the claiming manager's clock.
// false: the job is no longer on this claim, and whoever moved it owns it.
func (q *SQLQueue) requeueUnbuilt(ctx context.Context, job Job, notBefore time.Time) (bool, error) {
	requeued := false
	err := q.db.WithWriteTx(ctx, job.OrgID, func(ctx context.Context) error {
		n, err := gen.New(q.db).RequeueUnbuiltJob(ctx, gen.RequeueUnbuiltJobParams{
			ID: job.ID, Attempts: int32(job.Attempts), //nolint:gosec // a small claim count
			NotBefore: notBefore,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		requeued = true
		if job.Kind != KindRun {
			return nil
		}
		return q.revokeEnrollTokens(ctx, job.OrgID, job.ID)
	})
	if err != nil {
		return false, err
	}
	if requeued {
		q.cancels.remove(job.ID)
	}
	return requeued, nil
}

// isStoreFailure reports whether err comes from a database failure a later
// claim may not meet again: a timeout or cancellation, a lost, closed or
// refused connection (an end of input only inside a driver error), or a
// server error of a transient class or code (transientSQLState).
// Anything else — a missing row, a permanent refusal, a payload that cannot
// be built — is not: the safe answer for an error it does not recognise is
// false, which fails the job as before.
func isStoreFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return transientSQLState(pgErr.Code)
	}
	if pgconn.Timeout(err) || pgconn.SafeToRetry(err) || errors.Is(err, pgconn.ErrConnClosed) {
		return true
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	// A cut connection reaches the caller as an end of input inside the
	// driver's own error. The same end of input from a JSON decoder (a
	// stored payload that does not decode) is an unbuildable payload, so
	// it counts only inside a driver error.
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		var driverErr interface{ SafeToRetry() bool }
		return errors.As(err, &driverErr)
	}
	return false
}

// transientSQLState reports whether a server error's SQLSTATE class is one
// a retry can pass: 08 connection exception, 40 transaction rollback
// (serialization failure, deadlock), 53 insufficient resources, 57
// operator intervention (admin shutdown, query cancelled, cannot connect
// now) and 58 system error; and two codes of otherwise permanent classes
// (backlog 2.164): 25006 read-only transaction (a node demoted by a
// failover still answering) and 55P03 lock not available (a lock_timeout,
// or NOWAIT, under load; a statement_timeout is 57014, already in class
// 57).
func transientSQLState(code string) bool {
	if len(code) < 2 {
		return false
	}
	switch code {
	case "25006", "55P03":
		return true
	}
	switch code[:2] {
	case "08", "40", "53", "57", "58":
		return true
	}
	return false
}
