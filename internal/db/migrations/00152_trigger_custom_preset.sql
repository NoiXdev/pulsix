-- +goose Up
-- Webhook trigger sender preset `custom` (backlog 2.151): the trigger's own
-- auth (hmac or token), signature header, signature prefix and, with hmac,
-- timestamp header. auth and signature_header already exist; for a custom
-- trigger they hold its settings instead of the preset's derived values.
-- signature_prefix holds the custom prefix and stays '' for every fixed
-- preset, whose prefix is fixed in the code. Widen-only and a column with a
-- constant default: every stored row passes, nothing is rewritten.
--
-- Version skew: a manager older than this release reads a custom row like
-- any other (listing, settling and the GUI are unaffected) but cannot
-- resolve the preset, so it rejects that trigger's deliveries as an
-- authentication failure and refuses to save the trigger. Only that
-- trigger is affected; docs/upgrades.md says to create custom triggers
-- once every manager runs this release.
ALTER TABLE job_triggers DROP CONSTRAINT job_triggers_preset_check;
ALTER TABLE job_triggers ADD CONSTRAINT job_triggers_preset_check
  CHECK (preset IN ('pulsix', 'github', 'gitea', 'gitlab', 'bearer', 'custom'));
ALTER TABLE job_triggers ADD COLUMN signature_prefix text NOT NULL DEFAULT '';

-- +goose Down
-- Development databases only (docs/upgrades.md: migrations only go up).
DELETE FROM job_triggers WHERE preset = 'custom';
ALTER TABLE job_triggers DROP COLUMN signature_prefix;
ALTER TABLE job_triggers DROP CONSTRAINT job_triggers_preset_check;
ALTER TABLE job_triggers ADD CONSTRAINT job_triggers_preset_check
  CHECK (preset IN ('pulsix', 'github', 'gitea', 'gitlab', 'bearer'));
