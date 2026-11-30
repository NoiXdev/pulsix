-- +goose Up
-- Rollout links (backlog 3.137b, spec 2026-11-28 agent rollout link, goals
-- 2, 3, 7 and 8). A link lets an organization's staff enrol their own
-- notebooks and desktops: its page is public, a visitor's "Connect this
-- device" mints a short-lived single-use pairing code, and the agent
-- exchanges that code for an ordinary single-use agent enrolment token bound
-- to the link (agent_enrollments.rollout_link_id below). The device the
-- claim creates is a client host and, when the link needs approval, waits
-- in rollout_devices until a person approves or rejects it.
--
-- The link's URL secret is derived from the link id and the master key
-- (internal/rollout), so nothing secret is stored here. A link is never
-- deleted (revoked_at ends it), only with its organization.
-- devices_enrolled counts every enrolment, rejected devices included, and is
-- raised by one conditional UPDATE inside the claim's transaction, which is
-- what keeps two concurrent claims from both taking the last slot.
CREATE TABLE rollout_links (
  id               uuid PRIMARY KEY,
  org_id           uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
  display_name     text NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
  zone_id          uuid NOT NULL,
  tags             jsonb NOT NULL DEFAULT '[]',
  needs_approval   boolean NOT NULL DEFAULT true,
  allow_probing    boolean NOT NULL DEFAULT false,
  max_devices      integer NOT NULL CHECK (max_devices BETWEEN 1 AND 10000),
  devices_enrolled integer NOT NULL DEFAULT 0 CHECK (devices_enrolled >= 0),
  expires_at       timestamptz NOT NULL,
  revoked_at       timestamptz,
  revoked_by       uuid REFERENCES users(id) ON DELETE SET NULL,
  created_by       uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (org_id, id),
  -- Not a cascade (fix round 1, finding 6): a zone does not take its links
  -- (and their devices' waiting state) with it. Nothing deletes a zone
  -- today but its organization, which removes both.
  FOREIGN KEY (org_id, zone_id) REFERENCES zones (org_id, id)
);
CREATE INDEX rollout_links_org_idx ON rollout_links (org_id, created_at);

-- A pairing code: stored as its SHA-256, valid for minutes, used once.
CREATE TABLE rollout_pairings (
  id         uuid PRIMARY KEY,
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  link_id    uuid NOT NULL,
  code_hash  bytea NOT NULL UNIQUE,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (org_id, link_id) REFERENCES rollout_links (org_id, id) ON DELETE CASCADE
);
CREATE INDEX rollout_pairings_link_idx ON rollout_pairings (org_id, link_id, expires_at);

-- One row per host a link enrolled. approved_at NULL is a device waiting
-- for approval; deleting the host (a rejection deletes it) removes the row.
-- notified_at is when a device notification first counted it (00152).
CREATE TABLE rollout_devices (
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  host_id     uuid NOT NULL,
  link_id     uuid NOT NULL,
  enrolled_at timestamptz NOT NULL DEFAULT now(),
  approved_at timestamptz,
  approved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  notified_at timestamptz,
  PRIMARY KEY (org_id, host_id),
  FOREIGN KEY (org_id, host_id) REFERENCES hosts (org_id, id) ON DELETE CASCADE,
  -- Links are never deleted; only the organization removes them, and the
  -- devices with them through org_id.
  FOREIGN KEY (org_id, link_id) REFERENCES rollout_links (org_id, id)
);
CREATE INDEX rollout_devices_link_idx ON rollout_devices (org_id, link_id);
CREATE INDEX rollout_devices_waiting_idx ON rollout_devices (org_id, enrolled_at) WHERE approved_at IS NULL;

ALTER TABLE rollout_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE rollout_links FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON rollout_links
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON rollout_links
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE rollout_pairings ENABLE ROW LEVEL SECURITY;
ALTER TABLE rollout_pairings FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON rollout_pairings
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON rollout_pairings
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

ALTER TABLE rollout_devices ENABLE ROW LEVEL SECURITY;
ALTER TABLE rollout_devices FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON rollout_devices
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON rollout_devices
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- The enrolment token a pairing exchange mints is bound to its link: the
-- claim hands it to the link (internal/rollout) instead of creating a
-- server host. NULL for every other token and every existing row; added
-- without a default, a catalog change.
ALTER TABLE agent_enrollments ADD COLUMN rollout_link_id uuid;
ALTER TABLE agent_enrollments ADD CONSTRAINT agent_enrollments_rollout_link_fk
  FOREIGN KEY (org_id, rollout_link_id) REFERENCES rollout_links (org_id, id) ON DELETE CASCADE;
CREATE INDEX agent_enrollments_rollout_link_idx ON agent_enrollments (org_id, rollout_link_id) WHERE rollout_link_id IS NOT NULL;

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DROP INDEX agent_enrollments_rollout_link_idx;
ALTER TABLE agent_enrollments DROP CONSTRAINT agent_enrollments_rollout_link_fk;
ALTER TABLE agent_enrollments DROP COLUMN rollout_link_id;
DROP TABLE rollout_devices;
DROP TABLE rollout_pairings;
DROP TABLE rollout_links;
