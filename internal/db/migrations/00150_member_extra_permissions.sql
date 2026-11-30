-- +goose Up
-- Per-member extra permissions (backlog 3.137a, spec 2026-11-28 agent
-- rollout link, goal 1): a membership keeps its role and can carry extra
-- permissions on top, one row per member and permission. Which permissions
-- may be held this way is an allow-list in internal/tenancy/extras.go, not a
-- CHECK here, so making another permission grantable needs no migration; a
-- stored name the release does not list grants nothing.
--
-- The composite foreign key to the membership is what removes a member's
-- extras when the membership ends (a member removed or leaving), so
-- rejoining never revives them.
CREATE TABLE org_member_permissions (
  org_id     uuid NOT NULL,
  user_id    uuid NOT NULL,
  permission text NOT NULL CHECK (permission <> '' AND length(permission) <= 64),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, user_id, permission),
  FOREIGN KEY (org_id, user_id) REFERENCES org_memberships (org_id, user_id) ON DELETE CASCADE
);

ALTER TABLE org_member_permissions ENABLE ROW LEVEL SECURITY;
ALTER TABLE org_member_permissions FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON org_member_permissions
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON org_member_permissions
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- +goose Down
DROP TABLE org_member_permissions;
