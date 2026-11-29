// This file is the window fetch: every aggregate one host's rules ask for,
// in a single round trip for the combined series and one more for the
// vantage points' own series (backlog 3.140). It is split from due_sql.go
// because these are the statements in this package that are hand-written
// rather than sqlc-generated (a per-call list of requests is not a static
// query) and because their shape — one lateral aggregate per request, each
// served by its table's lookup index — is the whole reason windows cost
// one statement per host rather than one per rule.
package rules

import (
	"context"
	"fmt"
	"time"

	"github.com/noixdev/pulsix/internal/db/gen"
)

// windowStatement aggregates check_samples once per request.
//
// The requests arrive as six parallel arrays rather than as a literal
// VALUES list so that this stays one prepared, parameterized statement
// whatever a host's rules ask for; unnest WITH ORDINALITY turns them back
// into rows and hands each one its index, which is how a result row finds
// its way back to the WindowRequest that asked for it without re-matching
// strings in Go.
//
// The lateral subquery is one index range scan per request: org_id,
// host_id, check_key, item and metric are check_samples_lookup_idx's
// leading columns in that order, and `at >= from` is the range condition
// its trailing `at DESC` column serves. There is deliberately no upper
// bound on `at` — the window is "the last N seconds", and the ingest
// path's own plausibility window already refuses anything more than two
// minutes ahead of the manager's clock.
//
// For avg/min/max a future-stamped sample the ingest layer accepted is
// simply one more reading, which is right. For rate it is slightly more
// than that: the sample becomes last(), so the numerator spans more than
// `seconds` while the denominator stays `seconds`, and the rate reads low
// by at most the ratio of the skew to the window. It is bounded by the
// ingest ceiling (two minutes), it corrects itself as soon as the host's
// clock does or the window moves past the sample, and clamping `at` to
// "now" would silently drop the newest reading of a host whose clock is a
// second fast — which is the worse failure. Named rather than fixed.
//
// avg/min/max are the ordinary aggregates. rate is (last − first) /
// seconds, computed from TimescaleDB's own first()/last() aggregates —
// which take the value and the time column and so need neither a sort nor
// a second pass over the window. Over a window holding exactly one sample
// that is (v − v) / seconds = 0, which is the defined answer, not a
// division by zero: seconds is the rule's own window length and is never
// the number of samples. NULLIF guards the one way seconds could still be
// zero — a request built by hand rather than by a validated rule.
//
// The CASE has no ELSE, so an aggregate outside the four would produce
// NULL and be filtered out below — indistinguishable from "this window
// held no sample". Windows refuses an unknown aggregate in Go before it
// ever builds these arrays (knownAgg), precisely so that the silence the
// next paragraph gives meaning to can never be borrowed by a typo.
//
// `samples > 0` is what makes an empty window return no row at all: an
// aggregate over no rows yields one row of NULLs, and the outer filter
// drops it, so the caller's map simply has no entry for that request. That
// is what carries "a window containing no sample is a non-match" (the
// spec's own review focus 2) all the way to the evaluator, which treats a
// missing window exactly as it treats a missing metric. count(s.value)
// rather than count(*) for the same reason a discrete metric's samples —
// which carry a label and no value — contribute to nothing here.
//
// The BETWEEN leaves out a sample beyond ±WindowValueBound (backlog
// 3.11c). Ingest refuses such a value now, but a manager that ran before
// may hold NaN, ±Infinity or 1e200, and PostgreSQL's float8 average
// overflows on 1e200 next to any other sample — failing this whole
// statement and so postponing the host's every rule while it stays in
// the window. NaN sorts above every number in PostgreSQL, so BETWEEN
// leaves it out too.
//
// The leading comment names the statement for statement-count tests.
const windowStatement = `-- name: EvalWindows (combined, rules/window_sql.go)
SELECT idx, value FROM (
  SELECT r.idx AS idx,
         CASE r.agg
           WHEN 'avg'  THEN a.avg_value
           WHEN 'min'  THEN a.min_value
           WHEN 'max'  THEN a.max_value
           WHEN 'rate' THEN (a.last_value - a.first_value) / NULLIF(r.seconds, 0)
         END AS value
  FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::timestamptz[], $8::double precision[])
       WITH ORDINALITY AS r(check_key, item, metric, agg, from_at, seconds, idx)
  CROSS JOIN LATERAL (
    SELECT count(s.value) AS samples,
           avg(s.value) AS avg_value,
           min(s.value) AS min_value,
           max(s.value) AS max_value,
           first(s.value, s.at) AS first_value,
           last(s.value, s.at) AS last_value
    FROM check_samples s
    WHERE s.org_id = $1 AND s.host_id = $2
      AND s.check_key = r.check_key AND s.item = r.item AND s.metric = r.metric
      AND s.at >= r.from_at AND s.value IS NOT NULL
      AND s.value BETWEEN -$9::double precision AND $9::double precision
  ) a
  WHERE a.samples > 0
) w
WHERE value IS NOT NULL`

// vantageWindowStatement is windowStatement over the vantage points' own
// series (backlog 3.140): a request with a vantage aggregates that
// vantage's probe_samples, through probe_samples_lookup_idx (org_id,
// host_id, check_key, vantage, item, metric, at DESC — 00098), with the
// same filters, aggregates and empty-window rule.
//
// It is a statement of its own rather than a branch of windowStatement
// (fix round 1, finding 1): a per-vantage rule's windows are asked once
// per vantage point, so up to (vantage points × windows of the rule) of
// them per item, and this can be by far the larger read of a host — it
// must be able to fail, statement timeout included, without taking the
// host's combined rules with it. Windows runs it in a savepoint of the
// host's transaction for that reason.
//
// The window is measured on the prober's clock: an agent's samples carry
// the agent's own timestamps (accepted up to an hour behind the manager's
// and two minutes ahead), so for an agent whose clock lags by more than a
// window's length that window is empty and its rule does not match for
// that vantage point — as a combined window on an agent-reported check
// already behaves for a lagging agent.
const vantageWindowStatement = `-- name: EvalWindows (per vantage, rules/window_sql.go)
SELECT idx, value FROM (
  SELECT r.idx AS idx,
         CASE r.agg
           WHEN 'avg'  THEN a.avg_value
           WHEN 'min'  THEN a.min_value
           WHEN 'max'  THEN a.max_value
           WHEN 'rate' THEN (a.last_value - a.first_value) / NULLIF(r.seconds, 0)
         END AS value
  FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::timestamptz[], $8::double precision[], $10::text[])
       WITH ORDINALITY AS r(check_key, item, metric, agg, from_at, seconds, vantage, idx)
  CROSS JOIN LATERAL (
    SELECT count(s.value) AS samples,
           avg(s.value) AS avg_value,
           min(s.value) AS min_value,
           max(s.value) AS max_value,
           first(s.value, s.at) AS first_value,
           last(s.value, s.at) AS last_value
    FROM probe_samples s
    WHERE s.org_id = $1 AND s.host_id = $2
      AND s.check_key = r.check_key AND s.vantage = r.vantage AND s.item = r.item AND s.metric = r.metric
      AND s.at >= r.from_at AND s.value IS NOT NULL
      AND s.value BETWEEN -$9::double precision AND $9::double precision
  ) a
  WHERE a.samples > 0
) w
WHERE value IS NOT NULL`

// WindowValueBound is the largest magnitude of a sample the window
// statement reads: internal/checks.MaxAbsValue, the ingest bound (a test
// keeps the two equal; internal/rules never imports internal/checks).
const WindowValueBound = 1e100

// Windows implements EvalStore: every requested aggregate, measured back
// from now — one statement for the combined series' requests and one for
// the vantage points' (backlog 3.140), the latter in a savepoint of the
// claimed host's transaction, so that its failure leaves that transaction
// usable for the caller to carry on with — the same now the evaluation itself
// is stamped with, so a window and the state it decides can never be
// judged against two different presents.
//
// A request whose window holds no numeric sample is absent from the
// result, never zero. The evaluator reads that absence as "this rule does
// not match", which is the whole reason the statement filters rather than
// coalescing.
func (s *EvalSQLStore) Windows(ctx context.Context, d Due, reqs []WindowRequest, now time.Time) (map[WindowRequest]float64, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	for _, req := range reqs {
		// An unknown aggregate is refused here rather than left to the
		// statement's own CASE, which would return NULL for it and so look
		// exactly like a window holding no sample — a non-match, silently.
		// Nothing a validated rule produces can reach this (TypeCheck
		// refuses the same set at save time, over the same knownAgg), so
		// this is a guard against a caller building a WindowRequest by
		// hand, not against the rule language.
		if !knownAgg(req.Agg) {
			return nil, fmt.Errorf("window aggregate %q is not one of avg, min, max, rate", req.Agg)
		}
	}
	combined, perVantage := splitWindowRequests(reqs)
	out := make(map[WindowRequest]float64, len(reqs))
	if err := s.readWindows(ctx, s.conn(ctx), windowStatement, d, combined, now, out); err != nil {
		return nil, err
	}
	if len(perVantage) == 0 {
		return out, nil
	}
	tx, claimed := claimTx(ctx)
	if !claimed {
		// A direct call outside an evaluation: the statement is its own
		// transaction, so a failure leaves nothing to protect.
		if err := s.readWindows(ctx, s.conn(ctx), vantageWindowStatement, d, perVantage, now, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	// A savepoint (pgx's nested transaction): a failed per-vantage read is
	// rolled back to it, and the host's transaction stays usable for the
	// rest of the evaluation (vantageWindowStatement).
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetch per-vantage window aggregates: %w", err)
	}
	if err := s.readWindows(ctx, sp, vantageWindowStatement, d, perVantage, now, out); err != nil {
		_ = sp.Rollback(ctx)
		return nil, fmt.Errorf("per-vantage %w", err)
	}
	if err := sp.Commit(ctx); err != nil {
		return nil, fmt.Errorf("fetch per-vantage window aggregates: %w", err)
	}
	return out, nil
}

// readWindows runs one window statement over reqs on q and adds what it
// returns to out. No requests, no statement.
func (s *EvalSQLStore) readWindows(ctx context.Context, q gen.DBTX, statement string, d Due, reqs []WindowRequest, now time.Time, out map[WindowRequest]float64) error {
	if len(reqs) == 0 {
		return nil
	}
	checkKeys := make([]string, len(reqs))
	items := make([]string, len(reqs))
	metrics := make([]string, len(reqs))
	aggs := make([]string, len(reqs))
	froms := make([]time.Time, len(reqs))
	seconds := make([]float64, len(reqs))
	vantages := make([]string, len(reqs))
	for i, req := range reqs {
		checkKeys[i] = req.Key.CheckKey
		items[i] = req.Key.Item
		metrics[i] = req.Metric
		aggs[i] = req.Agg
		froms[i] = now.Add(-time.Duration(req.Seconds) * time.Second)
		seconds[i] = float64(req.Seconds)
		vantages[i] = req.Vantage
	}
	args := []any{d.OrgID, d.HostID, checkKeys, items, metrics, aggs, froms, seconds, WindowValueBound}
	if statement == vantageWindowStatement {
		args = append(args, vantages)
	}
	rows, err := q.Query(ctx, statement, args...)
	if err != nil {
		return fmt.Errorf("fetch window aggregates: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var idx int64
		var value float64
		if err := rows.Scan(&idx, &value); err != nil {
			return fmt.Errorf("fetch window aggregates: %w", err)
		}
		if idx < 1 || int(idx) > len(reqs) {
			// Unreachable: WITH ORDINALITY numbers the rows it was given.
			// Guarded rather than trusted, since the alternative is a panic
			// inside a ticker.
			return fmt.Errorf("window aggregate returned index %d for %d requests", idx, len(reqs))
		}
		out[reqs[idx-1]] = value
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("fetch window aggregates: %w", err)
	}
	return nil
}
