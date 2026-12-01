-- +goose Up
-- Custom domains of status pages (backlog 5.2; spec 2026-12-01 status pages,
-- "5C-2"; plan 2026-12-01-status-pages-5C-2-custom-domains): one claim per
-- page, proven by a TXT record at _pulsix-status.<domain> holding token.
-- internal/statuspages validates the name (plan R1) and runs the checks
-- (R4-R6); the constraints hold the shapes the public listener relies on.
CREATE TABLE status_page_domains (
  org_id        uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  page_id       uuid PRIMARY KEY,
  -- A lower-case DNS name; 238 keeps _pulsix-status.<domain> within 253.
  domain        text NOT NULL CHECK (length(domain) BETWEEN 3 AND 238 AND domain ~ '^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$'),
  token         text NOT NULL CHECK (token ~ '^[a-z2-7]{26}$'),
  -- Set while the domain is served; kept from the first good check on.
  verified_at   timestamptz,
  -- When a verified domain was last given up (three failed checks over 24 h).
  unverified_at timestamptz,
  checked_at    timestamptz,
  failures      integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
  failing_since timestamptz,
  last_result   text NOT NULL DEFAULT '' CHECK (last_result IN ('', 'ok', 'not_found', 'mismatch', 'error', 'in_use')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (org_id, page_id) REFERENCES status_pages (org_id, id) ON DELETE CASCADE
);
-- At most one page serves a domain (plan R2); pending claims never collide,
-- so no organization can block a domain it does not own.
CREATE UNIQUE INDEX status_page_domains_verified_idx ON status_page_domains (domain) WHERE verified_at IS NOT NULL;
CREATE INDEX status_page_domains_domain_idx ON status_page_domains (domain);
CREATE INDEX status_page_domains_due_idx ON status_page_domains (checked_at NULLS FIRST);
CREATE INDEX status_page_domains_org_idx ON status_page_domains (org_id);

ALTER TABLE status_page_domains ENABLE ROW LEVEL SECURITY;
ALTER TABLE status_page_domains FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON status_page_domains
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON status_page_domains
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP TABLE status_page_domains;
