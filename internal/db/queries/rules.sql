-- name: CreateRule :exec
-- created_at/updated_at are supplied by the caller (internal/rules.Service's
-- injected clock), not DEFAULT now(): Store.Create returns only an error,
-- never a round-tripped row (internal/rules.Store's own doc comment), so
-- the timestamps this statement writes are the only ones the service ever
-- sees again.
INSERT INTO check_rules (
  id, org_id, name, enabled, origin, scope, group_id, host_id, item, item_check_key,
  per_vantage, vantage,
  check_key, metric, severity, mode, ast, clear_ast, source, for_duration,
  created_at, updated_at
) VALUES (
  sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(enabled), sqlc.arg(origin),
  sqlc.arg(scope), sqlc.arg(group_id), sqlc.arg(host_id), sqlc.arg(item), sqlc.narg(item_check_key),
  sqlc.arg(per_vantage), sqlc.narg(vantage),
  sqlc.arg(check_key), sqlc.arg(metric), sqlc.arg(severity), sqlc.arg(mode),
  sqlc.arg(ast)::jsonb, sqlc.arg(clear_ast)::jsonb, sqlc.arg(source), sqlc.arg(for_duration),
  sqlc.arg(created_at), sqlc.arg(updated_at)
);

-- name: GetRule :one
SELECT * FROM check_rules WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: UpdateRule :execrows
-- Full replace of every mutable column; origin, created_at are deliberately
-- absent from the SET list — origin never changes after creation and
-- created_at is not this statement's to touch (the service carries both
-- through from the row it fetched before calling this). updated_at is the
-- caller's clock value, the same reasoning as CreateRule's own comment.
UPDATE check_rules
SET name = sqlc.arg(name), enabled = sqlc.arg(enabled), scope = sqlc.arg(scope),
    group_id = sqlc.arg(group_id), host_id = sqlc.arg(host_id), item = sqlc.arg(item),
    item_check_key = sqlc.narg(item_check_key),
    per_vantage = sqlc.arg(per_vantage), vantage = sqlc.narg(vantage),
    check_key = sqlc.arg(check_key), metric = sqlc.arg(metric), severity = sqlc.arg(severity),
    mode = sqlc.arg(mode), ast = sqlc.arg(ast)::jsonb, clear_ast = sqlc.arg(clear_ast)::jsonb,
    source = sqlc.arg(source), for_duration = sqlc.arg(for_duration), updated_at = sqlc.arg(updated_at)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: DeleteRule :execrows
DELETE FROM check_rules WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: ListRules :many
-- The optional-parameter idiom hosts.sql's ListHosts and audit.sql already
-- use ("param IS NULL OR <condition>"): one statement serves an unfiltered
-- list and every combination of Filter's three fields, rather than the
-- service assembling SQL text per call.
SELECT * FROM check_rules
WHERE org_id = sqlc.arg(org_id)
  AND (sqlc.narg(scope)::text IS NULL OR scope = sqlc.narg(scope)::text)
  AND (sqlc.narg(check_key)::text IS NULL OR check_key = sqlc.narg(check_key)::text)
  AND (sqlc.narg(host_id)::uuid IS NULL OR host_id = sqlc.narg(host_id)::uuid)
ORDER BY created_at, id;

-- name: ListCheckStates :many
-- Task 7 (Store.StatesForHost): every tuple's current state for one host,
-- read straight off check_states' own primary key prefix (host_id) with
-- org_id re-asserted in the WHERE clause the same way every other store in
-- this codebase double-checks org scope alongside row-level security (see
-- e.g. GetRule above). Ordered by (check_key, item, metric) so two calls
-- against the same, unchanged data always agree on order.
SELECT * FROM check_states
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id)
ORDER BY check_key, item, metric, vantage;

-- name: CountStateChangesSince :many
-- Task 7 (Store.ChangeCounts): the flapping count, one row per tuple that
-- changed at least once since `since`. This is check_state_changes_lookup_
-- idx's one named query (00046's own comment): org_id and host_id pin the
-- index's leading columns, `at >= since` is the range condition the index's
-- trailing `at DESC` column serves, and the GROUP BY reduces to exactly
-- the map ChangeCounts hands back — a tuple absent from the result changed
-- zero times, not an error.
SELECT check_key, item, metric, vantage, count(*)::bigint AS change_count
FROM check_state_changes
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id) AND at >= sqlc.arg(since)
GROUP BY check_key, item, metric, vantage;

-- name: MarkHostDirty :exec
-- Task 9, the ingest path's one contribution to evaluation (v0.3b-2 spec,
-- "Trigger"): one single-row upsert per ingest batch, run inside
-- internal/checks' own RecordObservations transaction so a cursor mark can
-- never be lost by a batch that committed. dirty_at is the database's own
-- now(), never the manager's wall clock, because it is compared against
-- evaluated_at — which the ticker writes from the same clock — and two
-- managers with skewed clocks must not disagree about whether a host has
-- unevaluated samples (backlog 2.80). Inside a transaction now() is the
-- transaction's start time, which is conservative in the only direction
-- that matters: it is never later than the samples this batch is writing.
--
-- The ON CONFLICT target is (host_id), the table's primary key, so the
-- statement is one index probe and one in-place update on the hot path.
INSERT INTO check_eval_cursor (org_id, host_id, dirty_at)
VALUES (sqlc.arg(org_id), sqlc.arg(host_id), now())
ON CONFLICT (host_id) DO UPDATE SET dirty_at = excluded.dirty_at;

-- name: MarkHostsDirty :exec
-- v0.3b-3's own caller (internal/api/item_handlers.go, via
-- rules.DirtyMarker.MarkHostsDirty): an organization-scoped item decision
-- affects every one of the organization's monitored hosts at once, and a
-- per-host loop of MarkHostDirty would cost one round trip per host inside
-- the request that created, changed or deleted the decision — exactly the
-- shape CheckConfigPusher's own doc comment (check_handlers.go) warns
-- against ("a per-host loop ... thousands of serial queries inside one
-- HTTP request"). unnest expands the id array into one row per host, so
-- the whole batch is one statement regardless of how many hosts it names.
-- An empty array is a legal, no-op call: unnest('{}'::uuid[]) produces no
-- rows, so the INSERT ... SELECT touches nothing.
--
-- Same ON CONFLICT target and the same database-clock dirty_at as
-- MarkHostDirty above, for the same two reasons.
INSERT INTO check_eval_cursor (org_id, host_id, dirty_at)
SELECT sqlc.arg(org_id), unnest(sqlc.arg(host_ids)::uuid[]), now()
ON CONFLICT (host_id) DO UPDATE SET dirty_at = excluded.dirty_at;

-- name: ClaimDueEvalCursors :many
-- Task 9, the ticker's claim (v0.3b-2 spec, "Trigger"), verbatim. The
-- reading side of both comparisons is the database's own clock: dirty_at
-- and evaluated_at are both stamped by now() in this file, and now() here
-- is this statement's own (backlog 2.80).
--
-- next_due_at is the one value that crosses clocks, and it does so by
-- design: it is Result.NextDue, which the pure evaluator computes from the
-- ticker's injected wall clock (Snapshot.Now) and which this statement
-- compares against the database's now(). The consequence is worth naming
-- because it is silent: a manager whose clock runs X ahead writes every
-- next_due_at X too late, so every host it evaluates is looked at X late
-- (by any manager, not only that one); a clock X behind writes them X
-- early, so those hosts come back due on every tick until real time
-- catches up, which costs evaluations, never correctness. Keeping it on
-- the database clock would mean either a second round trip per host to
-- read now() or a duration-from-now instead of an instant, and neither is
-- worth it while the manager's own clock is already what decides staleness
-- inside the evaluation itself.
--
-- FOR UPDATE SKIP LOCKED is the entire distribution mechanism between
-- managers: a row another manager is already EVALUATING is skipped rather
-- than waited for, so two tickers firing at the same instant take largely
-- disjoint sets and neither blocks. This statement's own transaction is
-- opened for it alone and released immediately — the lock that matters is
-- LockOneEvalCursor's, taken per host inside the transaction that
-- evaluates it, and this one only keeps the scan from listing a host
-- somebody is already busy with. Two managers scanning in the same instant
-- can therefore still list the same host; the per-host lock is what makes
-- exactly one of them evaluate it.
--
-- ORDER BY next_due_at drains a backlog oldest-first
-- (check_eval_cursor_due_idx serves it), and the LIMIT bounds one tick — a
-- manager that has fallen behind catches up over several ticks instead of
-- in one pass long enough to matter to everything else sharing the pool.
--
-- retry_after (backlog 7.58) keeps a host whose last evaluation failed out
-- of the claim until it passes, dirty or not: a host that fails every time
-- stays dirty for ever, and without it would take a slot — and up to the
-- statement timeout — in every batch ahead of healthy hosts.
SELECT org_id, host_id FROM check_eval_cursor
WHERE (dirty_at > evaluated_at OR next_due_at <= now())
  AND (retry_after IS NULL OR retry_after <= now())
ORDER BY next_due_at
LIMIT sqlc.arg(lim)
FOR UPDATE SKIP LOCKED;

-- name: LockOneEvalCursor :one
-- Task 9, the second half of the claim (see ClaimDueEvalCursors). The scan
-- above lists the batch and releases its locks straight away; this
-- statement is what actually claims ONE host, inside the short transaction
-- that evaluates it and nothing else.
--
-- Splitting the claim in two is what keeps a row lock on this table short.
-- The lock lives until its transaction commits, MarkHostDirty takes the
-- same lock on the ingest path, and ingest is the 7 000-samples-a-second
-- hot path the cursor design exists to keep free — so a single transaction
-- spanning a whole 200-host batch, each host costing a dozen round trips,
-- would block every agent whose host it had claimed for the length of the
-- batch, and pin Postgres' xmin horizon for just as long. It is also what
-- the spec asks for in so many words: "Each host is evaluated in its own
-- transaction, so one host whose data is broken cannot roll back the
-- others."
--
-- SKIP LOCKED, not a wait: another manager may have taken this host
-- between the scan and now, and the honest answer to that is to skip it,
-- exactly as the scan itself would have. The due predicate is repeated for
-- the same reason — a host another manager has finished evaluating in the
-- meantime is no longer due, and re-evaluating it would be wasted work.
-- Both cases return no row, which the caller reads as "skip, not an
-- error". retry_after is repeated too: a host another manager failed and
-- held back between the scan and now must not be evaluated here anyway.
SELECT org_id, host_id FROM check_eval_cursor
WHERE host_id = sqlc.arg(host_id)
  AND (dirty_at > evaluated_at OR next_due_at <= now())
  AND (retry_after IS NULL OR retry_after <= now())
FOR UPDATE SKIP LOCKED;

-- name: AdvanceEvalCursor :exec
-- Task 9: the claim's own write-back, in the transaction that holds the
-- row lock. next_due_at is the evaluation's own conclusion
-- (internal/rules.Result.NextDue): the earliest of a ripening candidate's
-- deadline and a value's staleness deadline, or a 15-second heartbeat when
-- the host has nothing pending at all.
--
-- evaluated_at is now(), which inside a transaction is the transaction's
-- START time — earlier than every read the evaluation made. That is the
-- conservative direction: an ingest batch that commits after the claim
-- began carries a dirty_at at or after this evaluated_at, so it leaves the
-- host dirty rather than silently clean.
--
-- One narrow case remains, and it delays an evaluation rather than losing
-- one: an ingest transaction that BEGAN before the claim and commits after
-- the claimed host was read stamped its dirty_at before this evaluated_at,
-- while its rows were invisible to the read. That host is therefore not
-- marked dirty by those samples. What brings it back is whichever comes
-- first of its own next_due_at and the next batch of samples for it — so
-- the bound is "the earliest pending deadline, or the host's next sample",
-- NOT the 15-second heartbeat: the heartbeat only applies to a host with
-- nothing pending at all. That earliest pending deadline is itself bounded
-- in minutes, not hours: internal/rules.Evaluate adds every measured
-- tuple's staleness deadline to its pending set, so next_due_at is never
-- later than three check intervals past the oldest reading, however long
-- a ripening candidate's own for_duration may be. In practice a host being
-- ingested for is a host ingesting again shortly, which is the short half
-- of that minimum.
--
-- retry_after is cleared here: an evaluation that committed ends whatever
-- hold an earlier failure put on the host (PostponeEvalCursor).
UPDATE check_eval_cursor
SET evaluated_at = now(), next_due_at = sqlc.arg(next_due_at), retry_after = NULL
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);

-- name: PostponeEvalCursor :exec
-- Backlog 7.58: hold a host whose own evaluation just failed out of the
-- claim (see retry_after in ClaimDueEvalCursors and migration 00076). It
-- runs on the pool AFTER that host's transaction rolled back — inside it,
-- the rollback would undo it. next_due_at and dirty_at are left as they
-- are: once retry_after passes, the host is exactly as due as it was and
-- is retried. The delay is relative to the database's now(), like every
-- other moment the claim compares (backlog 2.80).
UPDATE check_eval_cursor
SET retry_after = now() + make_interval(secs => sqlc.arg(backoff_seconds)::double precision)
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);

-- name: GetHostFacts :one
-- Task 9: the facts a rule's fact() node reads (v0.3b-2 spec, "Facts are
-- strings"). Only the one jsonb column, never the whole host row — this
-- runs once per host per evaluation.
SELECT facts FROM hosts WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(host_id);

-- name: GetHostPresence :one
-- Backlog 3.57: the host's kind and its agent's presence, once per host per
-- evaluation (rules.HostPresence). agent_online is the agents list's own
-- verdict (agents.isOnline: last_seen within the agent's online window),
-- taken against this transaction's now() — the clock that wrote
-- last_seen. A NULL last_seen is not online. The window is the agent's
-- own (agents.OnlineWindow, backlog 3.58): heartbeats_per_online_window of
-- its reported heartbeat interval (heartbeat_interval_s, 00119), never
-- less than online_window_floor_seconds, which is the whole window when
-- the agent never reported its interval; agent_online_window_seconds
-- returns it (the floor for a host without an agent). agent_last_contact is last_seen, or the registration
-- (created_at, which UpsertHostAgent sets) when the agent has not touched
-- since. agent_online_since is the start of the agent's current online
-- period (00092). 'epoch' stands in for "no agent" and "online start
-- unknown" so the generated scan never meets a NULL; has_agent says
-- whether the agent fields are real, and the Go side reads the epoch as
-- unknown.
SELECT h.kind,
  (a.host_id IS NOT NULL)::boolean AS has_agent,
  COALESCE(a.last_seen > now() - make_interval(secs => w.seconds), false)::boolean AS agent_online,
  COALESCE(a.last_seen, a.created_at, 'epoch')::timestamptz AS agent_last_contact,
  COALESCE(a.online_since, 'epoch')::timestamptz AS agent_online_since,
  w.seconds::double precision AS agent_online_window_seconds
FROM hosts h
LEFT JOIN host_agents a ON a.org_id = h.org_id AND a.host_id = h.id
CROSS JOIN LATERAL (
  SELECT GREATEST(sqlc.arg(online_window_floor_seconds)::double precision,
    sqlc.arg(heartbeats_per_online_window)::double precision * COALESCE(a.heartbeat_interval_s, 0)) AS seconds
) w
WHERE h.org_id = sqlc.arg(org_id) AND h.id = sqlc.arg(host_id);

-- name: GetCheckHostState :one
-- Task 9: the roll-up the previous evaluation wrote, which is the only
-- thing the next one can carry HostState.Since from (see
-- internal/rules.Snapshot.PreviousHost). No row means "never evaluated".
SELECT * FROM check_host_states
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);

-- name: CountStateChangesInFlappingWindow :many
-- Task 9: CountStateChangesSince with the window computed in SQL instead
-- of handed in. The flapping count is a staleness comparison like any
-- other, so its boundary comes from the database's clock rather than from
-- whichever manager happens to be ticking (backlog 2.80) — otherwise two
-- managers would count different windows for the same host and the flag
-- would depend on who got there first. Same index, same shape as
-- CountStateChangesSince (see its comment).
--
-- A transition from before the tuple's latest unmeasured gap is left out
-- (backlog 4.42): a tuple measured again starts fresh, and its flapping
-- with it. check_states.unmeasured_at is that gap's first moment and stays
-- on the row after the tuple is judged again, so every transition at or
-- before it predates the gap and every one after it is the fresh start's
-- own. The join is one primary-key probe per counted tuple.
SELECT c.check_key, c.item, c.metric, c.vantage, count(*)::bigint AS change_count
FROM check_state_changes c
LEFT JOIN check_states s
  ON s.host_id = c.host_id AND s.check_key = c.check_key AND s.item = c.item AND s.metric = c.metric
  AND s.vantage = c.vantage
WHERE c.org_id = sqlc.arg(org_id) AND c.host_id = sqlc.arg(host_id)
  AND c.at >= now() - sqlc.arg(flapping_window)::interval
  AND (s.unmeasured_at IS NULL OR c.at > s.unmeasured_at)
GROUP BY c.check_key, c.item, c.metric, c.vantage;

-- name: UpsertCheckState :exec
-- Task 9: one tuple's state, written in place on every evaluation — the
-- "one row per tuple, overwritten" shape check_current already uses. Every
-- column except the key is replaced, candidate_state/candidate_since
-- included: a candidate that stopped ripening has to be cleared by the
-- same statement that would have set it, or a stale one would ripen later
-- against a wait that has long since ended. The one exception is
-- unmeasured_at (backlog 4.42, MarkCheckStatesUnmeasured): the evaluated_at
-- written here supersedes it, and it stays as the lower bound the flapping
-- count reads (CountStateChangesInFlappingWindow).
INSERT INTO check_states (
  org_id, host_id, check_key, item, metric, vantage, state, since, rule_id,
  last_value, last_label, candidate_state, candidate_since, flapping, evaluated_at
) VALUES (
  sqlc.arg(org_id), sqlc.arg(host_id), sqlc.arg(check_key), sqlc.arg(item), sqlc.arg(metric),
  sqlc.arg(vantage), sqlc.arg(state), sqlc.arg(since), sqlc.arg(rule_id), sqlc.arg(last_value), sqlc.arg(last_label),
  sqlc.arg(candidate_state), sqlc.arg(candidate_since), sqlc.arg(flapping), sqlc.arg(evaluated_at)
)
ON CONFLICT (host_id, check_key, item, metric, vantage) DO UPDATE SET
  state = excluded.state, since = excluded.since, rule_id = excluded.rule_id,
  last_value = excluded.last_value, last_label = excluded.last_label,
  candidate_state = excluded.candidate_state, candidate_since = excluded.candidate_since,
  flapping = excluded.flapping, evaluated_at = excluded.evaluated_at;

-- name: MarkCheckStatesUnmeasured :exec
-- Backlog 4.42: the tuples an evaluation reported unmeasured
-- (internal/rules.Result.Unmeasured) keep their rows, stamped with that
-- evaluation's moment — on the gap's first evaluation only: a mark later
-- than evaluated_at already dates this gap, and the reports that follow,
-- one per tick while the gap lasts, leave it alone. A mark from an earlier
-- gap (at or before evaluated_at: the tuple was judged since) is replaced.
-- Nothing is stamped by an evaluation whose moment is not later than the
-- row's evaluated_at (two evaluations at one instant, or a manager whose
-- clock is behind): such a mark would be inactive from birth, yet it would
-- still cut the flapping count of the state Evaluate carries. The next
-- evaluation with a later moment stamps instead, so every mark on a row was
-- active when it was stamped.
-- The four unnests in the select list expand in lockstep, one row per
-- tuple (InsertCheckItems' own shape, items.sql), so one statement marks
-- every tuple of the evaluation; Apply skips it when there is none.
UPDATE check_states s SET unmeasured_at = sqlc.arg(at)::timestamptz
FROM (
  SELECT unnest(sqlc.arg(check_keys)::text[]) AS check_key,
         unnest(sqlc.arg(items)::text[]) AS item,
         unnest(sqlc.arg(metrics)::text[]) AS metric,
         unnest(sqlc.arg(vantages)::text[]) AS vantage
) u
WHERE s.org_id = sqlc.arg(org_id) AND s.host_id = sqlc.arg(host_id)
  AND s.check_key = u.check_key AND s.item = u.item AND s.metric = u.metric AND s.vantage = u.vantage
  AND (s.unmeasured_at IS NULL OR s.unmeasured_at <= s.evaluated_at)
  AND sqlc.arg(at)::timestamptz > s.evaluated_at;

-- name: InsertCheckStateChange :exec
-- Task 9: one transition appended to the history. Only actual transitions
-- reach this statement (Evaluate emits a Change only when the state
-- really moved), which is what the table's own CHECK (from_state <>
-- to_state) enforces on the other side.
INSERT INTO check_state_changes (
  at, org_id, host_id, check_key, item, metric, vantage, from_state, to_state, rule_id, value, label
) VALUES (
  sqlc.arg(at), sqlc.arg(org_id), sqlc.arg(host_id), sqlc.arg(check_key), sqlc.arg(item),
  sqlc.arg(metric), sqlc.arg(vantage), sqlc.arg(from_state), sqlc.arg(to_state), sqlc.arg(rule_id),
  sqlc.arg(value), sqlc.arg(label)
);

-- name: UpsertCheckHostState :exec
-- Task 9: the per-host roll-up the fleet overview reads, one row per host,
-- replaced on every evaluation that judged at least one tuple.
INSERT INTO check_host_states (
  org_id, host_id, state, crit_count, warn_count, unknown_count, since, evaluated_at
) VALUES (
  sqlc.arg(org_id), sqlc.arg(host_id), sqlc.arg(state), sqlc.arg(crit_count),
  sqlc.arg(warn_count), sqlc.arg(unknown_count), sqlc.arg(since), sqlc.arg(evaluated_at)
)
ON CONFLICT (host_id) DO UPDATE SET
  state = excluded.state, crit_count = excluded.crit_count, warn_count = excluded.warn_count,
  unknown_count = excluded.unknown_count, since = excluded.since, evaluated_at = excluded.evaluated_at;

-- name: DeleteCheckState :exec
-- v0.3b-3 Task 5: what Evaluate asks for when an ignored tuple still has a
-- stored row (internal/rules.Result.Dropped). A tuple with no resolved
-- interval leaves its row standing (see internal/rules.Evaluate's own skip)
-- — this is the one place an ignored tuple is handled differently, because
-- an operator silencing a crit volume must not be left with a row that
-- still says crit, with nothing left to re-judge it. Run before
-- UpsertCheckState in Apply, inside the same claimed transaction.
DELETE FROM check_states
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id)
  AND check_key = sqlc.arg(check_key) AND item = sqlc.arg(item) AND metric = sqlc.arg(metric)
  AND vantage = sqlc.arg(vantage);

-- name: DeleteCheckHostState :exec
-- Task 9: what an evaluation that judged no tuple at all asks for (see
-- internal/rules.Result's own doc comment). A host whose every check lost
-- its resolved interval must not keep showing the colour it had when its
-- last check was deleted — the roll-up is derived state, and the history
-- it was derived from lives in check_state_changes and is untouched here.
DELETE FROM check_host_states
WHERE org_id = sqlc.arg(org_id) AND host_id = sqlc.arg(host_id);
