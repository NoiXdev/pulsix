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
-- A retry that repeats kept values keeps them no longer than the run it
-- retries did: overrides_kept_cap is that run's overrides_kept_until, so a
-- chain of retries holds the values at most KeptOverridesFor after the
-- first failure. NULL: no cap (the first run of the chain).
ALTER TABLE jobs ADD COLUMN overrides_kept_cap timestamptz;
-- The schedule or webhook trigger the kept values came from, inherited by
-- retries that repeat them: deleting it ends what its runs kept (the
-- reaper's sweep). No foreign key: a job outlives what started it.
ALTER TABLE jobs ADD COLUMN overrides_source_ref uuid;
-- A run that keeps its values always names where they came from, so the
-- sweep and the retry can tell when that source is gone. Every existing
-- row has keep_overrides false, so nothing needs repairing first.
ALTER TABLE jobs ADD CONSTRAINT jobs_kept_overrides_source_check
  CHECK (NOT keep_overrides OR overrides_source_ref IS NOT NULL);

-- The reaper's sweep finds the kept payloads past their time.
CREATE INDEX jobs_overrides_kept_until_idx ON jobs (overrides_kept_until)
  WHERE overrides_kept_until IS NOT NULL AND payload IS NOT NULL;

-- +goose Down
DROP INDEX jobs_overrides_kept_until_idx;
ALTER TABLE jobs DROP CONSTRAINT jobs_kept_overrides_source_check;
ALTER TABLE jobs DROP COLUMN overrides_source_ref;
ALTER TABLE jobs DROP COLUMN overrides_kept_cap;
ALTER TABLE jobs DROP COLUMN overrides_kept_until;
ALTER TABLE jobs DROP COLUMN keep_overrides;
