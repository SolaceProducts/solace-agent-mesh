-- +goose Up

ALTER TABLE skills ADD COLUMN IF NOT EXISTS recorded_content_hash TEXT;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS recorded_content_time BIGINT;
UPDATE skills SET recorded_content_hash = bucket_hash WHERE recorded_content_hash IS NULL;

-- +goose Down

ALTER TABLE skills DROP COLUMN IF EXISTS recorded_content_time;
ALTER TABLE skills DROP COLUMN IF EXISTS recorded_content_hash;
