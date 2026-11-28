-- +goose Up
ALTER TABLE media_files ADD COLUMN cancelled_at timestamptz;
ALTER TABLE backup_policies ADD COLUMN stopped_at timestamptz;
-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM media_files WHERE cancelled_at IS NOT NULL) OR EXISTS(SELECT 1 FROM backup_policies WHERE stopped_at IS NOT NULL) THEN
  RAISE EXCEPTION 'resolve cancelled media before rolling back';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE backup_policies DROP COLUMN stopped_at;
ALTER TABLE media_files DROP COLUMN cancelled_at;
