-- Personal e-mail (backlog 4.44b): the personal mail queue and log
-- (personal_notify_mails, 00158).

-- name: GrowPendingPersonalMails :many
-- A burst's further notices join the key's pending summary while nobody
-- has claimed it (plan R5). A claim that commits first sets attempts and
-- the lease, so this finds nothing and the pass starts a new summary; a
-- summary grown here stays row-locked by the pass's transaction until it
-- commits, so the claim's SKIP LOCKED passes it by until then.
UPDATE personal_notify_mails m
SET count = m.count + v.added
FROM (SELECT unnest(@user_ids::uuid[]) AS user_id, unnest(@events::text[]) AS event,
             unnest(@added::int[]) AS added) AS v
WHERE m.org_id = @org_id AND m.user_id = v.user_id AND m.event = v.event
  AND m.summary AND m.status = 'pending' AND m.attempts = 0 AND m.locked_until IS NULL
RETURNING m.user_id, m.event;

-- name: LatestPersonalMailDue :many
-- Per person and event, when the newest mail within the burst window was
-- or is due, on the database clock; a retry scheduled later counts as due
-- now, so a failing mail does not push a burst's summary behind it.
SELECT user_id, event, max(LEAST(due_at, now()))::timestamptz AS due_at
FROM personal_notify_mails
WHERE org_id = @org_id AND user_id = ANY(@user_ids::uuid[]) AND due_at > now() - @burst_window::interval
GROUP BY user_id, event;

-- name: InsertPersonalMails :exec
-- Mails in one statement; each is due at the later of now and its
-- not_before (a held summary's; the zero time for "at once").
-- A uuid.Nil host is none.
INSERT INTO personal_notify_mails (id, org_id, user_id, event, summary, count, subject, link, host_id, due_at)
SELECT v.id, @org_id, v.user_id, v.event, v.summary, v.count, v.subject::jsonb, v.link,
       NULLIF(v.host_id, '00000000-0000-0000-0000-000000000000'::uuid), GREATEST(now(), v.not_before)
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@user_ids::uuid[]) AS user_id, unnest(@events::text[]) AS event,
             unnest(@host_ids::uuid[]) AS host_id,
             unnest(@summaries::bool[]) AS summary, unnest(@counts::int[]) AS count,
             unnest(@subjects::text[]) AS subject, unnest(@links::text[]) AS link,
             unnest(@not_befores::timestamptz[]) AS not_before) AS v;

-- name: ClaimPersonalMails :many
-- The mail dispatcher's claim, the outbox's shape (ClaimNotificationDeliveries):
-- raw pool, every organization, SKIP LOCKED plus a lease on the database
-- clock (2.80), attempts counted here, a backstop at 20 attempts that
-- FailStuckPersonalMails ends.
UPDATE personal_notify_mails AS m
SET locked_until = now() + @lease::interval, attempts = m.attempts + 1
WHERE m.id IN (
    SELECT p.id FROM personal_notify_mails AS p
    WHERE p.status = 'pending' AND p.due_at <= now()
      AND (p.locked_until IS NULL OR p.locked_until <= now())
      AND p.attempts < 20
    ORDER BY p.due_at
    LIMIT @lim
    FOR UPDATE SKIP LOCKED
  )
RETURNING m.id, m.org_id, m.user_id, m.event, m.summary, m.count, m.subject, m.link, m.host_id, m.attempts;

-- name: PersonalMailRecipient :one
-- Who a mail goes to and whether they may still get it (plan R7): the
-- account's address and language, the installation's default language,
-- the organization's name and slug, the membership's role and extras.
SELECT u.email, u.locale, (u.disabled_at IS NULL)::boolean AS active,
  coalesce((SELECT s.value #>> '{}' FROM instance_settings s WHERE s.key = 'default_locale'), '')::text AS default_locale,
  o.name AS org_name, o.slug AS org_slug, m.role::text AS role,
  COALESCE((SELECT array_agg(p.permission ORDER BY p.permission)
            FROM org_member_permissions p
            WHERE p.org_id = m.org_id AND p.user_id = m.user_id), '{}')::text[] AS extra_permissions
FROM org_memberships m
JOIN users u ON u.id = m.user_id
JOIN organizations o ON o.id = m.org_id
WHERE m.org_id = @org_id AND m.user_id = @user_id;

-- name: CompletePersonalMail :execrows
-- attempts fences a late outcome, as the outbox's does.
UPDATE personal_notify_mails
SET status = 'sent', finished_at = now(), locked_until = NULL, last_error = '', mail_subject = @mail_subject
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: RetryPersonalMail :execrows
UPDATE personal_notify_mails
SET due_at = now() + @retry_in::interval, locked_until = NULL, last_error = @last_error, mail_subject = @mail_subject
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: EndPersonalMail :execrows
-- failed after the last attempt or a permanent error; skipped when the
-- person may no longer see the event; cancelled when the person's e-mail
-- cell no longer wants it.
UPDATE personal_notify_mails
SET status = @status, finished_at = now(), locked_until = NULL, last_error = @last_error, mail_subject = @mail_subject
WHERE id = @id AND attempts = @attempts AND status = 'pending';

-- name: FailStuckPersonalMails :execrows
UPDATE personal_notify_mails
SET status = 'failed', finished_at = now(), locked_until = NULL, last_error = @last_error
WHERE status = 'pending' AND attempts >= 20
  AND (locked_until IS NULL OR locked_until <= now());

-- name: ListPersonalMails :many
-- The person's own log (plan R9), newest first, with what renders a
-- subject for a mail not sent yet, limited to the (organization, event)
-- pairs the person's current role or extras allow (fix round 1, F1, as
-- the bell, 4.44a R11).
SELECT m.id, m.org_id, o.name AS org_name, m.event, m.summary, m.count, m.subject, m.status, m.mail_subject,
       m.created_at, m.finished_at
FROM personal_notify_mails m
JOIN organizations o ON o.id = m.org_id
JOIN (SELECT unnest(@org_ids::uuid[]) AS org_id, unnest(@events::text[]) AS event) AS a
  ON a.org_id = m.org_id AND a.event = m.event
WHERE m.user_id = @user_id
ORDER BY m.created_at DESC, m.id DESC
LIMIT @lim;

-- name: PersonalMailLanguage :one
-- The person's language setting and the installation's default.
SELECT u.locale,
  coalesce((SELECT s.value #>> '{}' FROM instance_settings s WHERE s.key = 'default_locale'), '')::text AS default_locale
FROM users u WHERE u.id = @user_id;

-- name: ReapPersonalMails :execrows
DELETE FROM personal_notify_mails WHERE created_at < @before AND status <> 'pending';
