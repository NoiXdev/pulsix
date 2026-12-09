-- name: CreateNotificationChannel :one
INSERT INTO notification_channels (id, org_id, kind, preset, name, config, body_json, enabled, created_by)
VALUES (@id, @org_id, @kind, @preset, @name, @config, @body_json, @enabled, sqlc.narg(created_by))
RETURNING *;

-- name: GetNotificationChannel :one
SELECT * FROM notification_channels WHERE org_id = @org_id AND id = @id;

-- name: ListNotificationChannels :many
SELECT * FROM notification_channels WHERE org_id = @org_id ORDER BY name;

-- name: UpdateNotificationChannel :one
-- No row back means a stale revision or an unknown channel.
UPDATE notification_channels SET name = @name, preset = @preset, config = @config, body_json = @body_json, enabled = @enabled,
  revision = revision + 1, updated_at = now()
WHERE org_id = @org_id AND id = @id AND revision = @revision
RETURNING *;

-- name: DeleteNotificationChannel :execrows
DELETE FROM notification_channels WHERE org_id = @org_id AND id = @id;

-- name: InsertNotificationDelivery :execrows
-- ON CONFLICT: the (org, event, channel) idempotency key — a retried
-- source (a finish retry, a re-decided schedule row) enqueues nothing new.
-- The writer decides when the delivery is due on its own clock
-- (next_attempt_at, at or after created_at, both from that clock), but
-- the claim compares next_attempt_at with the database's clock, which also
-- measures the lease and the retries (backlog 2.80). So the row stores the
-- database's now plus the writer's delay, never the writer's instant: a
-- manager whose clock is off the database's neither delays every message
-- by the skew nor sends a held one early (backlog 2.165 fix round 1). A
-- next_attempt_at before created_at is due at once.
INSERT INTO notification_deliveries (id, org_id, channel_id, event_key, event_kind, payload, status, attempts,
  next_attempt_at, last_error, created_at, sent_at)
VALUES (@id, @org_id, @channel_id, @event_key, @event_kind, @payload, @status, @attempts,
  now() + GREATEST(sqlc.arg(next_attempt_at)::timestamptz - sqlc.arg(created_at)::timestamptz, interval '0'), @last_error, sqlc.arg(created_at), sqlc.narg(sent_at))
ON CONFLICT (org_id, event_key, channel_id) DO NOTHING;

-- name: ListNotificationDeliveries :many
SELECT * FROM notification_deliveries WHERE org_id = @org_id AND channel_id = @channel_id
ORDER BY created_at DESC, id DESC LIMIT @lim;

-- name: GetNotificationDelivery :one
SELECT * FROM notification_deliveries
WHERE org_id = @org_id AND channel_id = @channel_id AND id = @id;

-- name: ResendNotificationDelivery :one
-- Backlog 2.75: puts a FAILED delivery back on the queue with a fresh
-- attempt budget. The status predicate is in the statement, not checked
-- before it, so two operators pressing resend at the same moment cannot
-- both reset a row the dispatcher has meanwhile picked up. No rows means
-- the delivery is gone or is not failed; the caller tells those apart
-- with GetNotificationDelivery, on the error path only.
--
-- pending_recipients is left as it is: after a partial e-mail send it
-- names the addresses still owed the message (backlog 2.74), and a
-- resend owes them the same ones -- not the whole list again.
UPDATE notification_deliveries
SET status = 'pending', attempts = 0, next_attempt_at = now(),
    last_error = '', sent_at = NULL, locked_until = NULL
WHERE org_id = @org_id AND channel_id = @channel_id AND id = @id AND status = 'failed'
RETURNING *;

-- name: ClaimNotificationDeliveries :many
-- The dispatcher's claim: runs on the raw pool without pulsix.org_id
-- (bypass policy), across every organization. SKIP LOCKED lets several
-- managers dispatch without a leader; the lease (locked_until) and the
-- attempts increment are written in the same statement, so a manager that
-- dies mid-send leaves a row that becomes due again once the lease ends.
--
-- attempts < 20 is the backstop for that re-claim path. The real cap lives
-- in Go (notify.MaxAttempts), but it is consulted only when the send
-- returned an error, so a row whose outcome write never landed at all -- a
-- manager that died after the receiver accepted the message, or whose
-- outcome write panicked -- used to be re-claimed forever, re-sending the
-- same message every two minutes. The number is deliberately far above
-- MaxAttempts: this only bounds a loop no Go-side decision ever reaches.
-- FailStuckNotificationDeliveries ends a row that reaches it.
--
-- The lease is written and compared with the DATABASE's clock, not the
-- claiming manager's (backlog 2.80). Every manager has its own wall clock
-- and they drift: a manager running ahead judged another's fresh lease
-- already expired and re-claimed a row that was still being sent,
-- delivering the same message twice. The database is the one clock they
-- all share, so the lease is the one thing that must not be measured
-- anywhere else.
UPDATE notification_deliveries AS d
SET locked_until = now() + @lease::interval, attempts = d.attempts + 1
FROM notification_channels AS c
WHERE c.org_id = d.org_id AND c.id = d.channel_id
  AND d.id IN (
    SELECT p.id FROM notification_deliveries AS p
    WHERE p.status = 'pending' AND p.next_attempt_at <= now()
      AND (p.locked_until IS NULL OR p.locked_until <= now())
      AND p.attempts < 20
    ORDER BY p.next_attempt_at
    LIMIT @lim
    FOR UPDATE SKIP LOCKED
  )
RETURNING d.id, d.org_id, d.channel_id, d.event_key, d.event_kind, d.payload, d.attempts, d.created_at,
  d.pending_recipients,
  c.kind AS channel_kind, c.preset AS channel_preset, c.name AS channel_name, c.config AS channel_config, c.enabled AS channel_enabled;

-- name: CompleteNotificationDelivery :execrows
-- attempts fences a late completion: a manager whose lease ran out and
-- whose row another manager re-claimed changes nothing.
UPDATE notification_deliveries SET status = 'sent', sent_at = @at, locked_until = NULL, last_error = ''
WHERE org_id = @org_id AND id = @id AND attempts = @attempts AND status = 'pending';

-- name: RetryNotificationDelivery :execrows
-- The backoff is a DURATION, measured from the database's clock like the
-- lease above (backlog 2.80). Writing an absolute instant from the
-- claiming manager's clock while the claim compares against the
-- database's would let a manager running behind schedule a retry that is
-- already due the moment it lands.
-- pending_recipients narrows the NEXT attempt to the recipients this one
-- did not reach (backlog 2.74). NULL leaves it as it was -- a webhook, or
-- an e-mail failure that reached nobody in particular, keeps whatever the
-- row already said.
UPDATE notification_deliveries
SET next_attempt_at = now() + @retry_in::interval, locked_until = NULL, last_error = @last_error,
    pending_recipients = COALESCE(sqlc.narg(pending_recipients)::text[], pending_recipients)
WHERE org_id = @org_id AND id = @id AND attempts = @attempts AND status = 'pending';

-- name: FailNotificationDelivery :execrows
-- pending_recipients records what the final attempt still owed, as the
-- retry does, so a resend (2.75) repeats only that (backlog 4.8). NULL
-- leaves it as it was.
UPDATE notification_deliveries SET status = 'failed', locked_until = NULL, last_error = @last_error,
    pending_recipients = COALESCE(sqlc.narg(pending_recipients)::text[], pending_recipients)
WHERE org_id = @org_id AND id = @id AND attempts = @attempts AND status = 'pending';

-- name: FailStuckNotificationDeliveries :execrows
-- The backstop's exit (backlog 2.80). ClaimNotificationDeliveries refuses
-- a row at attempts >= 20, which stops the re-claim loop but leaves the
-- row 'pending' for ever: never claimed again, never failed, and
-- TrimNotificationDeliveries only ever removes finished rows, so it
-- accumulates in the channel's delivery log and reads as a message still
-- on its way. Failing it is the honest end state — the backstop is only
-- reached when the outcome write never landed often enough that nothing
-- can be concluded but that this message is not getting through.
UPDATE notification_deliveries
SET status = 'failed', locked_until = NULL, last_error = @last_error
WHERE status = 'pending' AND attempts >= 20
  AND (locked_until IS NULL OR locked_until <= now())
RETURNING id;

-- name: TrimNotificationDeliveries :exec
-- Keeps the newest 500 finished rows of a channel; pending ones are never
-- trimmed.
DELETE FROM notification_deliveries AS d
WHERE d.org_id = @org_id AND d.channel_id = @channel_id AND d.status <> 'pending'
  AND d.id NOT IN (
    SELECT k.id FROM notification_deliveries AS k
    WHERE k.org_id = @org_id AND k.channel_id = @channel_id AND k.status <> 'pending'
    ORDER BY k.created_at DESC, k.id DESC
    LIMIT @keep
  );

-- name: ListScheduleNotifications :many
SELECT n.channel_id, n.events, c.name AS channel_name, c.kind AS channel_kind
FROM schedule_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.schedule_id = @schedule_id
ORDER BY c.name;

-- name: DeleteScheduleNotifications :exec
DELETE FROM schedule_notifications WHERE org_id = @org_id AND schedule_id = @schedule_id;

-- name: InsertScheduleNotification :exec
INSERT INTO schedule_notifications (org_id, schedule_id, channel_id, events)
VALUES (@org_id, @schedule_id, @channel_id, @events);

-- name: ListOrgScheduleNotifyEvents :many
-- Every (schedule, events) row of the organization, for the schedules list
-- (GUI "Notify" column, backlog 2.73): one query for the whole org rather
-- than one per schedule row, same reasoning 2.94 gives for keeping a list
-- endpoint's per-row work to a single round trip. The caller unions each
-- schedule's rows into its set of distinct categories — a schedule can
-- have several channels, each with its own events, which is why this is
-- :many and not a pre-aggregated array.
SELECT schedule_id, events FROM schedule_notifications WHERE org_id = @org_id;

-- name: NotifyRuleChannels :many
-- The enabled channels a schedule's rules route any of the categories to.
SELECT n.channel_id
FROM schedule_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.schedule_id = @schedule_id AND c.enabled
  AND n.events && @categories::text[]
ORDER BY n.channel_id;

-- name: NotifyScheduleContext :one
-- The names a message carries, read when the event is enqueued.
SELECT o.slug AS org_slug, o.name AS org_name, s.name AS schedule_name, s.template_id, t.name AS template_name
FROM schedules AS s
JOIN organizations AS o ON o.id = s.org_id
JOIN job_templates AS t ON t.org_id = s.org_id AND t.id = s.template_id
WHERE s.org_id = @org_id AND s.id = @schedule_id;

-- name: NotifyFollowUpContext :one
-- The names a follow-up message carries: the chain's root schedule, the
-- follow-up template and the parent template. A template deleted meanwhile
-- reads as an empty name rather than losing the message.
SELECT o.slug AS org_slug, o.name AS org_name, s.name AS schedule_name,
       COALESCE(ft.name, '')::text AS template_name, COALESCE(pt.name, '')::text AS parent_template_name
FROM schedules AS s
JOIN organizations AS o ON o.id = s.org_id
LEFT JOIN job_templates AS ft ON ft.org_id = s.org_id AND ft.id = @template_id
LEFT JOIN job_templates AS pt ON pt.org_id = s.org_id AND pt.id = @parent_template_id
WHERE s.org_id = @org_id AND s.id = @schedule_id;

-- name: NotifyOrgContext :one
SELECT slug, name FROM organizations WHERE id = @org_id;

-- name: GetNotificationDigest :one
SELECT * FROM notification_digests WHERE org_id = @org_id;

-- name: ListNotificationDigestChannels :many
SELECT d.channel_id, c.name AS channel_name, c.kind AS channel_kind
FROM notification_digest_channels AS d
JOIN notification_channels AS c ON c.org_id = d.org_id AND c.id = d.channel_id
WHERE d.org_id = @org_id
ORDER BY c.name;

-- name: UpsertNotificationDigest :one
INSERT INTO notification_digests (org_id, enabled, weekday, at_time, timezone, next_run_at, updated_at)
VALUES (@org_id, @enabled, @weekday, @at_time, @timezone, sqlc.narg(next_run_at), now())
ON CONFLICT (org_id) DO UPDATE SET enabled = EXCLUDED.enabled, weekday = EXCLUDED.weekday,
  at_time = EXCLUDED.at_time, timezone = EXCLUDED.timezone, next_run_at = EXCLUDED.next_run_at, updated_at = now()
RETURNING *;

-- name: DeleteNotificationDigestChannels :exec
DELETE FROM notification_digest_channels WHERE org_id = @org_id;

-- name: InsertNotificationDigestChannel :exec
INSERT INTO notification_digest_channels (org_id, channel_id) VALUES (@org_id, @channel_id);

-- name: LockDueDigests :many
-- The digest ticker's due scan: raw pool, bypass policy, every org, SKIP
-- LOCKED like the schedule ticker. retry_after holds a row whose last
-- attempt failed out of the scan for a while, so a persistently failing
-- organization cannot keep the oldest next_run_at and crowd every
-- healthy one out of the batch (backlog 2.82).
SELECT * FROM notification_digests
WHERE enabled
  AND next_run_at <= @now::timestamptz
  AND (retry_after IS NULL OR retry_after <= @now::timestamptz)
ORDER BY next_run_at
LIMIT @lim
FOR NO KEY UPDATE SKIP LOCKED;

-- name: DigestChannelsForSend :many
SELECT d.channel_id
FROM notification_digest_channels AS d
JOIN notification_channels AS c ON c.org_id = d.org_id AND c.id = d.channel_id
WHERE d.org_id = @org_id AND c.enabled
ORDER BY d.channel_id;

-- name: AdvanceNotificationDigest :exec
-- last_period is the record of what was DELIVERED, so a NULL leaves it
-- as it is: a digest skipped for being more than a day late advances
-- next_run_at like any other, but must not claim to have sent the week
-- it skipped (backlog 2.82).
UPDATE notification_digests
SET next_run_at = @next_run_at,
    last_period = COALESCE(sqlc.narg(last_period)::text, last_period),
    retry_after = NULL
WHERE org_id = @org_id;

-- name: DelayNotificationDigest :exec
-- Holds a digest whose attempt failed out of the due scan until
-- retry_after, so the organizations behind it get their turn (backlog
-- 2.82). next_run_at is untouched: it names the occurrence the message
-- is about, not when to try again.
UPDATE notification_digests SET retry_after = @retry_after
WHERE org_id = @org_id;

-- name: WithdrawHeldNotificationDeliveries :many
-- Takes an event's deliveries that are still waiting back off the queue
-- (backlog 2.117: a run request's announcement held by a delivery window
-- when the request is decided). A row a manager holds a lease on is being
-- sent and stays; the DELETE re-checks the lease after waiting for the
-- claim's row lock, so a row claimed meanwhile is never withdrawn under it.
-- attempts tells a row never tried from one that failed and waits for its
-- retry, which may already have reached somebody.
DELETE FROM notification_deliveries
WHERE org_id = @org_id AND event_key = @event_key AND status = 'pending'
  AND (locked_until IS NULL OR locked_until <= now())
RETURNING channel_id, attempts;

-- name: ListNotificationDeliveryChannels :many
-- The channels an event was queued for, whatever became of each.
SELECT channel_id FROM notification_deliveries
WHERE org_id = @org_id AND event_key = @event_key
ORDER BY channel_id;

-- name: ListTriggerNotifications :many
-- A webhook trigger's rules (backlog 2.72), merged per channel.
SELECT n.channel_id, n.events, c.name AS channel_name, c.kind AS channel_kind
FROM trigger_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.trigger_id = @trigger_id
ORDER BY c.name;

-- name: DeleteTriggerNotifications :exec
DELETE FROM trigger_notifications WHERE org_id = @org_id AND trigger_id = @trigger_id;

-- name: InsertTriggerNotification :exec
INSERT INTO trigger_notifications (org_id, trigger_id, channel_id, events)
VALUES (@org_id, @trigger_id, @channel_id, @events);

-- name: ListTemplateNotifications :many
-- A job template's notification rules (backlog 2.72, 2.157), merged per channel, each with its
-- scope: runs is manual (manual runs only) or all (every run of the template).
SELECT n.channel_id, n.events, n.runs, c.name AS channel_name, c.kind AS channel_kind
FROM template_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.template_id = @template_id
ORDER BY c.name;

-- name: DeleteTemplateNotifications :exec
DELETE FROM template_notifications WHERE org_id = @org_id AND template_id = @template_id;

-- name: InsertTemplateNotification :exec
INSERT INTO template_notifications (org_id, template_id, channel_id, events, runs)
VALUES (@org_id, @template_id, @channel_id, @events, @runs);

-- name: NotifyTriggerRuleChannels :many
-- The enabled channels a trigger's rules route any of the categories to.
SELECT n.channel_id
FROM trigger_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.trigger_id = @trigger_id AND c.enabled
  AND n.events && @categories::text[]
ORDER BY n.channel_id;

-- name: NotifyTemplateRuleChannels :many
-- The enabled channels a template's rules route any of the categories to.
SELECT n.channel_id
FROM template_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.template_id = @template_id AND c.enabled
  AND n.events && @categories::text[]
ORDER BY n.channel_id;

-- name: NotifyTemplateAllRunsRuleChannels :many
-- The enabled channels a template's all-runs rules route any of the categories to.
SELECT n.channel_id
FROM template_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND n.template_id = @template_id AND n.runs = 'all' AND c.enabled
  AND n.events && @categories::text[]
ORDER BY n.channel_id;

-- name: NotifyOrgRunRuleChannels :many
-- The enabled channels the organization's run rules route any of the categories to.
SELECT n.channel_id
FROM org_run_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id AND c.enabled
  AND n.events && @categories::text[]
ORDER BY n.channel_id;

-- name: ListOrgRunNotifications :many
-- The organization's rules for every run (backlog 2.157), merged per channel.
SELECT n.channel_id, n.events, c.name AS channel_name, c.kind AS channel_kind
FROM org_run_notifications AS n
JOIN notification_channels AS c ON c.org_id = n.org_id AND c.id = n.channel_id
WHERE n.org_id = @org_id
ORDER BY c.name;

-- name: DeleteOrgRunNotifications :exec
DELETE FROM org_run_notifications WHERE org_id = @org_id;

-- name: InsertOrgRunNotification :exec
INSERT INTO org_run_notifications (org_id, channel_id, events)
VALUES (@org_id, @channel_id, @events);

-- name: NotifyTriggerContext :one
-- The names a message about a trigger's run carries: the trigger, the run's
-- template and, for a follow-up, its parent template. A template deleted
-- meanwhile reads as an empty name rather than losing the message; a
-- trigger deleted meanwhile is no row.
SELECT o.slug AS org_slug, o.name AS org_name, tr.name AS trigger_name,
       COALESCE(t.name, '')::text AS template_name, COALESCE(pt.name, '')::text AS parent_template_name
FROM job_triggers AS tr
JOIN organizations AS o ON o.id = tr.org_id
LEFT JOIN job_templates AS t ON t.org_id = tr.org_id AND t.id = @template_id
LEFT JOIN job_templates AS pt ON pt.org_id = tr.org_id AND pt.id = @parent_template_id
WHERE tr.org_id = @org_id AND tr.id = @trigger_id;

-- name: NotifyTemplateContext :one
-- The names a message about a manual run carries: the run's template and,
-- for a follow-up, its parent template, read through the template whose
-- rules apply (the chain's root); that one deleted meanwhile is no row.
SELECT o.slug AS org_slug, o.name AS org_name,
       COALESCE(t.name, '')::text AS template_name, COALESCE(pt.name, '')::text AS parent_template_name
FROM job_templates AS rt
JOIN organizations AS o ON o.id = rt.org_id
LEFT JOIN job_templates AS t ON t.org_id = rt.org_id AND t.id = @template_id
LEFT JOIN job_templates AS pt ON pt.org_id = rt.org_id AND pt.id = @parent_template_id
WHERE rt.org_id = @org_id AND rt.id = @owner_template_id;
