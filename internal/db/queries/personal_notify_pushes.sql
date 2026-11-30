-- Personal browser push (backlog 4.44c): the personal push queue and log
-- (personal_notify_pushes, 00159), the mail queue's twin
-- (personal_notify_mails.sql), keyed by browser rather than by person.

-- name: GrowPendingPersonalPushes :many
-- A burst's further notices join the browser's pending summary while
-- nobody has claimed it (plan R7, 4.44b R5).
UPDATE personal_notify_pushes p
SET count = p.count + v.added
FROM (SELECT unnest(@subscription_ids::uuid[]) AS subscription_id, unnest(@events::text[]) AS event,
             unnest(@added::int[]) AS added) AS v
WHERE p.org_id = @org_id AND p.subscription_id = v.subscription_id AND p.event = v.event
  AND p.summary AND p.status = 'pending' AND p.attempts = 0 AND p.locked_until IS NULL
RETURNING p.subscription_id, p.event;

-- name: LatestPersonalPushDue :many
-- Per browser and event, when the newest push within the burst window was
-- or is due, on the database clock; a retry scheduled later counts as due
-- now.
SELECT subscription_id, event, max(LEAST(due_at, now()))::timestamptz AS due_at
FROM personal_notify_pushes
WHERE org_id = @org_id AND subscription_id = ANY(@subscription_ids::uuid[]) AND due_at > now() - @burst_window::interval
GROUP BY subscription_id, event;

-- name: InsertPersonalPushes :exec
INSERT INTO personal_notify_pushes (id, org_id, user_id, subscription_id, event, summary, count, subject, link, host_id, due_at)
SELECT v.id, @org_id, v.user_id, v.subscription_id, v.event, v.summary, v.count, v.subject::jsonb, v.link,
       NULLIF(v.host_id, '00000000-0000-0000-0000-000000000000'::uuid), GREATEST(now(), v.not_before)
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@user_ids::uuid[]) AS user_id,
             unnest(@subscription_ids::uuid[]) AS subscription_id, unnest(@events::text[]) AS event,
             unnest(@host_ids::uuid[]) AS host_id,
             unnest(@summaries::bool[]) AS summary, unnest(@counts::int[]) AS count,
             unnest(@subjects::text[]) AS subject, unnest(@links::text[]) AS link,
             unnest(@not_befores::timestamptz[]) AS not_before) AS v;

-- name: ClaimPersonalPushes :many
-- The push dispatcher's claim, the mail claim's shape, with the browser
-- it goes to (plan R8).
UPDATE personal_notify_pushes AS p
SET locked_until = now() + @lease::interval, attempts = p.attempts + 1
FROM push_subscriptions s
WHERE s.id = p.subscription_id AND p.id IN (
    SELECT q.id FROM personal_notify_pushes AS q
    WHERE q.status = 'pending' AND q.due_at <= now()
      AND (q.locked_until IS NULL OR q.locked_until <= now())
      AND q.attempts < 20
    ORDER BY q.due_at
    LIMIT @lim
    FOR UPDATE SKIP LOCKED
  )
RETURNING p.id, p.org_id, p.user_id, p.subscription_id, p.event, p.summary, p.count, p.subject, p.link, p.host_id, p.attempts,
          s.endpoint, s.p256dh, s.auth;

-- name: CompletePersonalPush :execrows
UPDATE personal_notify_pushes
SET status = 'sent', finished_at = now(), locked_until = NULL, last_error = '', push_text = @push_text
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: RetryPersonalPush :execrows
UPDATE personal_notify_pushes
SET due_at = now() + @retry_in::interval, locked_until = NULL, last_error = @last_error, push_text = @push_text
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: EndPersonalPush :execrows
UPDATE personal_notify_pushes
SET status = @status, finished_at = now(), locked_until = NULL, last_error = @last_error, push_text = @push_text
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: FailStuckPersonalPushes :execrows
UPDATE personal_notify_pushes
SET status = 'failed', finished_at = now(), locked_until = NULL, last_error = @last_error
WHERE status = 'pending' AND attempts >= 20
  AND (locked_until IS NULL OR locked_until <= now());

-- name: ListPersonalPushes :many
-- The person's own push log (plan R18), the mail log's filter: only the
-- (organization, event) pairs the person's current role or extras allow.
SELECT p.id, p.org_id, o.name AS org_name, p.event, p.summary, p.count, p.subject, p.status, p.push_text,
       p.created_at, p.finished_at, s.browser, s.system
FROM personal_notify_pushes p
JOIN organizations o ON o.id = p.org_id
JOIN push_subscriptions s ON s.id = p.subscription_id
JOIN (SELECT unnest(@org_ids::uuid[]) AS org_id, unnest(@events::text[]) AS event) AS a
  ON a.org_id = p.org_id AND a.event = p.event
WHERE p.user_id = @user_id
ORDER BY p.created_at DESC, p.id DESC
LIMIT @lim;

-- name: ReapPersonalPushes :execrows
-- Thirty days, pending rows included: a push that could not be sent in
-- that time (push turned off meanwhile) is not worth sending.
DELETE FROM personal_notify_pushes WHERE created_at < @before;
