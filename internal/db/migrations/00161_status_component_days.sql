-- +goose Up
-- The history of status page components (backlog 5.5; spec 2026-12-01
-- status pages, "History and uptime"; plan 5A-2 R11-R13). One row per
-- component and day (a date in its page's time zone) with the seconds the
-- component spent in each public state. The roll-up ticker adds to it
-- every minute and deletes days older than 90 days itself, whatever the
-- organization's retention. The public page reads its 90 bars and the
-- uptime from here, never from the state history.
--
-- last_at is the instant the roll-up last counted the component up to,
-- kept on the row it wrote: the next step starts there (at most 120 s
-- back), so managers taking turns neither count twice nor lose time.
CREATE TABLE status_component_days (
  org_id              uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  component_id        uuid NOT NULL,
  day                 date NOT NULL,
  ok_seconds          integer NOT NULL DEFAULT 0 CHECK (ok_seconds >= 0),
  warn_seconds        integer NOT NULL DEFAULT 0 CHECK (warn_seconds >= 0),
  crit_seconds        integer NOT NULL DEFAULT 0 CHECK (crit_seconds >= 0),
  nodata_seconds      integer NOT NULL DEFAULT 0 CHECK (nodata_seconds >= 0),
  maintenance_seconds integer NOT NULL DEFAULT 0 CHECK (maintenance_seconds >= 0),
  last_at             timestamptz NOT NULL,
  PRIMARY KEY (component_id, day),
  FOREIGN KEY (org_id, component_id) REFERENCES status_components (org_id, id) ON DELETE CASCADE
);
-- The pruning pass across organizations.
CREATE INDEX status_component_days_day_idx ON status_component_days (day);

ALTER TABLE status_component_days ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_component_days FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_component_days
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_component_days
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE status_component_days;
