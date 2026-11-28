-- Task 1, spec docs/superpowers/specs/2026-10-12-v0.4b-alert-routes-
-- design.md, "Data model" and "The follower": the statements a later
-- task's internal/alertroutes.SQLStore issues for route CRUD and their
-- three selection tables, plus the ledger reads and writes the per-org
-- follower tick drives. Modelled on internal/db/queries/alerts.sql's own
-- shape and comment style throughout.

-- name: CreateAlertRoute :one
-- revision is left off the column list, exactly like
-- CreateNotificationChannel leaves it off for notification_channels: the
-- migration's own DEFAULT 1 is what a brand new route starts at, and a
-- caller-supplied value could only ever disagree with that by mistake.
-- created_at/updated_at, by contrast, have no DEFAULT on this table (unlike
-- notification_channels' own now()), so the caller's own clock supplies
-- both — the same posture InsertAlert already takes for opened_at.
--
-- window_cron/window_duration_seconds/window_timezone and rotation_id
-- (migration 00054) are all sqlc.narg: a route with no window at all stays
-- legal (TestAlertRouteScheduleColumns' own "always" case), and a route's
-- channel source may still be the fixed alert_route_channels list rather
-- than a rotation.
INSERT INTO alert_routes (id, org_id, name, enabled, scope, scope_group_id, scope_host_id, scope_cluster_id,
  window_cron, window_duration_seconds, window_timezone, rotation_id, created_at, updated_at)
VALUES (@id, @org_id, @name, @enabled, @scope, sqlc.narg(scope_group_id), sqlc.narg(scope_host_id),
  sqlc.narg(scope_cluster_id), sqlc.narg(window_cron), sqlc.narg(window_duration_seconds), sqlc.narg(window_timezone),
  sqlc.narg(rotation_id), @created_at, @updated_at)
RETURNING *;

-- name: GetAlertRoute :one
SELECT * FROM alert_routes WHERE org_id = @org_id AND id = @id;

-- name: ListAlertRoutes :many
SELECT * FROM alert_routes WHERE org_id = @org_id ORDER BY name;

-- name: UpdateAlertRoute :execrows
-- :execrows, not :one with RETURNING, the same choice UpdateCheckRule and
-- UpdateMaintenanceWindow already make for the same reason: zero rows
-- affected is the one signal the caller needs (a stale revision per
-- backlog 1.31's own If-Match, or an id that no longer exists), and the
-- Store is the layer that turns that into ErrConflict vs ErrNotFound by
-- re-reading the row, not this statement's job to distinguish.
UPDATE alert_routes SET
  name = @name, enabled = @enabled, scope = @scope,
  scope_group_id = sqlc.narg(scope_group_id), scope_host_id = sqlc.narg(scope_host_id),
  scope_cluster_id = sqlc.narg(scope_cluster_id), window_cron = sqlc.narg(window_cron), window_duration_seconds = sqlc.narg(window_duration_seconds),
  window_timezone = sqlc.narg(window_timezone), rotation_id = sqlc.narg(rotation_id),
  revision = revision + 1, updated_at = @updated_at
WHERE org_id = @org_id AND id = @id AND revision = @revision;

-- name: DeleteAlertRoute :execrows
-- The three selection tables and any alert_route_channels links cascade
-- off alert_routes' own id (migration 00052's composite FKs), so this is
-- the only statement a route deletion ever needs.
DELETE FROM alert_routes WHERE org_id = @org_id AND id = @id;

-- name: DeleteRouteSeverities :exec
-- The first half of replacing the severity selection; InsertRouteSeverities
-- is the second. The two used to be one WITH-based statement — a DELETE CTE
-- the INSERT never read from, ahead of the INSERT — which Postgres documents
-- as running against one shared snapshot with the two statements' relative
-- order unspecified
-- (https://www.postgresql.org/docs/current/queries-with.html#QUERIES-WITH-MODIFYING).
-- DeleteRotationChannels' own comment (queries/oncall.sql) already paid for
-- that lesson once, where the shared key made it a reproducible "duplicate
-- key" failure; here the table's own composite PRIMARY KEY (route_id,
-- severity) made it a quieter one instead — TestStoreUpdateReplacesBreakthroughOverAnExistingRow
-- caught the sibling table (alert_route_breakthrough_severities) silently
-- losing a severity that should have survived an update unchanged, because
-- the INSERT's ON CONFLICT DO NOTHING skipped re-adding it while the DELETE,
-- running after rather than before, removed it anyway. Two statements sent
-- in sequence on the caller's own transaction (replaceSelections,
-- store_sql.go) remove the ambiguity: the DELETE is ordered before the
-- INSERT, which is what a data-modifying WITH could not guarantee — it
-- does not commit before the INSERT runs, or before anything else; both
-- commit together, when the whole transaction does.
DELETE FROM alert_route_severities WHERE org_id = @org_id AND route_id = @route_id;

-- name: InsertRouteSeverities :exec
-- unnest(@severities::text[]) is InsertCheckItems' own one-statement-not-
-- one-per-row shape; ON CONFLICT DO NOTHING absorbs a value repeated twice
-- in the same call, the same defensive reason InsertCheckItems' own comment
-- gives — it is no longer asked to also absorb a row DeleteRouteSeverities
-- has not gotten to yet, since that statement already ran by the time this
-- one starts — ordered by the two being sent in sequence on the caller's
-- own transaction, not because it committed first; both commit together,
-- when that transaction does. An empty array is a legal no-op
-- that leaves the selection cleared to nothing, which is exactly what
-- "replace with zero severities" means.
INSERT INTO alert_route_severities (org_id, route_id, severity)
SELECT @org_id, @route_id, unnest(@severities::text[])
ON CONFLICT (route_id, severity) DO NOTHING;

-- name: DeleteRouteBreakthroughSeverities :exec
-- DeleteRouteSeverities' own shape and its own reason (this file, above),
-- for the fourth selection table (migration 00054): severities that cross a
-- closed delivery window. The WITH-based single-statement version of this
-- pair was the one TestStoreUpdateReplacesBreakthroughOverAnExistingRow
-- actually caught losing data against a real database — a severity present
-- before and after an update vanished because the INSERT's ON CONFLICT DO
-- NOTHING left the old row in place while the DELETE, running second
-- instead of first, removed it anyway. Kept as its own pair of statements
-- and its own read below rather than folded into ListRouteSelections'
-- existing UNION — that query's own comment already explains the price of a
-- compound SELECT whose nullability sqlc infers from the first arm only,
-- and a fourth arm is not worth re-litigating that fragility for a column
-- the two call sites (the route editor, the follower's window check) never
-- need alongside the other three selections in one round trip.
DELETE FROM alert_route_breakthrough_severities WHERE org_id = @org_id AND route_id = @route_id;

-- name: InsertRouteBreakthroughSeverities :exec
-- InsertRouteSeverities' own shape, for the breakthrough selection.
INSERT INTO alert_route_breakthrough_severities (org_id, route_id, severity)
SELECT @org_id, @route_id, unnest(@severities::text[])
ON CONFLICT (route_id, severity) DO NOTHING;

-- name: ListRouteBreakthroughSeverities :many
-- The read ReplaceRouteBreakthroughSeverities' own comment promises: every
-- route's breakthrough severities in org, in one round trip, the same
-- N+1-avoiding reasoning ListRouteSelections already gives for the other
-- three selection tables. A dedicated query rather than a fourth UNION arm
-- there, for that query's own stated reason.
SELECT route_id, severity FROM alert_route_breakthrough_severities
WHERE org_id = @org_id
ORDER BY route_id;

-- name: DeleteRouteEvents :exec
-- DeleteRouteSeverities' own shape and its own reason (this file, above),
-- for the event-kind selection.
DELETE FROM alert_route_events WHERE org_id = @org_id AND route_id = @route_id;

-- name: InsertRouteEvents :exec
-- InsertRouteSeverities' own shape, for the event-kind selection.
INSERT INTO alert_route_events (org_id, route_id, kind)
SELECT @org_id, @route_id, unnest(@kinds::text[])
ON CONFLICT (route_id, kind) DO NOTHING;

-- name: DeleteRouteChannels :exec
-- DeleteRouteSeverities' own shape and its own reason (this file, above),
-- for the channel selection.
DELETE FROM alert_route_channels WHERE org_id = @org_id AND route_id = @route_id;

-- name: InsertRouteChannels :exec
-- InsertRouteSeverities' own shape, for the channel selection. A route
-- with no channels is rejected by the Service before this is ever called
-- (the design's own "A route with no channels is rejected at creation"),
-- not by anything in this statement or the schema — an empty array is
-- still accepted here so that a channel deleted out from under an
-- otherwise-valid route (the design's "reported ineffective" case) can
-- still be replaced down to zero without a special case.
INSERT INTO alert_route_channels (org_id, route_id, channel_id)
SELECT @org_id, @route_id, unnest(@channel_ids::uuid[])
ON CONFLICT (route_id, channel_id) DO NOTHING;

-- name: ListRouteSelections :many
-- Every route's severities, event kinds and channels in org, in one
-- round trip — the same reasoning ListAlertRoutes' own list page needs:
-- hydrating N routes' three selection tables with three queries per row
-- would be the N+1 ListMaintenanceWindowsForHost's own comments warn
-- about elsewhere. route_id is in every row so the caller can group by
-- it without a fourth query; exactly one of severity/event_kind/channel_id
-- is non-NULL per row, by construction of which branch of the UNION
-- produced it.
--
-- Three dedicated nullable columns, not a kind+value discriminator pair —
-- an earlier version of this query had one, and sqlc's nullability
-- inference for a compound SELECT takes each output column's
-- nullability from its FIRST arm only, not an OR across every arm the
-- way Postgres itself actually evaluates the merged column: a single
-- shared "value" column came back as a plain non-nullable string even
-- though the 'channel' arm (listed last) provided it as NULL::text, and
-- scanning that arm's own row crashed on cannot scan NULL into *string
-- (caught by a throwaway test against the real container before this
-- shipped, not by sqlc or go vet).
--
-- Splitting into three columns fixes two of them for free: event_kind's
-- and channel_id's own real values sit in the second and third arms, so
-- their first arm is a bare NULL::<type> literal and sqlc infers them
-- nullable correctly. severity's real value sits in the FIRST arm
-- (alert_route_severities.severity, NOT NULL in the schema), which is
-- exactly the case the bug above hits again — a plain `s.severity`
-- there came back non-nullable despite the later arms needing NULL.
-- CASE and COALESCE wrappers were both tried and both still resolved to
-- the underlying column's own NOT NULL catalog type; a self LEFT JOIN
-- back onto the same row (sv, matched on the table's own primary key) is
-- what actually forces it, because join-side nullability is a real SQL
-- property sqlc does honour, independent of the catalog's own NOT NULL
-- on the joined column. sv always matches exactly the row s already
-- found — the join narrows nothing — it exists only to make this
-- column's Go type agree with the other two.
SELECT s.route_id, sv.severity, NULL::text AS event_kind, NULL::uuid AS channel_id
FROM alert_route_severities s
LEFT JOIN alert_route_severities sv ON sv.route_id = s.route_id AND sv.severity = s.severity
WHERE s.org_id = @org_id
UNION ALL
SELECT e.route_id, NULL::text AS severity, e.kind AS event_kind, NULL::uuid AS channel_id
FROM alert_route_events e WHERE e.org_id = @org_id
UNION ALL
SELECT c.route_id, NULL::text AS severity, NULL::text AS event_kind, c.channel_id
FROM alert_route_channels c WHERE c.org_id = @org_id
ORDER BY route_id;

-- name: UndecidedAlertEvents :many
-- The follower's forward pass (spec "The follower"): every event in org
-- with no row in alert_notify_state yet. The anti-join is the whole
-- idempotency mechanism migration 00052's own comment on alert_notify_state
-- explains — alert_events.id is a gen_random_uuid(), not monotonic, so a
-- watermark over `at` could skip an event whose transaction took its
-- timestamp early and committed late; NOT EXISTS has no such gap, because
-- it asks "was this exact id ever decided", not "has time moved past it".
--
-- Joined to alerts and hosts for the subject fields Match (a later task)
-- needs: the design's own "Resolution" section is explicit that severity
-- is "the one on the alerts row at the time the follower processes the
-- event, not a value frozen into the event" — so this reads a.severity
-- live rather than anything carried in ae.payload.
--
-- A cluster alert (backlog 3.133a, migration 00141) has no host: hosts and
-- virt_clusters are both LEFT JOINed, and host_name falls back to the
-- cluster's name — an inner join on hosts would drop every cluster alert's
-- events here without a trace, which is the silent non-delivery the
-- spec's "Cluster alerts" section rules out. standalone_host_id is the one
-- node of a standalone cluster (fix round 1, M5): host and monitoring-group
-- routes covering that node also hear its cluster alerts.
SELECT ae.id AS event_id, ae.alert_id, a.host_id, a.cluster_id,
       COALESCE(h.name, c.name, '')::text AS host_name,
       COALESCE((SELECT sn.host_id FROM virt_nodes sn
         WHERE c.standalone AND sn.org_id = a.org_id AND sn.cluster_id = c.id LIMIT 1),
         '00000000-0000-0000-0000-000000000000')::uuid AS standalone_host_id,
       a.check_key, a.item, a.metric, a.vantage, COALESCE(vh.name, '')::text AS vantage_name,
       a.severity, ae.kind, ae.at, ae.detail
FROM alert_events ae
JOIN alerts a ON a.id = ae.alert_id
LEFT JOIN hosts h ON h.org_id = a.org_id AND h.id = a.host_id
LEFT JOIN virt_clusters c ON c.org_id = a.org_id AND c.id = a.cluster_id
LEFT JOIN hosts vh ON vh.org_id = a.org_id AND vh.id = NULLIF(NULLIF(a.vantage, ''), 'manager')::uuid
--
-- The anti-join names the organization on BOTH sides. Migration 00053
-- made a ledger row whose org_id disagrees with its event's impossible —
-- alert_notify_state (org_id, alert_event_id) is a composite foreign key
-- into alert_events (org_id, id) — but a query that decides whether an
-- alert reaches anybody should not need that constraint to be read
-- correctly: without the predicate, one mismatched row would hide another
-- organization's event from its own forward pass, and the anti-join never
-- offers a decided event again. The same predicate appears on the two
-- statements below, which read the same pairing from the other side.
WHERE ae.org_id = @org_id
  AND NOT EXISTS (
    SELECT 1 FROM alert_notify_state s
    WHERE s.alert_event_id = ae.id AND s.org_id = ae.org_id
  )
ORDER BY ae.at, ae.id
LIMIT @lim;

-- name: HeldAlertEvents :many
-- The follower's catch-up pass: every event the ledger is still HOLDING —
-- 'suppressed' because the host is in maintenance, or 'deferred' because
-- the route's delivery window was shut (migration 00054's fifth state) —
-- whose alert is still open. The two are one working set because they are
-- one behaviour: hold, re-check against a later instant, deliver when the
-- reason has passed. Only the recorded WHY differs, and v0.4b's decision 8
-- is why that why is a stored fact rather than an absence.
--
-- alert_notify_state_pending_idx (migration 00054) is a partial index on
-- (org_id) WHERE state IN ('suppressed', 'deferred') — the predicate below
-- is spelled to match it exactly, because an index whose predicate is
-- narrower than the query's stops being used at all and this pass then
-- scans every decided row the organization has ever accumulated.
-- closed_at IS NULL on alerts is what distinguishes a row this pass should
-- retry from one ExpireClosedHeld below should retire instead — the same
-- alert state, read for two different purposes. Same join and the same
-- live-severity reasoning as UndecidedAlertEvents above.
--
-- s.state travels back with the row so the follower can tell "still held
-- for the same reason, nothing to write" from "held for a DIFFERENT reason
-- now" — an event moves from 'deferred' to 'suppressed' the moment a
-- maintenance window opens over it, and a catch-up pass that wrote nothing
-- whenever the event was still held would leave the stale reason behind.
SELECT ae.id AS event_id, ae.alert_id, a.host_id, a.cluster_id,
       COALESCE(h.name, c.name, '')::text AS host_name,
       COALESCE((SELECT sn.host_id FROM virt_nodes sn
         WHERE c.standalone AND sn.org_id = a.org_id AND sn.cluster_id = c.id LIMIT 1),
         '00000000-0000-0000-0000-000000000000')::uuid AS standalone_host_id,
       a.check_key, a.item, a.metric, a.vantage, COALESCE(vh.name, '')::text AS vantage_name,
       a.severity, ae.kind, ae.at, ae.detail,
       s.state AS ledger_state
FROM alert_notify_state s
JOIN alert_events ae ON ae.id = s.alert_event_id AND ae.org_id = s.org_id
JOIN alerts a ON a.id = ae.alert_id
LEFT JOIN hosts h ON h.org_id = a.org_id AND h.id = a.host_id
LEFT JOIN virt_clusters c ON c.org_id = a.org_id AND c.id = a.cluster_id
LEFT JOIN hosts vh ON vh.org_id = a.org_id AND vh.id = NULLIF(NULLIF(a.vantage, ''), 'manager')::uuid
WHERE s.org_id = @org_id AND s.state IN ('suppressed', 'deferred') AND a.closed_at IS NULL
ORDER BY ae.at, ae.id
LIMIT @lim;

-- name: RecordAlertNotifyState :execrows
-- The one write both passes above share (the design's own "This is
-- decision 4, in the same table rather than as a second mechanism"): the
-- forward pass inserts a fresh row, the catch-up pass turns an existing
-- 'suppressed' row into 'sent'. ON CONFLICT DO UPDATE is what lets one
-- statement serve both — alert_event_id is the table's own primary key,
-- so a conflict can only mean "this event was already decided once",
-- which is exactly the catch-up pass's own case.
--
-- The DO UPDATE names org_id because migration 00053's composite foreign
-- key cannot reach this path: on a conflict the existing row keeps its
-- own org_id, so the key stays satisfied however wrong the caller's is,
-- and the state flips. One tenant could mark another tenant's event sent
-- and the forward pass's anti-join would never offer it again — an alert
-- nobody is ever told about, which is the one outcome this whole design
-- exists to prevent. The statement counts its rows so a write that names
-- the wrong organization fails loudly instead of doing nothing.
--
-- decided_at is the
-- caller's own clock, not now(), the same posture CloseAlert and
-- SweepStaleAlerts already take for their own @now/@closed_at.
INSERT INTO alert_notify_state (org_id, alert_event_id, state, decided_at)
VALUES (@org_id, @alert_event_id, @state, @decided_at)
ON CONFLICT (alert_event_id) DO UPDATE SET state = excluded.state, decided_at = excluded.decided_at
  WHERE alert_notify_state.org_id = excluded.org_id;

-- name: ExpireClosedHeld :execrows
-- "Retiring suppressed rows" (spec "The follower"): a held row whose alert
-- has since closed can never be caught up, because HeldAlertEvents above
-- only ever offers the catch-up pass an open alert. Moving it to 'expired'
-- here is what keeps that pass's own working set bounded by rows genuinely
-- still pending rather than growing with every held event the
-- organization's history ever produced. decided_at is overwritten to @now
-- — the moment of retirement, not the original decision, the same "this
-- column means when this state became true" reading RaiseAlertSeverity's
-- own peak_severity gives its column.
--
-- The predicate covers BOTH held states, exactly like HeldAlertEvents'
-- above. A 'deferred' row left behind here would never be read again by
-- anything — its alert is closed, so the catch-up pass skips it forever —
-- while still sitting in alert_notify_state_pending_idx, which is the one
-- thing this statement exists to prevent happening to 'suppressed'.
--
-- The terminal state is a parameter rather than the literal 'expired',
-- for the same reason RecordAlertNotifyState above takes one: the store
-- passes alertroutes.StateExpired, so that Go constant is the single
-- name for this state rather than a second copy of a string this
-- statement would otherwise own alone and nothing in Go would ever read.
UPDATE alert_notify_state s SET state = @state, decided_at = @now
FROM alert_events ae
JOIN alerts a ON a.id = ae.alert_id
WHERE s.alert_event_id = ae.id AND s.org_id = ae.org_id
  AND s.org_id = @org_id AND s.state IN ('suppressed', 'deferred') AND a.closed_at IS NOT NULL;

-- name: AlertNotifyHoldState :one
-- v0.4c Task 11 ("Why nothing arrived — the hold indicator on an alert"):
-- the worst held state among alert_id's own events, for the alert detail
-- page's own "notification_hold" field — the one place in the GUI that
-- has to answer "why did nothing arrive" without a SQL query, the same
-- fact the ledger has held as a queryable row since v0.4b's decision 8.
--
-- 'suppressed' outranks 'deferred', the same precedence StateDeferred's
-- own doc comment gives the follower itself: a maintenance window is the
-- first thing an operator needs to know, the delivery window second. The
-- CASE/ORDER BY/LIMIT 1 picks it when both are present among the alert's
-- events; COALESCE turns "no held row at all" (nothing suppressed or
-- deferred, or no ledger row yet) into '', never NULL, so this is always
-- exactly one row and the Go side never has to branch on pgx.ErrNoRows
-- the way a bare SELECT ... LIMIT 1 without the aggregate-shaped subquery
-- would require.
--
-- org_id is checked on both the ledger row and, through alert_events'
-- own composite foreign key (migration 00053), implicitly on the event —
-- the same belt-and-suspenders predicate UndecidedAlertEvents/
-- HeldAlertEvents above give their own anti-join, so a caller cannot read
-- another organization's hold state by guessing an alert id.
SELECT COALESCE(
  (SELECT s.state
   FROM alert_notify_state s
   JOIN alert_events ae ON ae.id = s.alert_event_id AND ae.org_id = s.org_id
   WHERE s.org_id = @org_id AND ae.alert_id = @alert_id AND s.state IN ('suppressed', 'deferred')
   ORDER BY CASE s.state WHEN 'suppressed' THEN 0 ELSE 1 END
   LIMIT 1),
  ''
)::text AS hold_state;
