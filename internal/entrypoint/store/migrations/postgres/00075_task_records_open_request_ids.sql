-- +goose Up

ALTER TABLE task_records ADD COLUMN IF NOT EXISTS open_request_ids TEXT;

-- +goose Down

ALTER TABLE task_records DROP COLUMN IF EXISTS open_request_ids;
