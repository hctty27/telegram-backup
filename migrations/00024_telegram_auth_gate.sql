-- +goose Up
ALTER TABLE telegram_accounts ADD COLUMN auth_required boolean NOT NULL DEFAULT false;
-- +goose Down
ALTER TABLE telegram_accounts DROP COLUMN auth_required;
