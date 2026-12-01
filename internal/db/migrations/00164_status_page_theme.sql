-- +goose Up
-- Status page theming (backlog 5.9; spec 2026-12-01 status pages, "5C-1";
-- plan 2026-12-01-status-pages-5C-1-theming): an optional accent colour,
-- per-language label overrides, an indexing switch and an optional logo.
-- Every default keeps a page exactly as it was. internal/statuspages
-- validates what a person sets; the constraints hold the shapes the
-- public renderer relies on.
ALTER TABLE status_pages
  -- '' or a lower-case #rrggbb (plan R6).
  ADD COLUMN accent_color text NOT NULL DEFAULT '' CHECK (accent_color = '' OR accent_color ~ '^#[0-9a-f]{6}$'),
  -- {"en": {"outage": "…"}, "de": {…}}; empty entries are left out (R8).
  ADD COLUMN labels jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object'),
  -- Off: the page answers with noindex (R9).
  ADD COLUMN indexable boolean NOT NULL DEFAULT false;

-- A page's logo, re-encoded to PNG on upload so no foreign bytes are
-- served (R2). A table of its own rather than a column on status_pages,
-- so page lists and lookups never read the image (R3).
CREATE TABLE status_page_logos (
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  page_id    uuid PRIMARY KEY,
  png        bytea NOT NULL CHECK (octet_length(png) BETWEEN 1 AND 2097152),
  sha256     text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  width      integer NOT NULL CHECK (width BETWEEN 1 AND 1024),
  height     integer NOT NULL CHECK (height BETWEEN 1 AND 1024),
  updated_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
CREATE INDEX status_page_logos_org_idx ON status_page_logos (org_id);

ALTER TABLE status_page_logos ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_logos FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_logos
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_logos
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE status_page_logos;
ALTER TABLE status_pages DROP COLUMN indexable, DROP COLUMN labels, DROP COLUMN accent_color;
