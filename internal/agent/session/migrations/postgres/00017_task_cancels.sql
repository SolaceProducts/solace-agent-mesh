-- +goose Up

CREATE TABLE IF NOT EXISTS task_cancels (
    task_id TEXT PRIMARY KEY,
    app_name TEXT NOT NULL,
    requested_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_task_cancels_requested_at
    ON task_cancels(requested_at);

-- +goose Down

DROP INDEX IF EXISTS idx_task_cancels_requested_at;
DROP TABLE IF EXISTS task_cancels;
