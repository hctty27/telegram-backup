-- +goose Up
ALTER TABLE telegram_accounts ADD COLUMN archive_folder text;
ALTER TABLE telegram_chats ADD COLUMN archive_folder text;
CREATE TABLE message_archive_groups (
 chat_id bigint NOT NULL REFERENCES telegram_chats(id),
 group_key text NOT NULL,
 directory text NOT NULL,
 PRIMARY KEY(chat_id,group_key)
);
-- Existing media_replicas.remote_path values are deliberately untouched.
-- +goose Down
DROP TABLE message_archive_groups;
ALTER TABLE telegram_chats DROP COLUMN archive_folder;
ALTER TABLE telegram_accounts DROP COLUMN archive_folder;
