-- +goose Up
ALTER TABLE telegram_accounts ADD COLUMN network_backoff_level integer NOT NULL DEFAULT 0 CHECK(network_backoff_level BETWEEN 0 AND 5);
ALTER TABLE storage_remotes ADD COLUMN cooldown_level integer NOT NULL DEFAULT 0 CHECK(cooldown_level BETWEEN 0 AND 5);
-- +goose Down
ALTER TABLE storage_remotes DROP COLUMN cooldown_level;
ALTER TABLE telegram_accounts DROP COLUMN network_backoff_level;
