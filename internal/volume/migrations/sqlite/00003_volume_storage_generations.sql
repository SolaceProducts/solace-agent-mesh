-- +goose Up
ALTER TABLE volumes ADD COLUMN storage_generation TEXT;

CREATE TABLE IF NOT EXISTS volume_deletions (
    volume_id          TEXT NOT NULL,
    storage_generation TEXT NOT NULL,
    user_id            TEXT NOT NULL,
    deleted_at         INTEGER NOT NULL,
    PRIMARY KEY (volume_id, storage_generation)
);

-- +goose Down
DROP TABLE IF EXISTS volume_deletions;
ALTER TABLE volumes DROP COLUMN storage_generation;
