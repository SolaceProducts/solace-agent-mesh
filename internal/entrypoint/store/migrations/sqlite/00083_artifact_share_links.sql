-- +goose Up

CREATE TABLE IF NOT EXISTS artifact_share_links (
    share_id         TEXT PRIMARY KEY,
    resource_id      TEXT NOT NULL UNIQUE,
    user_id          TEXT NOT NULL,
    owner_name       TEXT,
    owner_email      TEXT,
    app_name         TEXT NOT NULL,
    session_id       TEXT NOT NULL,
    filename         TEXT NOT NULL,
    artifact_version INTEGER,
    title            TEXT,
    mime_type        TEXT,
    allowed_domains  TEXT,
    general_access   TEXT NOT NULL DEFAULT 'invited' CHECK (general_access IN ('invited', 'organization')),
    created_time     BIGINT NOT NULL,
    updated_time     BIGINT NOT NULL,
    deleted_at       BIGINT
);
CREATE INDEX IF NOT EXISTS idx_asl_user_id ON artifact_share_links(user_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_asl_live_artifact ON artifact_share_links(user_id, app_name, session_id, filename) WHERE deleted_at IS NULL;

-- +goose Down

DROP TABLE IF EXISTS artifact_share_links;
