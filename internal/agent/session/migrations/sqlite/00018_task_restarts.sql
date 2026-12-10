-- +goose Up

CREATE TABLE IF NOT EXISTS task_restarts (
    task_id TEXT PRIMARY KEY,
    app_name TEXT NOT NULL,
    restarts INTEGER NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_task_restarts_updated_at
    ON task_restarts(updated_at);

-- +goose Down

DROP INDEX IF EXISTS idx_task_restarts_updated_at;
DROP TABLE IF EXISTS task_restarts;
