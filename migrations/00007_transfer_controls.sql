-- +goose Up
ALTER TABLE backup_policies ADD COLUMN download_enabled boolean NOT NULL DEFAULT true,
 ADD COLUMN upload_enabled boolean NOT NULL DEFAULT true;
ALTER TABLE sync_checkpoints ADD COLUMN history_backpressured boolean NOT NULL DEFAULT false;
-- Existing discoveries already have durable download jobs (or are terminal).
ALTER TABLE media_files ADD COLUMN download_enqueued boolean NOT NULL DEFAULT true;
ALTER TABLE media_files ALTER COLUMN download_enqueued SET DEFAULT false;
CREATE INDEX media_deferred_idx ON media_files(id) WHERE NOT download_enqueued AND state='discovered';
CREATE INDEX messages_chat_id_idx ON messages(chat_id,id);
-- +goose Down
-- Do not roll back while deferred discoveries exist: an older binary cannot
-- dispatch them. Fail instead of leaving untracked media behind.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM media_files WHERE NOT download_enqueued AND state='discovered') THEN
  RAISE EXCEPTION 'drain deferred media before rolling back transfer controls';
 END IF;
END $$;
-- +goose StatementEnd
DROP INDEX messages_chat_id_idx;
DROP INDEX media_deferred_idx;
ALTER TABLE media_files DROP COLUMN download_enqueued;
ALTER TABLE sync_checkpoints DROP COLUMN history_backpressured;
ALTER TABLE backup_policies DROP COLUMN download_enabled, DROP COLUMN upload_enabled;
