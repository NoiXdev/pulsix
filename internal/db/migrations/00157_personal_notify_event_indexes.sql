-- +goose NO TRANSACTION
-- +goose Up
-- The indexes the personal notifier reads alert_events by (backlog 4.44a
-- fix round 1, F2, F9): recorded_at alone for the installation-wide scan
-- of what was written since the last pass, (org_id, recorded_at) for one
-- organization's pass. Built CONCURRENTLY, outside a transaction, so the
-- upgrade does not hold alert writes while it reads alert_events once.
-- Each is dropped first: an attempt that failed half-way leaves an
-- invalid index of the same name, and goose runs this file again.
DROP INDEX CONCURRENTLY IF EXISTS alert_events_recorded_idx;
CREATE INDEX CONCURRENTLY alert_events_recorded_idx ON alert_events (recorded_at) WHERE recorded_at IS NOT NULL;
DROP INDEX CONCURRENTLY IF EXISTS alert_events_org_recorded_idx;
CREATE INDEX CONCURRENTLY alert_events_org_recorded_idx ON alert_events (org_id, recorded_at) WHERE recorded_at IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS alert_events_org_recorded_idx;
DROP INDEX CONCURRENTLY IF EXISTS alert_events_recorded_idx;
