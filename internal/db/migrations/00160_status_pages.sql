-- +goose Up
-- Status pages (backlog 5.1, 5.3, 5.4; spec 2026-12-01 status pages, plan
-- 5A-1). An organization publishes any number of read-only pages; each
-- lists components (a server, a monitoring group, or one check on one
-- server) under display names it picks, optionally grouped under section
-- headings. internal/statuspages validates everything a person types; the
-- constraints here hold the shapes the public renderer relies on.
--
-- The slug is unique across the whole installation, not per organization:
-- the host-name address <slug>.<status domain> has no organization in it.
-- A UNIQUE constraint is checked regardless of row-level security.
CREATE TABLE status_pages (
  id          uuid PRIMARY KEY,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  slug        text NOT NULL UNIQUE CHECK (slug ~ '^[a-z][a-z0-9-]{1,38}[a-z0-9]$'),
  name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  description text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
  published   boolean NOT NULL DEFAULT false,
  language    text NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'de')),
  -- An IANA name; it sets the day boundaries of the history (5A-2).
  timezone    text NOT NULL DEFAULT 'UTC',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, id)
);
CREATE INDEX status_pages_org_idx ON status_pages (org_id, created_at);

-- Section headings of a page. UNIQUE (page_id, id) lets a component name
-- its section together with its page, so it can never sit under another
-- page's heading.
CREATE TABLE status_page_sections (
  id         uuid PRIMARY KEY,
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  page_id    uuid NOT NULL,
  title      text NOT NULL CHECK (length(title) BETWEEN 1 AND 100),
  position   integer NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (page_id, id),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_page_sections_page_idx ON status_page_sections (org_id, page_id, position);

-- What a page shows. target_kind decides which target columns are set:
-- host (host_id), group (group_id, a monitoring group) or check (host_id,
-- check_key and item; an empty item means every item of the check). The
-- targets cascade, so a deleted host or group takes its components with
-- it. Deleting a section keeps its components, unsectioned (plan R6).
CREATE TABLE status_components (
  id           uuid PRIMARY KEY,
  org_id       uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  page_id      uuid NOT NULL,
  section_id   uuid,
  display_name text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
  description  text NOT NULL DEFAULT '' CHECK (length(description) <= 200),
  position     integer NOT NULL,
  target_kind  text NOT NULL CHECK (target_kind IN ('host', 'group', 'check')),
  host_id      uuid,
  group_id     uuid,
  check_key    text,
  item         text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (target_kind = 'host' AND host_id IS NOT NULL AND group_id IS NULL AND check_key IS NULL AND item = '')
    OR (target_kind = 'group' AND group_id IS NOT NULL AND host_id IS NULL AND check_key IS NULL AND item = '')
    OR (target_kind = 'check' AND host_id IS NOT NULL AND group_id IS NULL AND check_key IS NOT NULL
        AND length(check_key) BETWEEN 1 AND 100 AND length(item) <= 500)
  ),
  UNIQUE (org_id, id),
  -- Named, because internal/statuspages tells a write's failures apart by
  -- constraint name (another page's section and a vanished target are 422,
  -- a vanished page 404).
  CONSTRAINT status_components_page_fkey FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE,
  CONSTRAINT status_components_section_fkey FOREIGN KEY (page_id, section_id) REFERENCES status_page_sections (page_id, id) ON DELETE SET NULL (section_id),
  CONSTRAINT status_components_host_fkey FOREIGN KEY (org_id, host_id) REFERENCES hosts (org_id, id) ON DELETE CASCADE,
  CONSTRAINT status_components_group_fkey FOREIGN KEY (org_id, group_id) REFERENCES monitoring_groups (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_components_page_idx ON status_components (org_id, page_id, position);
-- The host and group cards, and the host and group delete cascades.
CREATE INDEX status_components_host_idx ON status_components (org_id, host_id) WHERE host_id IS NOT NULL;
CREATE INDEX status_components_group_idx ON status_components (org_id, group_id) WHERE group_id IS NOT NULL;
CREATE INDEX status_components_section_idx ON status_components (page_id, section_id) WHERE section_id IS NOT NULL;

ALTER TABLE status_pages ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_pages FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_pages
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_pages
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE status_page_sections ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_sections FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_sections
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_sections
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE status_components ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_components FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_components
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_components
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE status_components;
DROP TABLE status_page_sections;
DROP TABLE status_pages;
