-- +goose Up
-- Rules and alerts on single vantage points (backlog 3.77, plan
-- docs/superpowers/plans/2026-11-28-rules-per-vantage-3.77.md R1, R5, R12).
--
-- A tuple gains a fourth dimension, its vantage: '' is the check's
-- combined result (every row written before this migration, and every row
-- of a check without vantage points), 'manager' or an agent's host id is
-- one vantage point's own result — the identity probe_current (00098)
-- already uses. check_states, check_state_changes and alerts carry it, so
-- the engine keeps one state per (host, check, item, metric, vantage) and
-- one open alert per such subject.
--
-- Nothing is rewritten: the columns have a constant default (a catalog
-- change), the CHECKs pass on '' and the widened keys hold every existing
-- row. An older manager refuses to start on this schema
-- (db.CheckSchemaNotNewer). One still running while the new one migrates
-- fails its state upserts, whose ON CONFLICT target no longer matches a
-- unique index, and logs evaluation errors until it is stopped; it writes
-- no wrong state. Stop every manager instance first (docs/upgrades.md).

-- 1. Rules: per_vantage judges each vantage point of a check separately
--    (and never the combined result); vantage narrows it to one point.
ALTER TABLE check_rules ADD COLUMN per_vantage boolean NOT NULL DEFAULT false;
ALTER TABLE check_rules ADD COLUMN vantage text;
ALTER TABLE check_rules ADD CONSTRAINT check_rules_vantage_check CHECK (
  vantage IS NULL OR (per_vantage AND (
    vantage = 'manager' OR vantage ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$')));

-- The CHECKs on check_states and alerts are added NOT VALID (review
-- finding 4): they hold for every row written from now on, and every
-- existing row carries the column's default '', which passes them by
-- construction, so validating would only add a scan of both tables — alerts
-- has no retention — under the ACCESS EXCLUSIVE lock this migration already
-- holds for the key changes (which read every row anyway, to rebuild). They are not VALIDATEd later either: a VALIDATE in
-- this transaction scans under the same lock, and one in a later migration
-- would scan again for nothing; 00032, 00050, 00057 and 00062 leave their
-- NOT VALID CHECKs the same way. check_rules is small and validated.

-- 2. States. The primary key is widened by the vantage; the index is
--    rebuilt under a lock on check_states (one row per tuple, small).
ALTER TABLE check_states ADD COLUMN vantage text NOT NULL DEFAULT '';
ALTER TABLE check_states ADD CONSTRAINT check_states_vantage_check CHECK (
  vantage = '' OR vantage = 'manager' OR vantage ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$') NOT VALID;
ALTER TABLE check_states DROP CONSTRAINT check_states_pkey,
  ADD PRIMARY KEY (host_id, check_key, item, metric, vantage);

-- check_state_changes is a hypertable written only by the evaluator; no
-- CHECK (it would scan every chunk), and its lookup index's
-- (org_id, host_id, ...) prefix still serves the per-tuple reads.
ALTER TABLE check_state_changes ADD COLUMN vantage text NOT NULL DEFAULT '';

-- 3. Alerts: one open alert per subject, vantage included. Cluster
--    subjects (00141) are never per vantage and keep their own index.
ALTER TABLE alerts ADD COLUMN vantage text NOT NULL DEFAULT '';
ALTER TABLE alerts ADD CONSTRAINT alerts_vantage_check CHECK (
  vantage = '' OR ((scope = 'tuple' AND cluster_id IS NULL) AND (
    vantage = 'manager' OR vantage ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'))) NOT VALID;
DROP INDEX alerts_one_open_per_subject;
CREATE UNIQUE INDEX alerts_one_open_per_subject
  ON alerts (host_id, scope, check_key, item, metric, vantage) WHERE closed_at IS NULL;

-- +goose Down
DROP INDEX alerts_one_open_per_subject;
CREATE UNIQUE INDEX alerts_one_open_per_subject
  ON alerts (host_id, scope, check_key, item, metric) WHERE closed_at IS NULL;
ALTER TABLE alerts DROP CONSTRAINT alerts_vantage_check;
ALTER TABLE alerts DROP COLUMN vantage;
ALTER TABLE check_state_changes DROP COLUMN vantage;
ALTER TABLE check_states DROP CONSTRAINT check_states_pkey,
  ADD PRIMARY KEY (host_id, check_key, item, metric);
ALTER TABLE check_states DROP CONSTRAINT check_states_vantage_check;
ALTER TABLE check_states DROP COLUMN vantage;
ALTER TABLE check_rules DROP CONSTRAINT check_rules_vantage_check;
ALTER TABLE check_rules DROP COLUMN vantage;
ALTER TABLE check_rules DROP COLUMN per_vantage;
