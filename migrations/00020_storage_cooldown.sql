-- +goose Up
ALTER TABLE storage_remotes
 ADD COLUMN cooldown_until timestamptz NOT NULL DEFAULT '-infinity',
 ADD COLUMN cooldown_code text NOT NULL DEFAULT '' CHECK(cooldown_code IN ('','DRIVE_RATE_LIMIT','DRIVE_AUTHORIZATION','DRIVE_QUOTA','DRIVE_NETWORK')),
 ADD COLUMN network_failures integer NOT NULL DEFAULT 0 CHECK(network_failures BETWEEN 0 AND 3);
-- +goose Down
ALTER TABLE storage_remotes DROP COLUMN network_failures, DROP COLUMN cooldown_code, DROP COLUMN cooldown_until;
