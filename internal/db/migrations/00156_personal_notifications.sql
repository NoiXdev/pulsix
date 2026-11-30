-- +goose Up
-- Personal notifications, plan 1 (backlog 4.44a, spec docs/superpowers/
-- specs/2026-11-30-personal-notifications-design.md): the matrix of events
-- and delivery kinds with its layers, the in-app items behind the bell
-- (1.12a), the personal alert pass's ledger, who was told about an alert,
-- and the queue the other sources append to.

-- One cell per row: a layer, the scope that layer needs, an event and a
-- delivery kind. A row says on or off; inherit is the absence of a row.
-- The scope columns are held to the layer by the CHECK below. Person×org
-- and person×group rows reference the membership, so leaving an
-- organization removes them; a deleted group takes its rows along.
CREATE TABLE personal_notify_prefs (
  layer      text NOT NULL CHECK (layer IN ('installation', 'org', 'user', 'user_org', 'user_group')),
  org_id     uuid REFERENCES organizations(id) ON DELETE CASCADE,
  user_id    uuid REFERENCES users(id) ON DELETE CASCADE,
  group_id   uuid,
  event      text NOT NULL CHECK (event IN ('run_request_waiting', 'device_waiting', 'alert_critical',
                                            'alert_warning', 'alert_unknown', 'alert_resolved', 'run_failed')),
  kind       text NOT NULL CHECK (kind IN ('in_app', 'email', 'push')),
  enabled    boolean NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT personal_notify_prefs_scope CHECK (
    (layer = 'installation' AND org_id IS NULL AND user_id IS NULL AND group_id IS NULL) OR
    (layer = 'org' AND org_id IS NOT NULL AND user_id IS NULL AND group_id IS NULL) OR
    (layer = 'user' AND org_id IS NULL AND user_id IS NOT NULL AND group_id IS NULL) OR
    (layer = 'user_org' AND org_id IS NOT NULL AND user_id IS NOT NULL AND group_id IS NULL) OR
    (layer = 'user_group' AND org_id IS NOT NULL AND user_id IS NOT NULL AND group_id IS NOT NULL
       AND event IN ('alert_critical', 'alert_warning', 'alert_unknown', 'alert_resolved'))
  ),
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, group_id) REFERENCES monitoring_groups (org_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX personal_notify_prefs_cell
  ON personal_notify_prefs (layer, org_id, user_id, group_id, event, kind) NULLS NOT DISTINCT;
CREATE INDEX personal_notify_prefs_user_idx ON personal_notify_prefs (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX personal_notify_prefs_org_idx ON personal_notify_prefs (org_id) WHERE org_id IS NOT NULL;

-- The installation defaults (owner, 2026-11-30) are not inserted here:
-- a restore migrates the wiped schema and then copies the backup's rows,
-- which already hold them, so seeded rows would collide. The manager
-- writes the missing ones at start (notifyprefs.SeedInstallation), and the
-- resolver falls back to the same values for a cell without a row.

-- The in-app items. A summary (a burst folded into one entry) has
-- children pointing at it; count is the number of items it stands for (1
-- for a single item). subject holds names only, never values, details or
-- output; link is relative to the organization's pages. updated_at is the
-- last activity: a summary moves when it takes a new child.
CREATE TABLE personal_notify_items (
  id         uuid PRIMARY KEY,
  org_id     uuid NOT NULL,
  user_id    uuid NOT NULL,
  event      text NOT NULL CHECK (event IN ('run_request_waiting', 'device_waiting', 'alert_critical',
                                            'alert_warning', 'alert_unknown', 'alert_resolved', 'run_failed')),
  parent_id  uuid REFERENCES personal_notify_items(id) ON DELETE CASCADE,
  summary    boolean NOT NULL DEFAULT false,
  count      integer NOT NULL DEFAULT 1 CHECK (count >= 1),
  subject    jsonb NOT NULL DEFAULT '{}'::jsonb,
  link       text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  read_at    timestamptz,
  CHECK (NOT (summary AND parent_id IS NOT NULL)),
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE
);
CREATE INDEX personal_notify_items_list_idx
  ON personal_notify_items (user_id, org_id, updated_at DESC) WHERE parent_id IS NULL;
CREATE INDEX personal_notify_items_unread_idx
  ON personal_notify_items (user_id, org_id, event) WHERE parent_id IS NULL AND read_at IS NULL;
CREATE INDEX personal_notify_items_parent_idx ON personal_notify_items (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX personal_notify_items_age_idx ON personal_notify_items (updated_at) WHERE parent_id IS NULL;
-- Removing a member cascades here by (org_id, user_id), children included.
CREATE INDEX personal_notify_items_member_idx ON personal_notify_items (org_id, user_id);

-- The personal alert pass's ledger, the route follower's shape
-- (alert_notify_state, 00052): one row per decided event. held is an
-- announcement waiting for its alert's mute to end. checked_at is when a
-- held row was last checked against its mutes: the re-check takes the
-- longest-unchecked rows first, so rows that stay muted cannot keep
-- others from ever being looked at.
CREATE TABLE personal_notify_alert_state (
  org_id         uuid NOT NULL,
  alert_event_id uuid PRIMARY KEY,
  state          text NOT NULL CHECK (state IN ('done', 'held', 'expired')),
  decided_at     timestamptz NOT NULL,
  checked_at     timestamptz,
  FOREIGN KEY (org_id, alert_event_id) REFERENCES alert_events (org_id, id) ON DELETE CASCADE
);
CREATE INDEX personal_notify_alert_state_held_idx
  ON personal_notify_alert_state (org_id, checked_at NULLS FIRST) WHERE state = 'held';
CREATE INDEX personal_notify_alert_state_age_idx ON personal_notify_alert_state (decided_at);

-- Who was told about an alert: the resolve goes to them only.
CREATE TABLE personal_notify_alert_told (
  org_id   uuid NOT NULL,
  alert_id uuid NOT NULL,
  user_id  uuid NOT NULL,
  told_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (alert_id, user_id),
  FOREIGN KEY (org_id, alert_id) REFERENCES alerts (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE
);
CREATE INDEX personal_notify_alert_told_age_idx ON personal_notify_alert_told (told_at);
CREATE INDEX personal_notify_alert_told_member_idx ON personal_notify_alert_told (org_id, user_id);

-- Which severities of an alert were announced: an alert is announced once
-- per severity, whichever of its events (a held opening, a later rise)
-- gets there first.
CREATE TABLE personal_notify_alert_announced (
  org_id       uuid NOT NULL,
  alert_id     uuid NOT NULL,
  severity     text NOT NULL CHECK (severity IN ('warn', 'crit', 'unknown')),
  announced_at timestamptz NOT NULL,
  PRIMARY KEY (alert_id, severity),
  FOREIGN KEY (org_id, alert_id) REFERENCES alerts (org_id, id) ON DELETE CASCADE
);
CREATE INDEX personal_notify_alert_announced_age_idx ON personal_notify_alert_announced (announced_at);

-- Notices the other sources (run requests, devices, failed runs) hand to
-- the notifier, consumed in its organization pass.
CREATE TABLE personal_notify_queue (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  event      text NOT NULL CHECK (event IN ('run_request_waiting', 'device_waiting', 'run_failed')),
  subject    jsonb NOT NULL DEFAULT '{}'::jsonb,
  link       text NOT NULL DEFAULT '',
  -- The person the notice is not for (a request's requester).
  exclude_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX personal_notify_queue_org_idx ON personal_notify_queue (org_id, created_at);

-- The notifier's per-organization state: when the last device notice
-- went out (device notices are batched at once, then at most every 15
-- minutes, whatever the channel setting), and whether the last pass left
-- alert events undecided (the organization is a candidate until it does
-- not).
CREATE TABLE personal_notify_org_state (
  org_id               uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  devices_announced_at timestamptz,
  backlog              boolean NOT NULL DEFAULT false
);
CREATE INDEX personal_notify_org_state_backlog_idx ON personal_notify_org_state (org_id) WHERE backlog;

-- The installation's scan cursor: alert events recorded up to scanned_to
-- (less a margin for late commits) have been offered to their
-- organization's pass. One row, no organization.
CREATE TABLE personal_notify_cursor (
  id         boolean PRIMARY KEY DEFAULT true CHECK (id),
  scanned_to timestamptz NOT NULL
);

-- When an event was written, as opposed to `at`, the state's own time,
-- which can lie far in the past. NULL for every event written before this
-- migration, so the personal pass, which reads only recent events, never
-- announces history. Both changes are catalogue-only. The two partial
-- indexes the notifier reads by — recorded_at alone for the installation-
-- wide scan since its cursor, (org_id, recorded_at) for one organization's
-- pass — start empty, but building them reads alert_events once under a
-- SHARE lock, holding alert writes for that scan (as 00079 did for jobs;
-- docs/upgrades.md). CONCURRENTLY was tried and dropped: outside a
-- transaction it waits for every other transaction, including a second
-- manager's session waiting in pg_advisory_lock for the migration lock,
-- a cycle through Go that Postgres cannot detect (fix round 2, N1).
ALTER TABLE alert_events ADD COLUMN recorded_at timestamptz;
ALTER TABLE alert_events ALTER COLUMN recorded_at SET DEFAULT now();
CREATE INDEX alert_events_recorded_idx ON alert_events (recorded_at) WHERE recorded_at IS NOT NULL;
CREATE INDEX alert_events_org_recorded_idx ON alert_events (org_id, recorded_at) WHERE recorded_at IS NOT NULL;

-- +goose StatementBegin
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['personal_notify_prefs', 'personal_notify_items', 'personal_notify_alert_state',
                           'personal_notify_alert_told', 'personal_notify_alert_announced', 'personal_notify_queue',
                           'personal_notify_org_state']
  LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY org_isolation ON %I USING (org_id = NULLIF(current_setting(''pulsix.org_id'', true), '''')::uuid)', t);
    EXECUTE format('CREATE POLICY org_isolation_bypass ON %I USING (current_setting(''pulsix.org_id'', true) IS NULL OR current_setting(''pulsix.org_id'', true) = '''')', t);
  END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX alert_events_org_recorded_idx;
DROP INDEX alert_events_recorded_idx;
ALTER TABLE alert_events DROP COLUMN recorded_at;
DROP TABLE personal_notify_cursor;
DROP TABLE personal_notify_org_state;
DROP TABLE personal_notify_alert_announced;
DROP TABLE personal_notify_queue;
DROP TABLE personal_notify_alert_told;
DROP TABLE personal_notify_alert_state;
DROP TABLE personal_notify_items;
DROP TABLE personal_notify_prefs;
