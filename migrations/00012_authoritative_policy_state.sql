-- +goose Up
-- Retain the computed values and legacy flags. No existing policy is started.
ALTER TABLE backup_policies ALTER COLUMN desired_state DROP EXPRESSION;
ALTER TABLE backup_policies ALTER COLUMN desired_state SET NOT NULL;
ALTER TABLE backup_policies ADD CONSTRAINT policy_state_consistent CHECK (
 desired_state = CASE WHEN stopped_at IS NOT NULL THEN 'stopped'
 WHEN enabled AND download_enabled AND upload_enabled THEN 'running'
 WHEN NOT enabled AND NOT download_enabled AND NOT upload_enabled THEN 'paused'
 ELSE 'legacy_partial' END
 AND (desired_state <> 'stopped' OR NOT (enabled OR download_enabled OR upload_enabled))
);
-- +goose Down
ALTER TABLE backup_policies DROP CONSTRAINT policy_state_consistent;
ALTER TABLE backup_policies DROP COLUMN desired_state;
ALTER TABLE backup_policies ADD COLUMN desired_state text GENERATED ALWAYS AS (
 CASE WHEN stopped_at IS NOT NULL THEN 'stopped'
 WHEN enabled AND download_enabled AND upload_enabled THEN 'running'
 WHEN NOT enabled AND NOT download_enabled AND NOT upload_enabled THEN 'paused'
 ELSE 'legacy_partial' END
) STORED;
