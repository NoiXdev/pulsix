-- +goose Up
-- The organization a shared repository came from (backlog 2.149). An
-- instance admin can turn an organization's own repository into a shared
-- one ("Make shared"): the row becomes that organization's projection and
-- this column remembers the organization, so "Make organization-only" can
-- offer it back by default. NULL for a definition created as shared from
-- the start, and for one whose origin organization was deleted (SET NULL:
-- the definition outlives it like any other). Additive and nullable, so an
-- older manager reads and writes shared_repos exactly as before.
ALTER TABLE shared_repos
  ADD COLUMN origin_org_id uuid REFERENCES organizations (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE shared_repos DROP COLUMN origin_org_id;
