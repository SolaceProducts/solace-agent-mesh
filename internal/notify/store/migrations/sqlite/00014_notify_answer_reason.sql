-- +goose Up

ALTER TABLE notify_pending_requests ADD COLUMN answer_reason TEXT;

-- +goose Down
ALTER TABLE notify_pending_requests DROP COLUMN answer_reason;
