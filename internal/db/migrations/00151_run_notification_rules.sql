-- +goose Up
-- Notification rules for webhook-triggered and manual runs (backlog 2.72):
-- a webhook trigger's rules cover the runs it starts, a job template's the
-- runs started by hand from it. Same merged shape as schedule_notifications
-- (00028): one row per (owner, channel) with every category that channel is
-- told about, so a run yields at most one message per channel. skipped is a
-- schedule decision's category and has no meaning for these runs.
CREATE TABLE trigger_notifications (
  org_id     uuid NOT NULL,
  trigger_id uuid NOT NULL,
  channel_id uuid NOT NULL,
  events     text[] NOT NULL CHECK (cardinality(events) > 0 AND events <@ ARRAY['failure', 'change', 'success']),
  PRIMARY KEY (org_id, trigger_id, channel_id),
  FOREIGN KEY (org_id, trigger_id) REFERENCES job_triggers (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);
CREATE INDEX trigger_notifications_channel_idx ON trigger_notifications (org_id, channel_id);

ALTER TABLE trigger_notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE trigger_notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON trigger_notifications
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON trigger_notifications
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

CREATE TABLE template_notifications (
  org_id      uuid NOT NULL,
  template_id uuid NOT NULL,
  channel_id  uuid NOT NULL,
  events      text[] NOT NULL CHECK (cardinality(events) > 0 AND events <@ ARRAY['failure', 'change', 'success']),
  PRIMARY KEY (org_id, template_id, channel_id),
  FOREIGN KEY (org_id, template_id) REFERENCES job_templates (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);
CREATE INDEX template_notifications_channel_idx ON template_notifications (org_id, channel_id);

ALTER TABLE template_notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE template_notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON template_notifications
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON template_notifications
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
DROP TABLE template_notifications;
DROP TABLE trigger_notifications;
