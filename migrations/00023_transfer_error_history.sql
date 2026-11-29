-- +goose Up
CREATE TABLE transfer_error_history (
 id bigserial PRIMARY KEY,
 media_id bigint NOT NULL REFERENCES media_files(id) ON DELETE CASCADE,
 stage text NOT NULL CHECK(stage IN ('download','upload')),
 diagnostic text NOT NULL CHECK(length(diagnostic)<=512),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX transfer_error_history_media_idx ON transfer_error_history(media_id,id DESC);
CREATE INDEX transfer_error_history_age_idx ON transfer_error_history(created_at,id);
-- +goose Down
DROP TABLE transfer_error_history;
