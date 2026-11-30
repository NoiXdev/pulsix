-- Personal notifications (backlog 4.44a, migration 00156): the matrix's
-- cells, the in-app items, the personal alert pass's ledger, the told
-- persons and the queue of the other sources.

-- name: ListPersonalNotifyPrefsForUser :many
-- Every cell that can decide for one person: the installation layer, the
-- person's own layers, and the defaults of the organizations the person
-- belongs to. Run unscoped (the person-layer rows have no organization).
SELECT p.layer, p.org_id, p.user_id, p.group_id, p.event, p.kind, p.enabled
FROM personal_notify_prefs p
WHERE p.layer = 'installation'
   OR p.user_id = @user_id::uuid
   OR (p.layer = 'org' AND p.org_id IN (SELECT m.org_id FROM org_memberships m WHERE m.user_id = @user_id::uuid));

-- name: ListPersonalNotifyPrefsForOrg :many
-- Every cell that can decide for an organization's members: the
-- installation layer, the organization's defaults and person×org /
-- person×group cells, and its members' person-layer cells.
SELECT p.layer, p.org_id, p.user_id, p.group_id, p.event, p.kind, p.enabled
FROM personal_notify_prefs p
WHERE p.layer = 'installation'
   OR p.org_id = @org_id::uuid
   OR (p.layer = 'user' AND p.user_id IN (SELECT m.user_id FROM org_memberships m WHERE m.org_id = @org_id::uuid));

-- name: UpsertPersonalNotifyPref :exec
INSERT INTO personal_notify_prefs (layer, org_id, user_id, group_id, event, kind, enabled)
VALUES (@layer, sqlc.narg(org_id), sqlc.narg(user_id), sqlc.narg(group_id), @event, @kind, @enabled)
ON CONFLICT (layer, org_id, user_id, group_id, event, kind)
DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now();

-- name: SeedPersonalNotifyInstallation :exec
-- An installation default the manager writes at start when it is missing;
-- a stored one keeps its value.
INSERT INTO personal_notify_prefs (layer, event, kind, enabled)
VALUES ('installation', @event, @kind, @enabled)
ON CONFLICT (layer, org_id, user_id, group_id, event, kind) DO NOTHING;

-- name: DeletePersonalNotifyPref :exec
DELETE FROM personal_notify_prefs
WHERE layer = @layer
  AND org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
  AND user_id IS NOT DISTINCT FROM sqlc.narg(user_id)::uuid
  AND group_id IS NOT DISTINCT FROM sqlc.narg(group_id)::uuid
  AND event = @event AND kind = @kind;

-- name: ListPersonalNotifyMemberships :many
-- The person's organizations with role and extra permissions, for the
-- settings document and the bell's permission filter.
SELECT m.org_id, o.slug, o.name, m.role::text AS role,
       COALESCE((SELECT array_agg(p.permission ORDER BY p.permission)
                 FROM org_member_permissions p
                 WHERE p.org_id = m.org_id AND p.user_id = m.user_id), '{}')::text[] AS extra_permissions
FROM org_memberships m JOIN organizations o ON o.id = m.org_id
WHERE m.user_id = @user_id
ORDER BY o.name, o.id;

-- name: ListPersonalNotifyGroups :many
SELECT id, org_id, name, priority FROM monitoring_groups
WHERE org_id = ANY(@org_ids::uuid[])
ORDER BY org_id, priority DESC, name, id;

-- name: GetPersonalNotifyGroup :one
SELECT id, org_id, name, priority FROM monitoring_groups WHERE org_id = @org_id AND id = @id;

-- name: ListPersonalNotifyRecipients :many
-- An organization's members who can be told anything: active accounts,
-- with role and extra permissions (the fan-out decides per event).
SELECT m.user_id, m.role::text AS role,
       COALESCE((SELECT array_agg(p.permission ORDER BY p.permission)
                 FROM org_member_permissions p
                 WHERE p.org_id = m.org_id AND p.user_id = m.user_id), '{}')::text[] AS extra_permissions
FROM org_memberships m JOIN users u ON u.id = m.user_id
WHERE m.org_id = @org_id AND u.disabled_at IS NULL
ORDER BY m.user_id;

-- name: UndecidedPersonalAlertEvents :many
-- The pass's forward set: events of the lookback with no ledger row, the
-- route follower's anti-join (UndecidedAlertEvents) bounded by
-- recorded_at so history written before migration 00156 is never read.
SELECT ae.id AS event_id, ae.alert_id, ae.kind
FROM alert_events ae
WHERE ae.org_id = @org_id AND ae.recorded_at >= @since::timestamptz
  AND NOT EXISTS (SELECT 1 FROM personal_notify_alert_state s
                  WHERE s.alert_event_id = ae.id AND s.org_id = ae.org_id)
ORDER BY ae.recorded_at, ae.at, ae.id
LIMIT @lim;

-- name: ExpirePersonalAlertHeld :execrows
-- A held announcement whose alert closed can never go out.
UPDATE personal_notify_alert_state s SET state = 'expired', decided_at = @now
FROM alert_events ae JOIN alerts a ON a.org_id = ae.org_id AND a.id = ae.alert_id
WHERE s.org_id = @org_id AND s.state = 'held'
  AND ae.id = s.alert_event_id AND ae.org_id = s.org_id AND a.closed_at IS NOT NULL;

-- name: EnqueuePersonalRunFailed :exec
-- A failed run's notice, named by its template when it has one.
INSERT INTO personal_notify_queue (org_id, event, subject, link)
SELECT @org_id, 'run_failed',
       jsonb_strip_nulls(jsonb_build_object('template',
         (SELECT t.name FROM job_templates t WHERE t.org_id = @org_id AND t.id = sqlc.narg(template_id)::uuid))),
       @link;

-- name: InsertPersonalAlertTold :exec
INSERT INTO personal_notify_alert_told (org_id, alert_id, user_id)
SELECT @org_id, @alert_id, unnest(@user_ids::uuid[])
ON CONFLICT (alert_id, user_id) DO NOTHING;

-- name: ListPersonalAlertTold :many
SELECT alert_id, user_id FROM personal_notify_alert_told
WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::uuid[]);

-- name: DeletePersonalAlertTold :exec
DELETE FROM personal_notify_alert_told WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::uuid[]);

-- name: ListPersonalItems :many
-- The bell's list: the person's top-level items in one organization,
-- newest activity first, limited to the events the person may still see.
SELECT id, event, summary, count, subject, link, created_at, updated_at, read_at
FROM personal_notify_items
WHERE user_id = @user_id AND org_id = @org_id AND parent_id IS NULL AND event = ANY(@events::text[])
ORDER BY updated_at DESC, id DESC
LIMIT @lim;

-- name: ListPersonalItemChildren :many
-- The newest children of the given summaries, at most @per_parent each.
SELECT c.id, c.parent_id, c.event, c.subject, c.link, c.created_at
FROM unnest(@parent_ids::uuid[]) AS pid(id)
CROSS JOIN LATERAL (
  SELECT i.id, i.parent_id, i.event, i.subject, i.link, i.created_at
  FROM personal_notify_items i
  WHERE i.user_id = @user_id AND i.parent_id = pid.id
  ORDER BY i.created_at DESC, i.id DESC
  LIMIT @per_parent
) c
ORDER BY c.parent_id, c.created_at DESC, c.id DESC;

-- name: CountPersonalUnread :many
-- Unread top-level items per organization and event, across the person's
-- organizations; the caller drops what the role no longer allows.
SELECT org_id, event, count(*)::int AS unread
FROM personal_notify_items
WHERE user_id = @user_id AND parent_id IS NULL AND read_at IS NULL
GROUP BY org_id, event;

-- name: MarkPersonalItemRead :execrows
UPDATE personal_notify_items SET read_at = @now
WHERE user_id = @user_id AND (id = @id OR parent_id = @id) AND read_at IS NULL;

-- name: MarkPersonalItemsRead :execrows
UPDATE personal_notify_items SET read_at = @now
WHERE user_id = @user_id AND org_id = @org_id AND read_at IS NULL;

-- name: PersonalItemExists :one
SELECT EXISTS (SELECT 1 FROM personal_notify_items WHERE user_id = @user_id AND id = @id);

-- name: ReapPersonalItems :execrows
DELETE FROM personal_notify_items WHERE parent_id IS NULL AND updated_at < @before;

-- name: ReapPersonalAlertState :execrows
DELETE FROM personal_notify_alert_state WHERE state <> 'held' AND decided_at < @before;

-- name: ReapPersonalAlertTold :execrows
DELETE FROM personal_notify_alert_told t
USING alerts a
WHERE a.org_id = t.org_id AND a.id = t.alert_id AND a.closed_at IS NOT NULL AND t.told_at < @before;

-- name: ReapPersonalQueue :execrows
DELETE FROM personal_notify_queue WHERE created_at < @before;

-- name: PersonalNotifyCandidates :many
-- The organizations a tick passes, beside those with held announcements:
-- alert events recorded since the cursor (less its margin) and not yet
-- decided — a range scan of alert_events_recorded_idx (00156), never the
-- history since the upgrade —, organizations whose last pass left events
-- undecided, and queued notices (device notices only once due). No limit:
-- one organization's volume cannot keep another out (fix round 1, F2).
SELECT ae.org_id FROM alert_events ae
WHERE ae.recorded_at > @since::timestamptz
  AND NOT EXISTS (SELECT 1 FROM personal_notify_alert_state s
                  WHERE s.alert_event_id = ae.id AND s.org_id = ae.org_id)
UNION
SELECT st.org_id FROM personal_notify_org_state st WHERE st.backlog
UNION
SELECT q.org_id FROM personal_notify_queue q
LEFT JOIN personal_notify_org_state st ON st.org_id = q.org_id
WHERE q.event <> 'device_waiting' OR st.devices_announced_at IS NULL OR st.devices_announced_at <= @devices_due::timestamptz;

-- name: PersonalNotifyHeldOrgs :many
SELECT DISTINCT org_id FROM personal_notify_alert_state WHERE state = 'held';

-- name: GetPersonalNotifyCursor :one
SELECT scanned_to FROM personal_notify_cursor WHERE id;

-- name: AdvancePersonalNotifyCursor :exec
INSERT INTO personal_notify_cursor (id, scanned_to) VALUES (true, @scanned_to)
ON CONFLICT (id) DO UPDATE SET scanned_to = greatest(personal_notify_cursor.scanned_to, EXCLUDED.scanned_to);

-- name: SetPersonalNotifyBacklog :exec
INSERT INTO personal_notify_org_state (org_id, backlog) VALUES (@org_id, @backlog)
ON CONFLICT (org_id) DO UPDATE SET backlog = EXCLUDED.backlog
WHERE personal_notify_org_state.backlog IS DISTINCT FROM EXCLUDED.backlog;

-- name: GetPersonalDevicesAnnounced :one
SELECT devices_announced_at FROM personal_notify_org_state WHERE org_id = @org_id;

-- name: SetPersonalDevicesAnnounced :exec
INSERT INTO personal_notify_org_state (org_id, devices_announced_at) VALUES (@org_id, @at)
ON CONFLICT (org_id) DO UPDATE SET devices_announced_at = EXCLUDED.devices_announced_at;

-- name: HeldPersonalAlertEvents :many
-- The pass's catch-up set: held announcements whose alert is still open,
-- the longest unchecked first (fix round 1, F4).
SELECT ae.id AS event_id, ae.alert_id, ae.kind
FROM personal_notify_alert_state s
JOIN alert_events ae ON ae.id = s.alert_event_id AND ae.org_id = s.org_id
JOIN alerts a ON a.org_id = ae.org_id AND a.id = ae.alert_id
WHERE s.org_id = @org_id AND s.state = 'held' AND a.closed_at IS NULL
ORDER BY s.checked_at NULLS FIRST, ae.at, ae.id
LIMIT @lim;

-- name: TouchPersonalAlertHeld :exec
UPDATE personal_notify_alert_state SET checked_at = @now
WHERE org_id = @org_id AND state = 'held' AND alert_event_id = ANY(@ids::uuid[]);

-- name: RecordPersonalAlertState :exec
INSERT INTO personal_notify_alert_state (org_id, alert_event_id, state, decided_at, checked_at)
VALUES (@org_id, @alert_event_id, @state, @decided_at, CASE WHEN @state = 'held' THEN @decided_at::timestamptz END)
ON CONFLICT (alert_event_id) DO UPDATE SET state = EXCLUDED.state, decided_at = EXCLUDED.decided_at, checked_at = EXCLUDED.checked_at
WHERE personal_notify_alert_state.org_id = EXCLUDED.org_id;

-- name: ListPersonalAlertAnnounced :many
SELECT alert_id, severity, announced_at FROM personal_notify_alert_announced
WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::uuid[]);

-- name: InsertPersonalAlertAnnounced :exec
INSERT INTO personal_notify_alert_announced (org_id, alert_id, severity, announced_at)
VALUES (@org_id, @alert_id, @severity, @at)
ON CONFLICT (alert_id, severity) DO UPDATE SET announced_at = EXCLUDED.announced_at;

-- name: DeletePersonalAlertAnnounced :exec
DELETE FROM personal_notify_alert_announced WHERE org_id = @org_id AND alert_id = ANY(@alert_ids::uuid[]);

-- name: DequeuePersonalNotices :many
-- The organization's queued notices; device notices only when @devices.
DELETE FROM personal_notify_queue
WHERE id IN (SELECT q.id FROM personal_notify_queue q
             WHERE q.org_id = @org_id AND (q.event <> 'device_waiting' OR @devices::bool)
             ORDER BY q.created_at, q.id LIMIT @lim FOR UPDATE SKIP LOCKED)
RETURNING id, event, subject, link, exclude_user_id, created_at;

-- name: EnqueuePersonalNotice :exec
INSERT INTO personal_notify_queue (org_id, event, subject, link, exclude_user_id)
VALUES (@org_id, @event, @subject, @link, sqlc.narg(exclude_user_id));

-- name: OpenPersonalSummaries :many
-- The unread summaries a burst still folds into, newest per person and
-- event: last child within the burst window.
SELECT DISTINCT ON (user_id, event) id, user_id, event
FROM personal_notify_items
WHERE org_id = @org_id AND user_id = ANY(@user_ids::uuid[])
  AND summary AND parent_id IS NULL AND read_at IS NULL AND updated_at >= @since
ORDER BY user_id, event, updated_at DESC;

-- name: RecentPersonalSingles :many
-- Unread single items of the burst window, which a new summary takes in.
SELECT id, user_id, event FROM personal_notify_items
WHERE org_id = @org_id AND user_id = ANY(@user_ids::uuid[])
  AND NOT summary AND parent_id IS NULL AND read_at IS NULL AND created_at >= @since
ORDER BY created_at, id;

-- name: InsertPersonalItems :exec
-- Items and summaries in one statement each; a uuid.Nil parent is none.
INSERT INTO personal_notify_items (id, org_id, user_id, event, parent_id, summary, count, subject, link, created_at, updated_at)
SELECT v.id, @org_id, v.user_id, v.event, NULLIF(v.parent_id, '00000000-0000-0000-0000-000000000000'::uuid),
       v.summary, v.count, v.subject::jsonb, v.link, @now, @now
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@user_ids::uuid[]) AS user_id, unnest(@events::text[]) AS event,
             unnest(@parent_ids::uuid[]) AS parent_id, unnest(@summaries::bool[]) AS summary,
             unnest(@counts::int[]) AS count, unnest(@subjects::text[]) AS subject, unnest(@links::text[]) AS link) AS v;

-- name: ReparentPersonalItems :exec
UPDATE personal_notify_items i SET parent_id = v.parent_id
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@parent_ids::uuid[]) AS parent_id) AS v
WHERE i.org_id = @org_id AND i.id = v.id;

-- name: GrowPersonalSummaries :exec
UPDATE personal_notify_items i SET count = i.count + v.added, updated_at = @now
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@added::int[]) AS added) AS v
WHERE i.org_id = @org_id AND i.id = v.id;

-- name: ReapPersonalAlertAnnounced :execrows
DELETE FROM personal_notify_alert_announced n
USING alerts a
WHERE a.org_id = n.org_id AND a.id = n.alert_id AND a.closed_at IS NOT NULL AND n.announced_at < @before;

-- name: ListPersonalNotifyDefaults :many
-- The defaults pages (backlog 4.44d): the installation layer and one
-- organization's defaults (none for uuid.Nil). Run unscoped (the
-- installation rows have no organization).
SELECT p.layer, p.org_id, p.user_id, p.group_id, p.event, p.kind, p.enabled
FROM personal_notify_prefs p
WHERE p.layer = 'installation'
   OR (p.layer = 'org' AND p.org_id = @org_id::uuid);
