// This file is the ticker's store: the claim that shares hosts between
// managers and the write-back that ends one host's evaluation — both
// inside one short transaction per host, so a host is evaluated and
// recorded atomically or not at all. The reads that gather a host's inputs
// are load_sql.go, and the one window statement is window_sql.go.
//
// It runs on the raw pool with no pulsix.org_id bound, exactly like
// internal/schedules' own due store: the claim scans every organization's
// cursors at once, where the org_isolation_bypass policy applies, and
// every other statement names its org_id in its own WHERE clause.
package rules

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// The bounds that keep one host from starving the ticker (backlog 7.58,
// 7.112). The batch deadline is 4 × the 15-second interval and the claim
// orders by next_due_at, so a host whose evaluation runs for minutes, or
// fails on every try, would otherwise spend every batch's deadline before
// any healthy host behind it was reached.
//
// hostStatementTimeout is SET LOCAL on each host's own transaction: a
// window statement over a day of raw samples for a host with many items
// is cut off and fails that host alone. It bounds each statement, not the
// whole host: the window statement is the one whose cost a rule controls,
// but not the only slow part, which is why hostEvalDeadline exists too.
//
// failedHostBackoff is how long a host whose own evaluation failed is
// held out of the claim (PostponeEvalCursor sets its retry_after), so the
// hosts behind it get their turn. Moving its next_due_at instead would not
// do it: the host stays dirty, and a healthy dirty host's next_due_at is
// its staleness deadline minutes ahead, so the failed one would still sort
// first.
//
// hostEvalDeadline (backlog 7.112) bounds the WHOLE of one host's
// evaluation, ContextForHost on its own pool connection included. The
// statement timeout cannot: it is SET LOCAL on the host's transaction and
// never applies to that separate connection, whose cost grows with the
// organization's monitoring-group count. Half the default batch deadline,
// so a slow host fails alone and is postponed while the hosts behind it are
// still reached in the same batch.
//
// postponeTimeout bounds the postponement write itself, which runs on a
// context detached from the batch (see evaluateOne).
const (
	hostStatementTimeout = 10 * time.Second
	failedHostBackoff    = 60 * time.Second
	hostEvalDeadline     = 30 * time.Second
	postponeTimeout      = 5 * time.Second
)

// EvalSQLStore implements EvalStore.
type EvalSQLStore struct {
	d      *db.DB
	checks HostChecks
	items  ItemStore
	log    *slog.Logger
	// agentWindow sizes how recent an agent's last_seen must be for it to
	// be online (agents.OnlineWindow's two constants, passed in by
	// internal/app, which this package never imports; a test there pins
	// the two together).
	agentWindow AgentOnlineWindow

	hostDeadline time.Duration
}

// NewEvalSQLStore builds the store; a nil log is slog.Default().
//
// A nil items, unlike a nil log, has no sensible default: Load calls it
// unconditionally for every host of every tick (discovery, then the
// decisions the evaluator resolves), so a nil one is not a store with a
// feature missing, it is a nil-pointer dereference on the first host.
// Worse, it would be a quiet one — the ticker recovers per host, so the
// panic would surface as one logged failure per host per tick, for ever,
// with the wiring mistake that caused it nowhere in the message. Refused
// here, at the one moment a programmer can still see the call site that
// made it.
//
// agentWindow is the agents list's online window rule (agents.OnlineWindow):
// an agent whose last_seen is older than its window is offline, which
// freezes a client host (HostPresence). It is refused unless both its
// floor and its heartbeats per window are positive, for the same reason
// as a nil items: a zero floor reads every agent that never reported its
// interval as offline and freezes its client for ever, and zero
// heartbeats ignore every reported interval, with nothing in the logs to
// say why.
func NewEvalSQLStore(d *db.DB, checks HostChecks, items ItemStore, agentWindow AgentOnlineWindow, log *slog.Logger) *EvalSQLStore {
	if items == nil {
		panic("rules.NewEvalSQLStore: items must not be nil")
	}
	if agentWindow.Floor <= 0 || agentWindow.HeartbeatsPerWindow <= 0 {
		panic("rules.NewEvalSQLStore: the agent online window's floor and heartbeats per window must be positive")
	}
	if log == nil {
		log = slog.Default()
	}
	return &EvalSQLStore{d: d, checks: checks, items: items, log: log, agentWindow: agentWindow, hostDeadline: hostEvalDeadline}
}

// evalTxKey is the context key evaluateOne binds one host's transaction
// under. Load, Windows and Apply pick it up through conn below, which is
// what makes "fn runs inside its own transaction" true of the three store
// methods fn calls rather than only of fn itself. It is deliberately this
// package's own key and not db.WithWriteTx's: the ticker runs unscoped,
// across every organization, which is precisely what that helper's
// org-bound transaction cannot express.
type evalTxKey struct{}

// claimTx reports the claimed host's transaction bound to ctx, if any.
func claimTx(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(evalTxKey{}).(pgx.Tx)
	return tx, ok
}

// conn is the connection a READ runs on: the claimed host's transaction
// when there is one, and the pool otherwise — a direct call to Load or
// Windows from outside ProcessDue, which the tests and any future
// read-only caller make, is a legitimate thing to do and reads the same
// rows either way.
//
// Keeping the reads on the claim's own transaction is what makes a host's
// inputs and its write-back one consistent snapshot even though the
// transaction now covers one host rather than the whole batch.
//
// Apply deliberately does not use this fallback (see errNoClaimTx): a
// write outside the claim would be exactly the silent failure this file's
// atomicity is built to prevent.
func (s *EvalSQLStore) conn(ctx context.Context) gen.DBTX {
	if tx, ok := claimTx(ctx); ok {
		return tx
	}
	return s.d.Pool()
}

// errNoClaimTx is what Apply returns when its context carries no claimed
// host's transaction. Falling back to the pool the way the reads do would
// write the states, the changes, the roll-up and the cursor advance on
// four separate autocommitted statements, with no row lock on the cursor
// and no way to undo the first three if the fourth failed — the whole
// atomicity this store exists for, lost to a caller that simply forgot to
// pass the context evaluateOne handed it. Refusing is the only behaviour
// that cannot be got wrong quietly.
var errNoClaimTx = errors.New("rules: apply evaluation outside a claimed host's transaction")

// ProcessDue implements EvalStore: it lists up to limit dirty-or-due
// hosts and then evaluates each one in a transaction of its own.
//
// The claim is deliberately in two halves (claimDue, then
// LockOneEvalCursor per host) rather than internal/schedules' single
// batch-wide transaction, which this store originally copied. The reason
// that precedent does not transfer is the other side of the lock:
// MarkHostDirty is an INSERT … ON CONFLICT on this same table, run inside
// internal/checks' ingest transaction, on the 7 000-samples-a-second hot
// path the whole cursor design exists to keep free. A row lock lives until
// its transaction commits, so a transaction spanning a 200-host batch —
// each host costing ContextForHost on a SECOND pool connection,
// ListCheckCurrent, the organization's rules (once per batch since
// backlog 3.32), GetHostFacts,
// ListCheckStates, the flapping count, the roll-up read, maybe the window
// statement, then one upsert per tuple — would block every agent whose
// host it had claimed for the length of the batch, and pin Postgres' xmin
// horizon for just as long. Nothing writes internal/schedules' own due
// table from a path like that.
//
// It is also what the spec asks for in so many words: "Each host is
// evaluated in its own transaction, so one host whose data is broken
// cannot roll back the others." A savepoint delivered the rollback
// isolation that sentence gives as its reason, but not the lock lifetime.
//
// What the split costs is one race, and it is benign: between the scan and
// the per-host lock another manager may take a host, or finish it. Either
// way LockOneEvalCursor returns no row and the host is skipped — exactly
// what the scan itself would have done a moment earlier.
//
// now is the ticker's own clock reading, which the pure evaluation is
// stamped with. Nothing in the SQL below uses it: every dirty/staleness
// comparison is against the database's own now() (backlog 2.80), so
// managers with skewed clocks still agree on which hosts are due.
//
// The returned count is the number of hosts fn returned nil for. A host
// fn failed is rolled back entirely and held out of the claim for
// failedHostBackoff (see evaluateOne); its dirty_at and next_due_at are
// untouched, so once the hold passes it is retried — the same
// at-least-once guarantee a failed commit already gives, just no longer
// ahead of every healthy host.
func (s *EvalSQLStore) ProcessDue(ctx context.Context, now time.Time, limit int, fn func(ctx context.Context, d Due) error) (int, error) {
	due, err := s.claimDue(ctx, limit)
	if err != nil {
		return 0, err
	}
	// What the batch reads once per organization rather than once per
	// host (batch_memo.go, backlog 3.32). The claim's order is kept: hosts
	// are not regrouped by organization, so the lock order and the one
	// transaction per host stay exactly as described above.
	ctx = withBatchMemo(ctx)
	done := 0
	for i, d := range due {
		if ctx.Err() != nil {
			// The manager is shutting down, or the batch deadline fired.
			// Every host from here on is left exactly as it is — still due —
			// rather than started and each logging its own failure: one line
			// here beats one per remaining host.
			s.log.WarnContext(context.WithoutCancel(ctx), "evaluation batch cancelled; leaving the remaining hosts due for the next tick",
				"evaluated", done, "remaining", len(due)-i)
			break
		}
		if s.evaluateOne(ctx, d, fn) {
			done++
		}
	}
	return done, nil
}

// claimDue lists the hosts this tick will try, in a transaction opened for
// that one statement and rolled back the moment it returns. The scan takes
// FOR UPDATE SKIP LOCKED so it does not list a host another manager is
// mid-evaluation on; it does NOT hold those locks, because holding them is
// precisely what ProcessDue's comment explains this store must not do.
// Rollback rather than commit: the statement wrote nothing, and releasing
// the locks is the entire point of ending the transaction.
func (s *EvalSQLStore) claimDue(ctx context.Context, limit int) ([]Due, error) {
	tx, err := s.d.Pool().Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin evaluation claim: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // read-only, nothing to lose

	rows, err := gen.New(tx).ClaimDueEvalCursors(ctx, int32(limit)) //nolint:gosec // limit is the ticker's own batch size
	if err != nil {
		return nil, fmt.Errorf("claim due evaluation cursors: %w", err)
	}
	due := make([]Due, len(rows))
	for i, r := range rows {
		due[i] = Due{OrgID: r.OrgID, HostID: r.HostID}
	}
	return due, nil
}

// hostOutcome is how one host's evaluation ended, which decides what
// evaluateOne does after its transaction is over.
type hostOutcome int

const (
	// hostSkipped: nothing about the host itself went wrong — another
	// manager has it, it is no longer due, or the database would not open
	// or set up its transaction. Left exactly as it is.
	hostSkipped hostOutcome = iota
	// hostCommitted: fn returned nil and the transaction committed.
	hostCommitted
	// hostFailed: the host's own evaluation failed — fn's error, a panic,
	// or a commit that did not go through. Postponed (unless the manager was
	// cancelled; see evaluateOne).
	hostFailed
)

// evaluateOne evaluates one host (runHost) under hostDeadline and reports
// whether it committed. A host whose own evaluation failed is held out of
// the claim for failedHostBackoff, on the pool, after its transaction has
// rolled back — inside it the rollback would undo the postponement — so a
// host that fails every time stops taking a slot in every claim (backlog
// 7.58).
//
// A host that was running when a DEADLINE fired — its own hostDeadline or
// the batch's — is postponed the same way (backlog 7.112): it is the host
// that spent the time, and leaving it as it is would keep it at the head
// of every later claim, spending every later batch again with the hosts
// behind it, from any organization, never reached. The write runs on a
// context detached from the batch (the batch's may already be over) and
// bounded by postponeTimeout.
//
// A failure after the manager was CANCELLED (shutdown) is not the host's
// failure, and ProcessDue's contract for that case is that every host it
// did not finish is left exactly as it is. So nothing is postponed then.
func (s *EvalSQLStore) evaluateOne(ctx context.Context, d Due, fn func(ctx context.Context, d Due) error) bool {
	hostCtx, cancel := context.WithTimeout(ctx, s.hostDeadline)
	outcome := s.runHost(hostCtx, d, fn)
	cancel()
	if outcome == hostFailed && !errors.Is(ctx.Err(), context.Canceled) {
		pctx, stop := context.WithTimeout(context.WithoutCancel(ctx), postponeTimeout)
		defer stop()
		if err := gen.New(s.d.Pool()).PostponeEvalCursor(pctx, gen.PostponeEvalCursorParams{
			OrgID: d.OrgID, HostID: d.HostID, BackoffSeconds: failedHostBackoff.Seconds(),
		}); err != nil {
			s.log.ErrorContext(pctx, "postpone a failed host; the next claim may take it again",
				"org", d.OrgID, "host", d.HostID, "err", err)
		}
	}
	return outcome == hostCommitted
}

// runHost claims one host for real and runs fn for it inside that host's
// own transaction, which is over — committed or rolled back — by the time
// it returns. Any failure — the host already taken or no longer due, fn's
// own error, a transaction that will not begin or commit — rolls the
// host's writes back; a panic is recovered here so that one host's bug
// costs that host and not the batch, the belt to Ticker.tickSafely's
// suspenders.
//
// The commit runs on ctx itself rather than on a detached context.
// internal/schedules' processRow has to detach, because its write-back
// records a job it has ALREADY enqueued and losing the record re-fires the
// job. Nothing here has an outside effect: every statement Apply issues is
// an upsert or an append that is rolled back with it, so a host whose
// transaction is cut off by the batch deadline is simply evaluated again
// on the next tick, writing the same state and the same single change.
func (s *EvalSQLStore) runHost(ctx context.Context, d Due, fn func(ctx context.Context, d Due) error) (outcome hostOutcome) {
	defer func() {
		if r := recover(); r != nil {
			s.log.ErrorContext(context.WithoutCancel(ctx), "evaluating a host panicked; "+failedHostNext(ctx),
				"org", d.OrgID, "host", d.HostID, "panic", r, "stack", string(debug.Stack()))
			outcome = hostFailed
		}
	}()

	tx, err := s.d.Pool().Begin(ctx)
	if err != nil {
		s.log.ErrorContext(ctx, "begin host transaction; leaving the host due for the next tick",
			"org", d.OrgID, "host", d.HostID, "err", err)
		return hostSkipped
	}
	committed := false
	defer func() {
		if !committed {
			tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // no-op once committed
		}
	}()

	// First, before anything the host's data decides the cost of: every
	// statement of this host's evaluation is bounded (hostStatementTimeout).
	// SET LOCAL, so it ends with this transaction and never stays on the
	// pooled connection. A SET takes no bind parameter; the value is this
	// package's own constant.
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", hostStatementTimeout.Milliseconds())); err != nil {
		s.log.ErrorContext(ctx, "bound host statement time; leaving the host due for the next tick",
			"org", d.OrgID, "host", d.HostID, "err", err)
		return hostSkipped
	}

	// The claim proper. No row means another manager locked this host, or
	// finished it, between the scan and now — not an error, and not worth a
	// log line either: it is the ordinary outcome of two managers sharing a
	// fleet.
	switch _, err := gen.New(tx).LockOneEvalCursor(ctx, d.HostID); {
	case errors.Is(err, pgx.ErrNoRows):
		return hostSkipped
	case err != nil:
		s.log.ErrorContext(ctx, "lock host cursor; leaving the host due for the next tick",
			"org", d.OrgID, "host", d.HostID, "err", err)
		return hostSkipped
	}

	if err := fn(context.WithValue(ctx, evalTxKey{}, tx), d); err != nil {
		// fn (Ticker.evaluate) has already logged which step failed and why.
		return hostFailed
	}
	if err := tx.Commit(ctx); err != nil {
		s.log.ErrorContext(ctx, "commit host transaction; "+failedHostNext(ctx),
			"org", d.OrgID, "host", d.HostID, "err", err)
		return hostFailed
	}
	committed = true
	return hostCommitted
}

// Apply implements EvalStore: states, changes, roll-up and the cursor's
// advance, all on the connection evaluateOne bound to ctx — so either the
// whole evaluation lands or none of it does.
func (s *EvalSQLStore) Apply(ctx context.Context, d Due, res Result) error {
	tx, ok := claimTx(ctx)
	if !ok {
		return errNoClaimTx
	}
	q := gen.New(tx)

	// A frozen client (backlog 3.57, Result.Frozen) judged nothing, so
	// nothing is written but the cursor: every state row and the roll-up
	// stay exactly as the last real evaluation left them — not re-stamped,
	// and not deleted, although a frozen host with no previous roll-up
	// carries the zero Host that otherwise means "delete it".
	if res.Frozen {
		return advanceCursor(ctx, q, d, res.NextDue)
	}

	// Dropped rows go first, before the states that were actually produced:
	// an ignored tuple's stored check_states row must not outlive this
	// evaluation (see Result.Dropped's own doc comment). There is nothing
	// for these two loops to race over — Dropped and States never name the
	// same tuple, since a tuple is only ever in one or the other — but
	// deleting first is still the right order: it is the one that reads as
	// "clear what is no longer judged, then write what is."
	for _, t := range res.Dropped {
		if err := q.DeleteCheckState(ctx, gen.DeleteCheckStateParams{
			OrgID: d.OrgID, HostID: d.HostID,
			CheckKey: t.CheckKey, Item: t.Item, Metric: t.Metric, Vantage: t.Vantage,
		}); err != nil {
			return fmt.Errorf("delete dropped check state: %w", err)
		}
	}

	// Unmeasured rows stand, marked (backlog 4.42); no state is written
	// for them either, so this and the loop below never meet.
	if err := markUnmeasured(ctx, q, d, res); err != nil {
		return err
	}

	for _, st := range res.States {
		// candidate_state and candidate_since are set together or not at
		// all — the table's own CHECK. Evaluate never produces one without
		// the other; this is what makes that true of the statement too.
		var candidate *string
		var candidateSince pgtype.Timestamptz
		if st.Candidate != "" && st.CandidateSince != nil {
			c := string(st.Candidate)
			candidate, candidateSince = &c, db.NullTime(st.CandidateSince)
		}
		if err := q.UpsertCheckState(ctx, gen.UpsertCheckStateParams{
			OrgID: d.OrgID, HostID: d.HostID,
			CheckKey: st.Tuple.CheckKey, Item: st.Tuple.Item, Metric: st.Tuple.Metric, Vantage: st.Tuple.Vantage,
			State: string(st.State), Since: st.Since, RuleID: db.NullUUID(st.RuleID),
			LastValue: st.LastValue, LastLabel: st.LastLabel,
			CandidateState: candidate, CandidateSince: candidateSince,
			Flapping: st.Flapping, EvaluatedAt: st.EvaluatedAt,
		}); err != nil {
			return fmt.Errorf("upsert check state: %w", err)
		}
	}

	for _, ch := range res.Changes {
		if err := q.InsertCheckStateChange(ctx, gen.InsertCheckStateChangeParams{
			At: ch.At, OrgID: d.OrgID, HostID: d.HostID,
			CheckKey: ch.Tuple.CheckKey, Item: ch.Tuple.Item, Metric: ch.Tuple.Metric, Vantage: ch.Tuple.Vantage,
			FromState: string(ch.From), ToState: string(ch.To),
			RuleID: db.NullUUID(ch.RuleID), Value: ch.Value, Label: ch.Label,
		}); err != nil {
			return fmt.Errorf("insert state change: %w", err)
		}
	}

	if err := s.applyRollUp(ctx, q, d, res.Host); err != nil {
		return err
	}

	return advanceCursor(ctx, q, d, res.NextDue)
}

// advanceCursor marks the host evaluated and due again at nextDue.
func advanceCursor(ctx context.Context, q *gen.Queries, d Due, nextDue time.Time) error {
	if err := q.AdvanceEvalCursor(ctx, gen.AdvanceEvalCursorParams{
		OrgID: d.OrgID, HostID: d.HostID, NextDueAt: nextDue,
	}); err != nil {
		return fmt.Errorf("advance evaluation cursor: %w", err)
	}
	return nil
}

// applyRollUp writes the host roll-up, or deletes it when the evaluation
// judged no tuple at all. The zero HostState is that instruction (see
// Result's own doc comment): a host all of whose checks lost their
// resolved interval must not keep showing the colour it had when its last
// check was deleted. State is what distinguishes the two — it is never
// empty on a roll-up that was actually computed.
func (s *EvalSQLStore) applyRollUp(ctx context.Context, q *gen.Queries, d Due, host HostState) error {
	if host.State == "" {
		if err := q.DeleteCheckHostState(ctx, gen.DeleteCheckHostStateParams{OrgID: d.OrgID, HostID: d.HostID}); err != nil {
			return fmt.Errorf("delete host roll-up: %w", err)
		}
		return nil
	}
	if err := q.UpsertCheckHostState(ctx, gen.UpsertCheckHostStateParams{
		OrgID: d.OrgID, HostID: d.HostID, State: string(host.State),
		CritCount: int32(host.Crit), WarnCount: int32(host.Warn), UnknownCount: int32(host.Unknown), //nolint:gosec // counts are bounded by the host's tuple count
		Since: host.Since, EvaluatedAt: host.EvaluatedAt,
	}); err != nil {
		return fmt.Errorf("upsert host roll-up: %w", err)
	}
	return nil
}
