-- +goose Up
-- A requeue's backoff (backlog 2.164). A job whose claim met a database
-- failure goes back to the queue (backlog 2.160) with not_before set to the
-- manager's time plus a growing delay; the claim passes over a job whose
-- not_before is after the claiming manager's time, and clears it on the job
-- it claims. NULL: no backoff (every other queued job). Nothing is
-- backfilled, and an older manager ignores the column.
ALTER TABLE jobs ADD COLUMN not_before timestamptz;

-- +goose Down
ALTER TABLE jobs DROP COLUMN not_before;
