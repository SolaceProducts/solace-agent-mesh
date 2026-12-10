-- +goose Up

ALTER TABLE task_records ADD COLUMN IF NOT EXISTS wait_until BIGINT;

-- +goose Down

ALTER TABLE task_records DROP COLUMN IF EXISTS wait_until;
