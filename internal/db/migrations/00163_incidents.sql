-- +goose Up
-- Incidents on status pages (backlog 5.6; spec 2026-12-01 status pages,
-- "5B: incidents"; plan 5B R2). An incident is what an organization tells
-- the public about something that broke: a public title, the status its
-- newest update gave it, an impact the author states (not measured), and
-- timestamped Markdown updates. It is published on one or more status
-- pages and names the components it affects. alert_id remembers the alert
-- it was started from for the admin GUI only; the public page never reads
-- it.
--
-- status and resolved_at are the newest update's status and, when that is
-- resolved, its time (plan R3); internal/incidents rewrites both in the
-- transaction that posts or deletes an update. created_by and edited_by
-- are plain uuids without a foreign key, like maintenance_windows'
-- created_by: the audit log is the durable record of who did what.
CREATE TABLE incidents (
  id          uuid PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
  status      text NOT NULL CHECK (status IN ('investigating', 'identified', 'monitoring', 'resolved')),
  impact      text NOT NULL CHECK (impact IN ('degraded', 'outage')),
  alert_id    uuid,
  created_by  uuid,
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL,
  resolved_at timestamptz,
  UNIQUE (org_id, id),
  CONSTRAINT incidents_resolved_check CHECK ((status = 'resolved') = (resolved_at IS NOT NULL)),
  -- Named, because internal/incidents tells an alert that is not the
  -- organization's (422) from other write failures by constraint name.
  -- A deleted alert clears the link and keeps the incident.
  CONSTRAINT incidents_alert_fkey FOREIGN KEY (org_id, alert_id) REFERENCES alerts (org_id, id) ON DELETE SET NULL (alert_id)
);
CREATE INDEX incidents_org_idx ON incidents (org_id, created_at);
CREATE INDEX incidents_alert_idx ON incidents (org_id, alert_id) WHERE alert_id IS NOT NULL;

-- The incident's updates. The oldest is written with the incident and
-- cannot be deleted on its own (plan R4); an edit changes the body only
-- and keeps created_at.
CREATE TABLE incident_updates (
  id          uuid PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  incident_id uuid NOT NULL,
  status      text NOT NULL CHECK (status IN ('investigating', 'identified', 'monitoring', 'resolved')),
  body        text NOT NULL CHECK (length(body) BETWEEN 1 AND 5000),
  created_at  timestamptz NOT NULL,
  created_by  uuid,
  edited_at   timestamptz,
  edited_by   uuid,
  FOREIGN KEY (org_id, incident_id) REFERENCES incidents (org_id, id) ON DELETE CASCADE
);
CREATE INDEX incident_updates_incident_idx ON incident_updates (org_id, incident_id, created_at);

-- The pages an incident is published on and the components it affects.
-- The composite foreign keys keep both inside one organization; either
-- side's delete removes the link (5A-3 R2, R7). That a component sits on
-- one of the incident's pages is the service's rule (spec), not a
-- constraint.
CREATE TABLE incident_pages (
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  incident_id uuid NOT NULL,
  page_id     uuid NOT NULL,
  PRIMARY KEY (incident_id, page_id),
  CONSTRAINT incident_pages_incident_fkey FOREIGN KEY (org_id, incident_id) REFERENCES incidents (org_id, id) ON DELETE CASCADE,
  CONSTRAINT incident_pages_page_fkey FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
CREATE INDEX incident_pages_page_idx ON incident_pages (org_id, page_id);

CREATE TABLE incident_components (
  org_id       uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  incident_id  uuid NOT NULL,
  component_id uuid NOT NULL,
  PRIMARY KEY (incident_id, component_id),
  CONSTRAINT incident_components_incident_fkey FOREIGN KEY (org_id, incident_id) REFERENCES incidents (org_id, id) ON DELETE CASCADE,
  CONSTRAINT incident_components_component_fkey FOREIGN KEY (org_id, component_id) REFERENCES status_components (org_id, id) ON DELETE CASCADE
);
CREATE INDEX incident_components_component_idx ON incident_components (org_id, component_id);

ALTER TABLE incidents ENABLE ROW LEVEL SECURITY;
ALTER TABLE incidents FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON incidents
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON incidents
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE incident_updates ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_updates FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON incident_updates
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON incident_updates
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE incident_pages ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_pages FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON incident_pages
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON incident_pages
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE incident_components ENABLE ROW LEVEL SECURITY;
ALTER TABLE incident_components FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON incident_components
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON incident_components
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE incident_components;
DROP TABLE incident_pages;
DROP TABLE incident_updates;
DROP TABLE incidents;
