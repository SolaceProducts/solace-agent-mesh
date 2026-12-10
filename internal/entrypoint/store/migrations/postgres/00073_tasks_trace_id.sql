-- +goose Up

ALTER TABLE tasks ADD COLUMN IF NOT EXISTS trace_id TEXT;

-- +goose Down

ALTER TABLE tasks DROP COLUMN IF EXISTS trace_id;
