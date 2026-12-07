-- +goose Up
-- Run failure notifications (backlog 2.157). A job template's rule row says
-- which runs of that template it covers: manual (the template's own manual
-- runs, as before) or all (every run of the template, whoever started it).
-- org_run_notifications is the organization-wide rule set for every run, in
-- the same merged shape as the other rule tables: one row per channel with
-- every category that channel is told about.
ALTER TABLE template_notifications
  ADD COLUMN runs text NOT NULL DEFAULT 'manual' CHECK (runs IN ('manual', 'all'));

CREATE TABLE org_run_notifications (
  org_id     uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
  channel_id uuid NOT NULL,
  events     text[] NOT NULL CHECK (cardinality(events) > 0 AND events <@ ARRAY['failure', 'change', 'success']),
  PRIMARY KEY (org_id, channel_id),
  FOREIGN KEY (org_id, channel_id) REFERENCES notification_channels (org_id, id) ON DELETE CASCADE
);

ALTER TABLE org_run_notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_run_notifications FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON org_run_notifications
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON org_run_notifications
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
DROP TABLE org_run_notifications;
ALTER TABLE template_notifications DROP COLUMN runs;
