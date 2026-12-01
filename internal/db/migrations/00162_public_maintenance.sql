-- +goose Up
-- Public maintenance announcements (backlog 4.11, 5.7; spec 2026-12-01
-- status pages, "Public maintenance"; plan 5A-3 R1, R2). A maintenance
-- window is internal (the default, and what every stored window stays) or
-- public: then it carries a title and a plain text written for the public
-- and is announced on the status pages it is linked to. The internal name,
-- note and target never reach a public page.
--
-- Additive with defaults: existing rows become internal with empty public
-- fields, no UPDATE needed.
ALTER TABLE maintenance_windows
  ADD COLUMN visibility text NOT NULL DEFAULT 'internal'
    CONSTRAINT maintenance_windows_visibility_check CHECK (visibility IN ('internal', 'public')),
  ADD COLUMN public_title text NOT NULL DEFAULT ''
    CONSTRAINT maintenance_windows_public_title_check CHECK (length(public_title) <= 100),
  ADD COLUMN public_text text NOT NULL DEFAULT ''
    CONSTRAINT maintenance_windows_public_text_check CHECK (length(public_text) <= 2000);
-- One meaning per row: an internal window holds no public words, a public
-- one always has a title.
ALTER TABLE maintenance_windows
  ADD CONSTRAINT maintenance_windows_public_shape_check CHECK (
    (visibility = 'internal' AND public_title = '' AND public_text = '')
    OR (visibility = 'public' AND public_title <> '')
  );

-- The pages a window is announced on. The composite foreign keys keep a
-- link inside one organization, and either side's delete removes it: a
-- deleted page withdraws the announcement (plan R7), a deleted window
-- leaves nothing behind.
CREATE TABLE maintenance_window_pages (
  org_id    uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  window_id uuid NOT NULL,
  page_id   uuid NOT NULL,
  PRIMARY KEY (window_id, page_id),
  -- Named, because internal/maintenance tells a vanished page (400) from
  -- other write failures by constraint name.
  CONSTRAINT maintenance_window_pages_window_fkey FOREIGN KEY (org_id, window_id) REFERENCES maintenance_windows (org_id, id) ON DELETE CASCADE,
  CONSTRAINT maintenance_window_pages_page_fkey FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
-- The public page's read and the page delete's cascade.
CREATE INDEX maintenance_window_pages_page_idx ON maintenance_window_pages (org_id, page_id);

ALTER TABLE maintenance_window_pages ENABLE ROW LEVEL SECURITY;
ALTER TABLE maintenance_window_pages FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON maintenance_window_pages
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON maintenance_window_pages
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE maintenance_window_pages;
ALTER TABLE maintenance_windows
  DROP CONSTRAINT maintenance_windows_public_shape_check,
  DROP COLUMN public_text, DROP COLUMN public_title, DROP COLUMN visibility;
