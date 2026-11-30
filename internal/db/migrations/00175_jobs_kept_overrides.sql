-- +goose Up
-- A failed run's overrides kept for its retry (backlog 2.55). keep_overrides
-- marks, at enqueue, a real run whose limit or extra vars a schedule or a
-- webhook set and that sets no secret-typed field; when such a run ends
-- failed or error, the terminal transition keeps its sealed payload instead
-- of wiping it and stamps overrides_kept_until. The reaper wipes the payload
-- once that time has passed, and a retry never reads one past it. The
-- payload stays sealed under the job's own key; nothing else is stored.
ALTER TABLE jobs ADD COLUMN keep_overrides boolean NOT NULL DEFAULT false;
ALTER TABLE jobs ADD COLUMN overrides_kept_until timestamptz;

-- The reaper's sweep finds the kept payloads past their time.
CREATE INDEX jobs_overrides_kept_until_idx ON jobs (overrides_kept_until)
  WHERE overrides_kept_until IS NOT NULL AND payload IS NOT NULL;

-- +goose Down
DROP INDEX jobs_overrides_kept_until_idx;
ALTER TABLE jobs DROP COLUMN overrides_kept_until;
ALTER TABLE jobs DROP COLUMN keep_overrides;
