-- +goose Up
-- Nested monitoring groups (backlog 4.1a, spec 2026-12-02): a group may hang
-- under a parent group of the same organization, at most five levels deep
-- and never under itself or one of its descendants. A child with a parent
-- has a membership mode: within_parent filters its selector and added hosts
-- to the parent's own members, independent lets them decide alone. A
-- top-level group has no mode.
--
-- The parent is referenced on the composite (org_id, id), so a group can
-- never hang under another organization's group. The reference is deferred
-- to the end of the transaction: deleting a group moves its children up in
-- a statement-level trigger (below), which runs after the statement, and an
-- immediate check would refuse the delete before the trigger could run.
ALTER TABLE monitoring_groups ADD COLUMN parent_id uuid NULL;
ALTER TABLE monitoring_groups ADD COLUMN membership_mode text NULL
  CHECK (membership_mode IN ('within_parent', 'independent'));
ALTER TABLE monitoring_groups ADD CONSTRAINT monitoring_groups_mode_with_parent
  CHECK ((parent_id IS NULL) = (membership_mode IS NULL));
ALTER TABLE monitoring_groups ADD CONSTRAINT monitoring_groups_parent_fkey
  FOREIGN KEY (org_id, parent_id) REFERENCES monitoring_groups (org_id, id)
  DEFERRABLE INITIALLY DEFERRED;
CREATE INDEX monitoring_groups_parent_idx ON monitoring_groups (org_id, parent_id);

-- The tree guard: no cycle, no depth over five (a top-level group has depth
-- one). It takes a transaction-level advisory lock per organization first,
-- so two transactions moving groups of one organization run their checks
-- one after the other, and each walk reads what the other committed (every
-- statement takes a fresh snapshot under READ COMMITTED). Refusals are
-- check_violation naming the constraint monitoring_groups_tree, which the
-- store maps to invalid input.
-- +goose StatementBegin
CREATE FUNCTION monitoring_groups_tree_guard() RETURNS trigger AS $$
DECLARE
  cur uuid := NEW.parent_id;
  depth int := 1;
  height int;
BEGIN
  IF NEW.parent_id IS NULL THEN
    RETURN NEW;
  END IF;
  PERFORM pg_advisory_xact_lock(hashtext('pulsix.monitoring_groups_tree'), hashtext(NEW.org_id::text));
  WHILE cur IS NOT NULL LOOP
    IF cur = NEW.id THEN
      RAISE EXCEPTION 'a monitoring group cannot hang under itself or one of its descendants'
        USING ERRCODE = 'check_violation', CONSTRAINT = 'monitoring_groups_tree';
    END IF;
    depth := depth + 1;
    IF depth > 5 THEN
      RAISE EXCEPTION 'monitoring groups nest at most 5 levels deep'
        USING ERRCODE = 'check_violation', CONSTRAINT = 'monitoring_groups_tree';
    END IF;
    SELECT parent_id INTO cur FROM monitoring_groups WHERE org_id = NEW.org_id AND id = cur;
  END LOOP;
  -- The levels below the group move with it (an insert has none).
  WITH RECURSIVE below(id, level) AS (
    SELECT id, 1 FROM monitoring_groups WHERE org_id = NEW.org_id AND parent_id = NEW.id
    UNION ALL
    SELECT g.id, b.level + 1 FROM monitoring_groups g JOIN below b ON g.parent_id = b.id
    WHERE g.org_id = NEW.org_id AND b.level < 5
  )
  SELECT COALESCE(max(level), 0) INTO height FROM below;
  IF depth + height > 5 THEN
    RAISE EXCEPTION 'monitoring groups nest at most 5 levels deep'
      USING ERRCODE = 'check_violation', CONSTRAINT = 'monitoring_groups_tree';
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER monitoring_groups_tree_guard
  BEFORE INSERT OR UPDATE OF parent_id ON monitoring_groups
  FOR EACH ROW EXECUTE FUNCTION monitoring_groups_tree_guard();

-- Deleting a group moves its children up to its own parent, or to the top
-- level (mode cleared) when it had none — whatever deletes it: this
-- release's service, an older manager during a rolling upgrade, or plain
-- SQL. A statement-level trigger over the deleted rows, so a statement that
-- deletes a group and its parent together moves the survivors to their
-- nearest surviving ancestor, and an organization's cascade (which deletes
-- every group) has no survivor to move. The UPDATE fires the resolve
-- generation trigger (00143) like any other parent change.
-- +goose StatementBegin
CREATE FUNCTION monitoring_groups_reparent() RETURNS trigger AS $$
BEGIN
  WITH RECURSIVE up(id, target) AS (
    SELECT g.id, g.parent_id FROM gone g
    UNION ALL
    SELECT u.id, g.parent_id FROM up u JOIN gone g ON g.id = u.target
  ), nearest AS (
    SELECT u.id, u.target FROM up u
    WHERE u.target IS NULL OR NOT EXISTS (SELECT 1 FROM gone g WHERE g.id = u.target)
  )
  UPDATE monitoring_groups c
  SET parent_id = n.target,
      membership_mode = CASE WHEN n.target IS NULL THEN NULL ELSE c.membership_mode END,
      updated_at = now()
  FROM nearest n
  WHERE c.parent_id = n.id;
  RETURN NULL;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER monitoring_groups_reparent
  AFTER DELETE ON monitoring_groups
  REFERENCING OLD TABLE AS gone
  FOR EACH STATEMENT EXECUTE FUNCTION monitoring_groups_reparent();

-- +goose Down
DROP TRIGGER monitoring_groups_reparent ON monitoring_groups;
DROP FUNCTION monitoring_groups_reparent();
DROP TRIGGER monitoring_groups_tree_guard ON monitoring_groups;
DROP FUNCTION monitoring_groups_tree_guard();
DROP INDEX monitoring_groups_parent_idx;
ALTER TABLE monitoring_groups DROP CONSTRAINT monitoring_groups_parent_fkey;
ALTER TABLE monitoring_groups DROP CONSTRAINT monitoring_groups_mode_with_parent;
ALTER TABLE monitoring_groups DROP COLUMN membership_mode;
ALTER TABLE monitoring_groups DROP COLUMN parent_id;
