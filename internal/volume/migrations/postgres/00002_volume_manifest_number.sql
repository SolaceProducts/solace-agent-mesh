-- +goose Up
ALTER TABLE volumes ADD COLUMN IF NOT EXISTS manifest_number BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE volumes DROP COLUMN IF EXISTS manifest_number;
