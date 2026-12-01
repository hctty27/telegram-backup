-- +goose Up
CREATE TABLE backup_exclusions (
 message_id bigint NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
 attachment_key text NOT NULL,
 reason text NOT NULL DEFAULT 'user',
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(message_id,attachment_key)
);
CREATE INDEX backup_exclusions_created_idx ON backup_exclusions(created_at DESC);
-- +goose Down
-- Do not silently reactivate files that an operator explicitly excluded.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM backup_exclusions) THEN
  RAISE EXCEPTION 'export or remove permanent media exclusions before rollback';
 END IF;
END $$;
-- +goose StatementEnd
DROP INDEX backup_exclusions_created_idx;
DROP TABLE backup_exclusions;
