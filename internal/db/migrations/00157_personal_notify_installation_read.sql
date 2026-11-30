-- +goose Up
-- The organization's notification defaults page (backlog 4.44d) runs
-- bound to the organization, where the org_isolation pair hides the
-- installation defaults (they carry no organization), yet they are what
-- an organization default inherits. This policy lets every scope read
-- those rows, and only those: it is FOR SELECT, so writing them still
-- needs an unscoped session, and person-layer rows (also without an
-- organization) stay hidden. Permissive policies combine with OR, so the
-- org_isolation pair is unchanged for every other row.
CREATE POLICY installation_defaults_read ON personal_notify_prefs
  FOR SELECT USING (layer = 'installation');

-- +goose Down
DROP POLICY installation_defaults_read ON personal_notify_prefs;
