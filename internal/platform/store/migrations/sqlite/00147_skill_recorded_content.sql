-- +goose Up

ALTER TABLE skills ADD COLUMN recorded_content_hash TEXT;
ALTER TABLE skills ADD COLUMN recorded_content_time INTEGER;
UPDATE skills SET recorded_content_hash = bucket_hash WHERE recorded_content_hash IS NULL;

-- +goose Down

ALTER TABLE skills DROP COLUMN recorded_content_time;
ALTER TABLE skills DROP COLUMN recorded_content_hash;
