-- +goose Up

ALTER TABLE task_records ADD COLUMN wait_until INTEGER;

-- +goose Down

ALTER TABLE task_records DROP COLUMN wait_until;
