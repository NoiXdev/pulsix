-- +goose Up
-- The resolve generation (backlog 3.19): a token per organization that is
-- replaced by every write to what checks.Service.ResolveHost reads — check
-- definitions (shared definitions' projections included), monitoring
-- groups, host tags of both sources, and hosts (existence and the monitored
-- flag) — in the writing transaction. The heartbeat's resolve caches the
-- organization's inputs under the token it read before loading them and
-- reuses them while the token is unchanged, so a converged fleet no longer
-- costs a full resolve per heartbeat, and a write through any manager, or
-- plain SQL, is seen by every manager's next heartbeat.
--
-- A column on organizations rather than a table of its own: organizations
-- carries no org_id and so no row-level security, and a restore that COPYs
-- the inputs (whose triggers fire) only ever UPDATEs a row here, which
-- cannot collide with the backed-up rows the way an INSERT into a separate
-- table could. A random uuid rather than a counter: a restored or reset
-- counter could repeat a value a running manager has cached.
ALTER TABLE organizations ADD COLUMN check_resolve_generation uuid NOT NULL DEFAULT gen_random_uuid();

-- Row-level AFTER triggers replace the token of the row's organization (of
-- both rows' organizations should an UPDATE ever move one), once per
-- transaction and organization: the first such write in a transaction
-- replaces it and marks the organization in a transaction-local setting,
-- and later writes in the same transaction see the mark and leave the row
-- alone. That keeps a transaction writing many inputs of one organization
-- (a shared definition projected into every organization, a host delete
-- cascading to its tags, a restore's load) to one UPDATE per organization
-- instead of one per row. The token still changes with the transaction's
-- commit, which is all a reader can see. A savepoint rolled back takes its
-- UPDATE and its mark with it.
--
-- An UPDATE that changes nothing the resolve reads does not fire: the
-- fact-tag upsert rewrites an unchanged value on every facts push, and
-- hosts are updated for their facts, name, address and revision far more
-- often than their monitored flag. Cascades (a host's tags, a group's or
-- host's definitions) fire the child's own trigger. A row-level trigger
-- does not fire on TRUNCATE; nothing in the product truncates these tables
-- (00063 notes the same for check_definitions).
-- +goose StatementBegin
CREATE FUNCTION replace_check_resolve_generation_once(org uuid) RETURNS void AS $$
DECLARE
  mark text := 'pulsix_rgen.o' || replace(org::text, '-', '');
BEGIN
  IF COALESCE(current_setting(mark, true), '') = '1' THEN
    RETURN;
  END IF;
  UPDATE organizations SET check_resolve_generation = gen_random_uuid() WHERE id = org;
  PERFORM set_config(mark, '1', true);
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION replace_check_resolve_generation() RETURNS trigger AS $$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    PERFORM replace_check_resolve_generation_once(OLD.org_id);
  END IF;
  IF TG_OP = 'INSERT' OR (TG_OP = 'UPDATE' AND NEW.org_id IS DISTINCT FROM OLD.org_id) THEN
    PERFORM replace_check_resolve_generation_once(NEW.org_id);
  END IF;
  RETURN NULL;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER check_definitions_resolve_generation_ins_del
  AFTER INSERT OR DELETE ON check_definitions
  FOR EACH ROW EXECUTE FUNCTION replace_check_resolve_generation();
CREATE TRIGGER check_definitions_resolve_generation_upd
  AFTER UPDATE ON check_definitions
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION replace_check_resolve_generation();

CREATE TRIGGER monitoring_groups_resolve_generation_ins_del
  AFTER INSERT OR DELETE ON monitoring_groups
  FOR EACH ROW EXECUTE FUNCTION replace_check_resolve_generation();
CREATE TRIGGER monitoring_groups_resolve_generation_upd
  AFTER UPDATE ON monitoring_groups
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION replace_check_resolve_generation();

CREATE TRIGGER host_tags_resolve_generation_ins_del
  AFTER INSERT OR DELETE ON host_tags
  FOR EACH ROW EXECUTE FUNCTION replace_check_resolve_generation();
CREATE TRIGGER host_tags_resolve_generation_upd
  AFTER UPDATE ON host_tags
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION replace_check_resolve_generation();

CREATE TRIGGER hosts_resolve_generation_ins_del
  AFTER INSERT OR DELETE ON hosts
  FOR EACH ROW EXECUTE FUNCTION replace_check_resolve_generation();
CREATE TRIGGER hosts_resolve_generation_upd
  AFTER UPDATE ON hosts
  FOR EACH ROW WHEN (OLD.monitored IS DISTINCT FROM NEW.monitored OR OLD.org_id IS DISTINCT FROM NEW.org_id)
  EXECUTE FUNCTION replace_check_resolve_generation();

-- +goose Down
DROP TRIGGER hosts_resolve_generation_upd ON hosts;
DROP TRIGGER hosts_resolve_generation_ins_del ON hosts;
DROP TRIGGER host_tags_resolve_generation_upd ON host_tags;
DROP TRIGGER host_tags_resolve_generation_ins_del ON host_tags;
DROP TRIGGER monitoring_groups_resolve_generation_upd ON monitoring_groups;
DROP TRIGGER monitoring_groups_resolve_generation_ins_del ON monitoring_groups;
DROP TRIGGER check_definitions_resolve_generation_upd ON check_definitions;
DROP TRIGGER check_definitions_resolve_generation_ins_del ON check_definitions;
DROP FUNCTION replace_check_resolve_generation();
DROP FUNCTION replace_check_resolve_generation_once(uuid);
ALTER TABLE organizations DROP COLUMN check_resolve_generation;
