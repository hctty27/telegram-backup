-- +goose Up
ALTER TABLE telegram_accounts
 ADD COLUMN network_wait_until timestamptz NOT NULL DEFAULT '-infinity',
 ADD COLUMN network_failures integer NOT NULL DEFAULT 0 CHECK(network_failures BETWEEN 0 AND 3);
-- +goose Down
ALTER TABLE telegram_accounts DROP COLUMN network_failures, DROP COLUMN network_wait_until;
