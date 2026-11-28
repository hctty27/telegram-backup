-- +goose Up
ALTER TABLE backup_policies ADD COLUMN backup_mode text NOT NULL DEFAULT 'all'
 CHECK (backup_mode IN ('all','new','history')),
 ADD COLUMN boundary_message_id bigint CHECK(boundary_message_id BETWEEN 0 AND 2147483647),
 ADD COLUMN media_mask integer NOT NULL DEFAULT 31 CHECK(media_mask BETWEEN 1 AND 31),
 ADD CONSTRAINT backup_scope_boundary CHECK(backup_mode='all' OR boundary_message_id IS NOT NULL);
-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM backup_policies WHERE backup_mode<>'all' OR media_mask<>31) THEN
  RAISE EXCEPTION 'resolve scoped policies before rolling back';
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE backup_policies DROP CONSTRAINT backup_scope_boundary,
 DROP COLUMN media_mask, DROP COLUMN boundary_message_id, DROP COLUMN backup_mode;
