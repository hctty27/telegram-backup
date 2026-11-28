-- +goose Up
CREATE TABLE admin_sessions (
 session_hash bytea PRIMARY KEY CHECK (octet_length(session_hash)=32),
 admin_hash bytea NOT NULL CHECK (octet_length(admin_hash)=32),
 expires_at timestamptz NOT NULL
);
CREATE INDEX admin_sessions_expiry ON admin_sessions(expires_at);
-- +goose Down
DROP TABLE admin_sessions;
