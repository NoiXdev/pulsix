-- +goose Up
-- A monitoring group's selector can name the host's kind (backlog 3.59:
-- host.kind = client), so a change of hosts.kind changes which hosts a
-- group resolves to and must replace the organization's resolve generation
-- (00143) like a tag change does. 00143's hosts_resolve_generation_upd
-- fires only on the monitored flag and org_id; this trigger beside it
-- fires on kind. A write changing both still updates the organization's
-- row once: the function marks the organization for the transaction.
CREATE TRIGGER hosts_resolve_generation_kind_upd
  AFTER UPDATE ON hosts
  FOR EACH ROW WHEN (OLD.kind IS DISTINCT FROM NEW.kind)
  EXECUTE FUNCTION replace_check_resolve_generation();

-- +goose Down
DROP TRIGGER hosts_resolve_generation_kind_upd ON hosts;
