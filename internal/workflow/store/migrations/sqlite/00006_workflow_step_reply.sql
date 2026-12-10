-- +goose Up

CREATE TABLE IF NOT EXISTS workflow_step_reply (
    workflow_name TEXT NOT NULL,
    sub_task_id   TEXT NOT NULL,
    payload       TEXT NOT NULL,
    received_at   INTEGER NOT NULL,
    PRIMARY KEY (workflow_name, sub_task_id)
);

CREATE INDEX IF NOT EXISTS idx_workflow_step_reply_received
    ON workflow_step_reply (received_at);

-- +goose Down

DROP TABLE IF EXISTS workflow_step_reply;
