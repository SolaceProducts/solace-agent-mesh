-- +goose Up

ALTER TABLE task_records ADD COLUMN open_request_ids TEXT;

-- +goose Down

ALTER TABLE task_records DROP COLUMN open_request_ids;
