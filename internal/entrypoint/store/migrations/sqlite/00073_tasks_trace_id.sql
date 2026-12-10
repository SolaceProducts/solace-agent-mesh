-- +goose Up

ALTER TABLE tasks ADD COLUMN trace_id TEXT;

-- +goose Down

ALTER TABLE tasks DROP COLUMN trace_id;
