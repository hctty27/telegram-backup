-- +goose Up
-- Preserve legacy partially enabled strategies without implicitly starting work.
-- This is a derived desired state, not the observed worker lifecycle.
ALTER TABLE backup_policies ADD COLUMN desired_state text GENERATED ALWAYS AS (
 CASE WHEN stopped_at IS NOT NULL THEN 'stopped'
 WHEN enabled AND download_enabled AND upload_enabled THEN 'running'
 WHEN NOT enabled AND NOT download_enabled AND NOT upload_enabled THEN 'paused'
 ELSE 'legacy_partial' END
) STORED;
-- +goose Down
ALTER TABLE backup_policies DROP COLUMN desired_state;
