-- +goose Up
ALTER TABLE shared_links ADD COLUMN IF NOT EXISTS general_access TEXT;

-- +goose Down
ALTER TABLE shared_links DROP COLUMN IF EXISTS general_access;
