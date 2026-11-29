-- +goose Up
ALTER TABLE storage_remotes ADD COLUMN drive_fault_generation bigint NOT NULL DEFAULT 0;
-- Retain allocation after an uncertain create or transfer result. The same
-- provider ID is used on every retry; file and folder names share a namespace.
CREATE TABLE drive_object_intents (
 remote_id bigint NOT NULL REFERENCES storage_remotes(id),
 parent_id text NOT NULL,
 object_name text NOT NULL,
 object_id text NOT NULL,
 kind text NOT NULL CHECK(kind IN ('file','folder')),
 created_at timestamptz NOT NULL DEFAULT now(),
 session_ciphertext bytea,
 session_size bigint,
 session_sha256 text,
 CHECK ((session_ciphertext IS NULL AND session_size IS NULL AND session_sha256 IS NULL) OR (kind='file' AND session_ciphertext IS NOT NULL AND session_size IS NOT NULL AND session_size>0 AND session_sha256 IS NOT NULL AND length(session_sha256)=64)),
 PRIMARY KEY(remote_id,parent_id,object_name),
 UNIQUE(remote_id,object_id)
);
-- +goose Down
-- Refuse destructive rollback while allocated IDs may still be needed.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS(SELECT 1 FROM drive_object_intents) THEN
  RAISE EXCEPTION 'resolve and export Drive object intents before rollback';
 END IF;
END $$;
-- +goose StatementEnd
DROP TABLE drive_object_intents;
ALTER TABLE storage_remotes DROP COLUMN drive_fault_generation;
