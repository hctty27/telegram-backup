-- +goose Up
ALTER TABLE storage_remotes
 ADD COLUMN cooldown_until timestamptz NOT NULL DEFAULT '-infinity',
 ADD COLUMN cooldown_code text NOT NULL DEFAULT '' CHECK(cooldown_code IN ('','DRIVE_RATE_LIMIT','DRIVE_AUTHORIZATION','DRIVE_QUOTA'));
-- +goose Down
ALTER TABLE storage_remotes DROP COLUMN cooldown_code, DROP COLUMN cooldown_until;
