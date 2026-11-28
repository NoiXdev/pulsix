-- +goose Up
-- The results the agent dropped from its disconnect buffers (backlog
-- 3.27), as its heartbeat reports them: the totals since the agent process
-- started (result_drops_since), check and probe results apart, replaced by
-- every heartbeat; and the latest loss of check results — how many, and the
-- oldest and newest of the dropped samples' own timestamps, the gap they
-- leave in the host's graphs — replaced only by a heartbeat that carries
-- one, so it outlives an agent restart.
--
-- NULL totals mean the agent never reported them — every row right after
-- the upgrade, and an agent older than the count for ever — which the GUI
-- shows as "not reported", not as zero. A re-enrollment resets all six
-- with the other reports (UpsertHostAgent); a renewal keeps them.
-- Nullable and without a default, the ADD COLUMNs touch only the catalog,
-- and the CHECKs pass every existing row.
ALTER TABLE host_agents
  ADD COLUMN result_drops_since timestamptz,
  ADD COLUMN dropped_check_results bigint CHECK (dropped_check_results >= 0),
  ADD COLUMN dropped_probe_results bigint CHECK (dropped_probe_results >= 0),
  ADD COLUMN check_loss_count bigint CHECK (check_loss_count > 0),
  ADD COLUMN check_loss_oldest timestamptz,
  ADD COLUMN check_loss_newest timestamptz,
  ADD CONSTRAINT host_agents_check_loss_whole CHECK (
    (check_loss_count IS NULL AND check_loss_oldest IS NULL AND check_loss_newest IS NULL)
    OR (check_loss_count IS NOT NULL AND check_loss_oldest IS NOT NULL AND check_loss_newest IS NOT NULL
        AND check_loss_oldest <= check_loss_newest));

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
ALTER TABLE host_agents
  DROP CONSTRAINT host_agents_check_loss_whole,
  DROP COLUMN check_loss_newest,
  DROP COLUMN check_loss_oldest,
  DROP COLUMN check_loss_count,
  DROP COLUMN dropped_probe_results,
  DROP COLUMN dropped_check_results,
  DROP COLUMN result_drops_since;
