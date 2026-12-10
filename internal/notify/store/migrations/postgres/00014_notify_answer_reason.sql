-- +goose Up

ALTER TABLE notify_pending_requests ADD COLUMN IF NOT EXISTS answer_reason TEXT;

-- +goose Down
ALTER TABLE notify_pending_requests DROP COLUMN IF EXISTS answer_reason;
