
-- +goose Up
CREATE TABLE IF NOT EXISTS chat_oauth_code (
    code_hash    TEXT PRIMARY KEY,
    gateway_id   TEXT NOT NULL,
    data         TEXT NOT NULL,
    expires_at   INTEGER NOT NULL,
    created_time INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_oauth_code_expires ON chat_oauth_code(expires_at);

CREATE TABLE IF NOT EXISTS chat_oauth_refresh (
    token_hash   TEXT PRIMARY KEY,
    gateway_id   TEXT NOT NULL,
    family_id    TEXT NOT NULL,
    data         TEXT NOT NULL,
    expires_at   INTEGER NOT NULL,
    created_time INTEGER NOT NULL,
    used_time    INTEGER
);
CREATE INDEX IF NOT EXISTS idx_chat_oauth_refresh_expires ON chat_oauth_refresh(expires_at);
CREATE INDEX IF NOT EXISTS idx_chat_oauth_refresh_family ON chat_oauth_refresh(family_id);

-- +goose Down
DROP TABLE IF EXISTS chat_oauth_refresh;
DROP TABLE IF EXISTS chat_oauth_code;
