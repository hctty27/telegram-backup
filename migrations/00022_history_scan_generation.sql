-- +goose Up
ALTER TABLE sync_checkpoints
 ADD COLUMN scan_generation bigint NOT NULL DEFAULT 0,
 ADD COLUMN history_scanned_messages bigint NOT NULL DEFAULT 0,
 ADD COLUMN last_scan_error text,
 ADD COLUMN last_scan_error_at timestamptz;
-- +goose Down
ALTER TABLE sync_checkpoints DROP COLUMN last_scan_error_at, DROP COLUMN last_scan_error, DROP COLUMN history_scanned_messages, DROP COLUMN scan_generation;
