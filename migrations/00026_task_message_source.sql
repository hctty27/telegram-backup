-- +goose Up
ALTER TABLE messages ADD COLUMN grouped_id bigint, ADD COLUMN message_text text;
CREATE INDEX messages_album_idx ON messages(chat_id,grouped_id) WHERE grouped_id IS NOT NULL AND grouped_id<>0;
-- Recover album identity only from an exact match to a recorded archive directory.
WITH recovered AS (
 SELECT f.message_id, min(substring(g.group_key from 7)::bigint) AS grouped_id
 FROM media_replicas r JOIN media_files f ON f.id=r.media_id
 JOIN messages m ON m.id=f.message_id
 JOIN message_archive_groups g ON g.chat_id=m.chat_id
 AND g.directory=regexp_replace(r.remote_path,'/[^/]+$','')
 WHERE g.group_key ~ '^album_-?[0-9]+$'
 GROUP BY f.message_id HAVING count(DISTINCT g.group_key)=1
)
UPDATE messages m SET grouped_id=r.grouped_id FROM recovered r WHERE m.id=r.message_id AND m.grouped_id IS NULL;
-- +goose Down
DROP INDEX messages_album_idx;
ALTER TABLE messages DROP COLUMN grouped_id, DROP COLUMN message_text;
