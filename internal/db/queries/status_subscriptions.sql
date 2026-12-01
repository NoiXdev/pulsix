-- Visitor e-mail subscriptions of status pages (backlog 5.8; migration
-- 00166; plan 2026-12-01-status-pages-5C-3-subscriptions). The admin side
-- runs scoped to the page's organization; the public side, the round and
-- the dispatcher read across organizations, like the custom domains'.

-- name: GetStatusSubsPage :one
SELECT id, name, slug, published, subscriptions_enabled, privacy_url
FROM status_pages WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: SetStatusPageSubscriptions :execrows
UPDATE status_pages SET subscriptions_enabled = sqlc.arg(enabled), privacy_url = sqlc.arg(privacy_url), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: CountStatusPageSubscribers :one
SELECT count(*) FILTER (WHERE confirmed_at IS NOT NULL)::integer AS confirmed,
       count(*) FILTER (WHERE confirmed_at IS NULL)::integer AS pending
FROM status_page_subscribers WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: ListStatusPageSubscribers :many
SELECT id, email, created_at, confirmed_at FROM status_page_subscribers
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id)
ORDER BY created_at DESC, id
LIMIT sqlc.arg(max_rows);

-- name: DeleteStatusPageSubscriber :execrows
DELETE FROM status_page_subscribers WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND id = sqlc.arg(id);

-- name: SubscribablePageBySlug :one
-- A published page with the switch on, by its slug, across organizations.
SELECT org_id, id FROM status_pages
WHERE slug = sqlc.arg(slug) AND published AND subscriptions_enabled;

-- name: SubscribablePageByDomain :one
-- The same by the verified custom domain that serves page_id (plan 5C-2 R9).
SELECT p.org_id, p.id FROM status_page_domains d
JOIN status_pages p ON p.org_id = d.org_id AND p.id = d.page_id
WHERE d.domain = sqlc.arg(domain) AND d.page_id = sqlc.arg(page_id) AND d.verified_at IS NOT NULL
  AND p.published AND p.subscriptions_enabled;

-- name: LockStatusPageSubscriber :one
SELECT id, confirmed_at, confirm_sent_at FROM status_page_subscribers
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id) AND lower(email) = lower(sqlc.arg(email)::text)
FOR UPDATE;

-- name: InsertStatusPageSubscriber :execrows
-- A new pending address; 0 rows when a concurrent request inserted it.
INSERT INTO status_page_subscribers (org_id, page_id, id, email, nonce, confirm_hash, unsubscribe_hash, created_at, confirm_sent_at, expires_at)
VALUES (sqlc.arg(org_id), sqlc.arg(page_id), sqlc.arg(id), sqlc.arg(email), sqlc.arg(nonce), sqlc.arg(confirm_hash),
        sqlc.arg(unsubscribe_hash), sqlc.arg(now), sqlc.arg(now), sqlc.arg(expires_at))
ON CONFLICT (page_id, lower(email)) DO NOTHING;

-- name: RenewStatusPageSubscriber :execrows
-- A new confirmation link for a pending address (plan R4): the old one stops working.
UPDATE status_page_subscribers SET nonce = sqlc.arg(nonce), confirm_hash = sqlc.arg(confirm_hash),
  confirm_sent_at = sqlc.arg(now), expires_at = sqlc.arg(expires_at)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND confirmed_at IS NULL;

-- name: DropUnsentConfirmMails :exec
-- Every pending confirmation mail no manager is sending right now, unsent
-- or waiting for a retry (fix round 1, M3): the new one replaces them.
DELETE FROM status_page_mails
WHERE org_id = sqlc.arg(org_id) AND subscriber_id = sqlc.arg(subscriber_id) AND kind = 'confirm'
  AND status = 'pending' AND (locked_until IS NULL OR locked_until <= now());

-- name: InsertStatusPageConfirmMail :exec
INSERT INTO status_page_mails (id, org_id, subscriber_id, kind, due_at)
VALUES (sqlc.arg(id), sqlc.arg(org_id), sqlc.arg(subscriber_id), 'confirm', now());

-- name: FindStatusSubscriberByConfirmHash :one
SELECT s.org_id, s.id, s.confirm_hash, s.expires_at, p.name AS page_name
FROM status_page_subscribers s
JOIN status_pages p ON p.org_id = s.org_id AND p.id = s.page_id
WHERE s.confirm_hash = sqlc.arg(hash);

-- name: ConfirmStatusPageSubscriber :execrows
-- Single use (plan R5): the hash goes with the confirmation. confirmed_at
-- is the database's clock, like the events it is compared with (fix round
-- 2).
UPDATE status_page_subscribers SET confirmed_at = now(), confirm_hash = NULL, expires_at = NULL
WHERE id = sqlc.arg(id) AND confirm_hash = sqlc.arg(hash) AND confirmed_at IS NULL AND expires_at > sqlc.arg(now);

-- name: FindStatusSubscriberByUnsubscribeHash :one
SELECT id, unsubscribe_hash FROM status_page_subscribers WHERE unsubscribe_hash = sqlc.arg(hash);

-- name: DeleteStatusSubscriberByID :execrows
DELETE FROM status_page_subscribers WHERE id = sqlc.arg(id);

-- name: ListSubscribedStatusPages :many
-- The round's pages (plan R11): published, with the switch on, and since
-- when (fix round 1, M2).
SELECT org_id, id, subscriptions_since::timestamptz AS since FROM status_pages
WHERE published AND subscriptions_enabled AND subscriptions_since IS NOT NULL ORDER BY org_id, id;

-- name: PendingIncidentEvents :many
-- Incident updates since since on subscribed pages that the round has not
-- fanned out yet (plan R11), oldest first: only those recorded after the
-- page could send and after the incident was linked to it (fix round 1,
-- M2), all on the database's clock (fix round 2).
SELECT ip.org_id, ip.page_id, u.incident_id, u.id AS update_id, u.recorded_at
FROM incident_updates u
JOIN incident_pages ip ON ip.org_id = u.org_id AND ip.incident_id = u.incident_id
JOIN status_pages p ON p.org_id = ip.org_id AND p.id = ip.page_id
WHERE u.created_at > sqlc.arg(since) AND p.published AND p.subscriptions_enabled
  AND u.recorded_at >= p.subscriptions_since AND u.recorded_at >= ip.created_at
  AND NOT EXISTS (SELECT 1 FROM status_page_mail_events e
                  WHERE e.page_id = ip.page_id AND e.event_key = 'u:' || u.id::text)
ORDER BY u.created_at, u.id
LIMIT sqlc.arg(max_rows);

-- name: FanOutIncidentUpdate :exec
-- Records the update as fanned out for the page and gives every subscriber
-- confirmed by its time a mail, joining the subscriber's unclaimed mail of
-- the incident if there is one (plan R11, R12). Nothing when the event was
-- recorded already.
WITH rec AS (
  INSERT INTO status_page_mail_events (org_id, page_id, event_key)
  VALUES (sqlc.arg(org_id), sqlc.arg(page_id), 'u:' || sqlc.arg(update_id)::uuid::text)
  ON CONFLICT DO NOTHING
  RETURNING 1
)
INSERT INTO status_page_mails (id, org_id, subscriber_id, kind, ref_id, update_ids, due_at)
SELECT gen_random_uuid(), s.org_id, s.id, 'incident', sqlc.arg(incident_id)::uuid, ARRAY[sqlc.arg(update_id)::uuid], now() + sqlc.arg(delay)::interval
FROM status_page_subscribers s
WHERE s.org_id = sqlc.arg(org_id) AND s.page_id = sqlc.arg(page_id)
  AND s.confirmed_at IS NOT NULL AND s.confirmed_at <= sqlc.arg(event_at)
  AND EXISTS (SELECT 1 FROM rec)
ON CONFLICT (subscriber_id, kind, ref_id) WHERE status = 'pending' AND attempts = 0 AND ref_id IS NOT NULL
DO UPDATE SET update_ids = CASE WHEN sqlc.arg(update_id)::uuid = ANY(status_page_mails.update_ids)
  THEN status_page_mails.update_ids ELSE status_page_mails.update_ids || sqlc.arg(update_id)::uuid END;

-- name: ListStatusPageAnnounced :many
SELECT window_id, fingerprint, started_for FROM status_page_announced
WHERE org_id = sqlc.arg(org_id) AND page_id = sqlc.arg(page_id);

-- name: FanOutAnnouncement :exec
-- Records what the round saw of an announcement and, unless what is empty,
-- gives every confirmed subscriber a mail, joining the subscriber's
-- unclaimed mail of the window with the stronger of the two events (plan
-- R10, R12: started > announced > changed).
WITH rec AS (
  INSERT INTO status_page_announced (org_id, page_id, window_id, fingerprint, started_for, updated_at)
  VALUES (sqlc.arg(org_id), sqlc.arg(page_id), sqlc.arg(window_id), sqlc.arg(fingerprint), sqlc.narg(started_for), now())
  ON CONFLICT (page_id, window_id) DO UPDATE SET fingerprint = EXCLUDED.fingerprint,
    started_for = EXCLUDED.started_for, updated_at = EXCLUDED.updated_at
  RETURNING 1
)
INSERT INTO status_page_mails (id, org_id, subscriber_id, kind, ref_id, what, due_at)
SELECT gen_random_uuid(), s.org_id, s.id, 'maintenance', sqlc.arg(window_id)::uuid, sqlc.arg(what)::text, now() + sqlc.arg(delay)::interval
FROM status_page_subscribers s
WHERE s.org_id = sqlc.arg(org_id) AND s.page_id = sqlc.arg(page_id) AND s.confirmed_at IS NOT NULL
  AND sqlc.arg(what)::text <> '' AND EXISTS (SELECT 1 FROM rec)
ON CONFLICT (subscriber_id, kind, ref_id) WHERE status = 'pending' AND attempts = 0 AND ref_id IS NOT NULL
DO UPDATE SET what = CASE
  WHEN 'started' IN (status_page_mails.what, EXCLUDED.what) THEN 'started'
  WHEN 'announced' IN (status_page_mails.what, EXCLUDED.what) THEN 'announced'
  ELSE 'changed' END;

-- name: DeleteExpiredStatusSubscribers :execrows
DELETE FROM status_page_subscribers WHERE confirmed_at IS NULL AND expires_at <= sqlc.arg(now);

-- name: PruneStatusPageMails :execrows
DELETE FROM status_page_mails WHERE status <> 'pending' AND finished_at < sqlc.arg(before);

-- name: PruneStatusPageMailEvents :execrows
DELETE FROM status_page_mail_events WHERE created_at < sqlc.arg(before);

-- name: ClaimStatusPageMails :many
-- The dispatcher's claim, the personal mail queue's shape (plan R1).
UPDATE status_page_mails AS m
SET locked_until = now() + sqlc.arg(lease)::interval, attempts = m.attempts + 1
WHERE m.id IN (
    SELECT p.id FROM status_page_mails AS p
    WHERE p.status = 'pending' AND p.due_at <= now()
      AND (p.locked_until IS NULL OR p.locked_until <= now())
      AND p.attempts < 20
    ORDER BY p.due_at
    LIMIT sqlc.arg(lim)
    FOR UPDATE SKIP LOCKED
  )
RETURNING m.id, m.org_id, m.subscriber_id, m.kind, m.ref_id, m.what, m.update_ids, m.attempts;

-- name: StatusPageMailContext :one
-- Who a mail goes to and the page it is about, read when it is sent.
SELECT s.email, s.nonce, s.confirmed_at, s.unsubscribe_hash, s.page_id, p.name AS page_name, p.slug, p.language, p.timezone,
       p.published, p.subscriptions_enabled
FROM status_page_subscribers s
JOIN status_pages p ON p.org_id = s.org_id AND p.id = s.page_id
WHERE s.org_id = sqlc.arg(org_id) AND s.id = sqlc.arg(subscriber_id);

-- name: RekeyStatusSubscriber :exec
-- The unsubscribe link's hash under the current key (plan R2): after a
-- master key change the next mail's link works again.
UPDATE status_page_subscribers SET unsubscribe_hash = sqlc.arg(hash)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: StatusMailIncident :one
SELECT i.title, i.status, i.impact,
       EXISTS (SELECT 1 FROM incident_pages ip WHERE ip.org_id = i.org_id AND ip.incident_id = i.id AND ip.page_id = sqlc.arg(page_id))::boolean AS on_page
FROM incidents i WHERE i.org_id = sqlc.arg(org_id) AND i.id = sqlc.arg(id);

-- name: StatusMailIncidentUpdates :many
SELECT id, status, body, created_at FROM incident_updates
WHERE org_id = sqlc.arg(org_id) AND incident_id = sqlc.arg(incident_id) AND id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(max_rows);

-- name: CompleteStatusPageMail :execrows
UPDATE status_page_mails SET status = 'sent', finished_at = now(), locked_until = NULL, last_error = ''
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts) AND status = 'pending';

-- name: RetryStatusPageMail :execrows
UPDATE status_page_mails SET due_at = now() + sqlc.arg(retry_in)::interval, locked_until = NULL, last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts) AND status = 'pending';

-- name: EndStatusPageMail :execrows
UPDATE status_page_mails SET status = sqlc.arg(status), finished_at = now(), locked_until = NULL, last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts) AND status = 'pending';

-- name: FailStuckStatusPageMails :execrows
UPDATE status_page_mails
SET status = 'failed', finished_at = now(), locked_until = NULL, last_error = sqlc.arg(last_error)
WHERE status = 'pending' AND attempts >= 20 AND (locked_until IS NULL OR locked_until <= now());
