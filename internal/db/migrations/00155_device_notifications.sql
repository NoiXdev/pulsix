-- +goose Up
-- Notifications for devices that wait for approval (backlog 3.137b, owner
-- decision 4 of spec 2026-11-28 agent rollout link): the organization's
-- setting in run_request_notify_settings' shape (00146) and the
-- notifier's per-organization state.
CREATE TABLE device_notify_settings (
  org_id                  uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  rotation_id             uuid,
  window_cron             text,
  window_duration_seconds integer CHECK (window_duration_seconds > 0),
  window_timezone         text,
  updated_at              timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT device_notify_settings_window_complete CHECK (
    (window_cron IS NULL AND window_duration_seconds IS NULL AND window_timezone IS NULL) OR
    (window_cron IS NOT NULL AND window_duration_seconds IS NOT NULL AND window_timezone IS NOT NULL)
  ),
  CONSTRAINT device_notify_settings_rotation_fkey
    FOREIGN KEY (org_id, rotation_id) REFERENCES oncall_rotations (org_id, id) ON DELETE SET NULL (rotation_id)
);

ALTER TABLE device_notify_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_notify_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON device_notify_settings
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON device_notify_settings
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

CREATE TABLE device_notify_channels (
  org_id     uuid NOT NULL REFERENCES device_notify_settings (org_id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  PRIMARY KEY (org_id, channel_id),
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);

ALTER TABLE device_notify_channels ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_notify_channels FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON device_notify_channels
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON device_notify_channels
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The notifier's state per organization: seq numbers its announcements
-- (each one's outbox key), first_seq is the first of the period that is
-- still open (announced, no all-clear yet), and announced_at the last
-- announcement, which the batch interval counts from. A manager locks the
-- row (SKIP LOCKED) for the whole pass, so two managers never both
-- announce.
CREATE TABLE device_notify_state (
  org_id       uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  seq          integer NOT NULL DEFAULT 0,
  first_seq    integer NOT NULL DEFAULT 0,
  open         boolean NOT NULL DEFAULT false,
  announced_at timestamptz
);
CREATE INDEX device_notify_state_open_idx ON device_notify_state (org_id) WHERE open;

ALTER TABLE device_notify_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE device_notify_state FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON device_notify_state
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON device_notify_state
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The waiting devices not yet counted in a message, for the notifier's
-- scan across every organization.
CREATE INDEX rollout_devices_unannounced_idx ON rollout_devices (org_id) WHERE approved_at IS NULL AND notified_at IS NULL;

ALTER TABLE notification_deliveries
  DROP CONSTRAINT notification_deliveries_event_kind_check;
ALTER TABLE notification_deliveries
  ADD CONSTRAINT notification_deliveries_event_kind_check
  CHECK (event_kind IN ('run.finished', 'schedule.skipped', 'schedule.failed',
                        'digest.weekly', 'test', 'alert.batch',
                        'run_request.waiting', 'run_request.closed',
                        'devices.waiting', 'devices.cleared'));

-- +goose Down
DELETE FROM notification_deliveries WHERE event_kind IN ('devices.waiting', 'devices.cleared');
ALTER TABLE notification_deliveries
  DROP CONSTRAINT notification_deliveries_event_kind_check;
ALTER TABLE notification_deliveries
  ADD CONSTRAINT notification_deliveries_event_kind_check
  CHECK (event_kind IN ('run.finished', 'schedule.skipped', 'schedule.failed',
                        'digest.weekly', 'test', 'alert.batch',
                        'run_request.waiting', 'run_request.closed'));
DROP INDEX rollout_devices_unannounced_idx;
DROP TABLE device_notify_state;
DROP TABLE device_notify_channels;
DROP TABLE device_notify_settings;
