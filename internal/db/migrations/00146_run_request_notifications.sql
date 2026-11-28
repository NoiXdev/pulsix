-- +goose Up
-- Notifications for run requests that wait for approval (backlog 2.117,
-- plan docs/superpowers/plans/2026-11-28-notify-approvers-2.117.md).

-- The organization's setting: the channels a waiting request is announced
-- on, plus optionally the channel an on-call rotation names at the time,
-- and an optional delivery window in alert_routes' own shape (00054): the
-- cron of the instants it opens, a duration and a timezone, all three or
-- none. An absent row, or one with no channel and no rotation, announces
-- nothing.
CREATE TABLE run_request_notify_settings (
  org_id                  uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  rotation_id             uuid,
  window_cron             text,
  window_duration_seconds integer CHECK (window_duration_seconds > 0),
  window_timezone         text,
  updated_at              timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT run_request_notify_settings_window_complete CHECK (
    (window_cron IS NULL AND window_duration_seconds IS NULL AND window_timezone IS NULL) OR
    (window_cron IS NOT NULL AND window_duration_seconds IS NOT NULL AND window_timezone IS NOT NULL)
  ),
  -- The column-list form clears only rotation_id when the rotation goes
  -- (see 00054 on why a bare SET NULL would clear org_id too).
  CONSTRAINT run_request_notify_settings_rotation_fkey
    FOREIGN KEY (org_id, rotation_id) REFERENCES oncall_rotations (org_id, id) ON DELETE SET NULL (rotation_id)
);

ALTER TABLE run_request_notify_settings ENABLE ROW LEVEL SECURITY;
ALTER TABLE run_request_notify_settings FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON run_request_notify_settings
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON run_request_notify_settings
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

CREATE TABLE run_request_notify_channels (
  org_id     uuid NOT NULL REFERENCES run_request_notify_settings (org_id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  PRIMARY KEY (org_id, channel_id),
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);

ALTER TABLE run_request_notify_channels ENABLE ROW LEVEL SECURITY;
ALTER TABLE run_request_notify_channels FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON run_request_notify_channels
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON run_request_notify_channels
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- When the notifier took a request up: its announcement once it waited
-- for approval, its follow-up once it ended after an announcement. NULL
-- means not yet; nothing is backfilled, so a request pending at the upgrade
-- is announced once afterwards and one decided before is never followed up.
ALTER TABLE run_requests
  ADD COLUMN notified_waiting_at timestamptz,
  ADD COLUMN notified_closed_at  timestamptz;
-- The notifier's two scans, across every organization, over the open rows
-- only: pending and not yet announced; announced and not yet followed up.
CREATE INDEX run_requests_to_announce_idx ON run_requests (created_at)
  WHERE status = 'pending' AND notified_waiting_at IS NULL;
CREATE INDEX run_requests_to_close_idx ON run_requests (expires_at)
  WHERE notified_waiting_at IS NOT NULL AND notified_closed_at IS NULL;

-- The delivery queue's event kinds gain the announcement and the
-- follow-up. Rows written before keep meaning what they meant (00052 did
-- the same for alert.batch).
ALTER TABLE notification_deliveries
  DROP CONSTRAINT notification_deliveries_event_kind_check;
ALTER TABLE notification_deliveries
  ADD CONSTRAINT notification_deliveries_event_kind_check
  CHECK (event_kind IN ('run.finished', 'schedule.skipped', 'schedule.failed',
                        'digest.weekly', 'test', 'alert.batch',
                        'run_request.waiting', 'run_request.closed'));

-- +goose Down
DELETE FROM notification_deliveries WHERE event_kind IN ('run_request.waiting', 'run_request.closed');
ALTER TABLE notification_deliveries
  DROP CONSTRAINT notification_deliveries_event_kind_check;
ALTER TABLE notification_deliveries
  ADD CONSTRAINT notification_deliveries_event_kind_check
  CHECK (event_kind IN ('run.finished', 'schedule.skipped', 'schedule.failed',
                        'digest.weekly', 'test', 'alert.batch'));
DROP INDEX run_requests_to_close_idx;
DROP INDEX run_requests_to_announce_idx;
ALTER TABLE run_requests
  DROP COLUMN notified_closed_at,
  DROP COLUMN notified_waiting_at;
DROP TABLE run_request_notify_channels;
DROP TABLE run_request_notify_settings;
