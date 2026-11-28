-- +goose Up
ALTER TABLE media_files ADD COLUMN discovered_live boolean NOT NULL DEFAULT false;
-- +goose Down
ALTER TABLE media_files DROP COLUMN discovered_live;
