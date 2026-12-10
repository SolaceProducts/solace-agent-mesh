-- +goose Up
ALTER TABLE volumes ADD COLUMN manifest_number INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE volumes DROP COLUMN manifest_number;
