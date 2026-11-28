-- +goose Up
-- Manual members and exclusions of monitoring groups (backlog 4.1). A
-- group's hosts are the hosts its selector matches, plus the hosts added
-- here, minus the hosts excluded here (internal/checks memberSet). One row
-- per (group, host): a host is either added or excluded, never both, and
-- removing the row hands the host back to the selector.
--
-- Both parents are referenced on the composite (org_id, id), so a row can
-- never pair one organization's group with another organization's host,
-- and deleting the group or the host deletes its rows.
CREATE TABLE monitoring_group_hosts (
  org_id     uuid NOT NULL,
  group_id   uuid NOT NULL,
  host_id    uuid NOT NULL,
  mode       text NOT NULL CHECK (mode IN ('added', 'excluded')),
  -- When the host got its current mode: set on insert and on a change of
  -- mode, left alone when the same mode is set again.
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (group_id, host_id),
  FOREIGN KEY (org_id, group_id) REFERENCES monitoring_groups (org_id, id) ON DELETE CASCADE,
  FOREIGN KEY (org_id, host_id) REFERENCES hosts (org_id, id) ON DELETE CASCADE
);
-- The host-delete cascade and the organization-wide read.
CREATE INDEX monitoring_group_hosts_host_idx ON monitoring_group_hosts (org_id, host_id);

ALTER TABLE monitoring_group_hosts ENABLE ROW LEVEL SECURITY;
ALTER TABLE monitoring_group_hosts FORCE ROW LEVEL SECURITY;
CREATE POLICY org_isolation ON monitoring_group_hosts
  USING (org_id = NULLIF(current_setting('pulsix.org_id', true), '')::uuid);
CREATE POLICY org_isolation_bypass ON monitoring_group_hosts
  USING (current_setting('pulsix.org_id', true) IS NULL OR current_setting('pulsix.org_id', true) = '');

-- A row changes which hosts a group resolves to, so it replaces the
-- organization's resolve generation (00143) like a selector or tag write,
-- once per transaction and organization.
CREATE TRIGGER monitoring_group_hosts_resolve_generation_ins_del
  AFTER INSERT OR DELETE ON monitoring_group_hosts
  FOR EACH ROW EXECUTE FUNCTION replace_check_resolve_generation();
CREATE TRIGGER monitoring_group_hosts_resolve_generation_upd
  AFTER UPDATE ON monitoring_group_hosts
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION replace_check_resolve_generation();

-- +goose Down
DROP TABLE monitoring_group_hosts;
