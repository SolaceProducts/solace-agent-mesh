-- +goose Up
ALTER TABLE shared_links ADD COLUMN general_access TEXT;

-- +goose Down
ALTER TABLE shared_links DROP COLUMN general_access;
