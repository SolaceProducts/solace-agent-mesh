-- +goose Up

ALTER TABLE scheduled_tasks ADD COLUMN live_agent_id TEXT;
ALTER TABLE scheduled_tasks ADD COLUMN live_agent_held INTEGER NOT NULL DEFAULT 0;
ALTER TABLE scheduled_tasks ADD COLUMN live_agent_catch_up_at INTEGER;
CREATE INDEX IF NOT EXISTS ix_scheduled_tasks_live_agent_id ON scheduled_tasks(live_agent_id);

ALTER TABLE scheduled_task_executions ADD COLUMN reconnect_needed TEXT;
ALTER TABLE scheduled_task_executions ADD COLUMN event_payload TEXT;
ALTER TABLE scheduled_task_executions ADD COLUMN catch_up INTEGER;
ALTER TABLE scheduled_task_executions ADD COLUMN awaiting_approval_since INTEGER;
ALTER TABLE scheduled_task_executions ADD COLUMN awaiting_approvers TEXT;
ALTER TABLE scheduled_task_executions ADD COLUMN folded_into TEXT;
ALTER TABLE scheduled_task_executions ADD COLUMN last_progress_at INTEGER;
ALTER TABLE scheduled_task_executions ADD COLUMN thread_key TEXT;
ALTER TABLE scheduled_task_executions ADD COLUMN approval_paused_ms INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS live_agent_event_queues (
    subscription_id    TEXT PRIMARY KEY,
    namespace          TEXT NOT NULL,
    gateway_id         TEXT NOT NULL,
    live_agent_id            TEXT NOT NULL,
    queue_name         TEXT NOT NULL,
    created_at         INTEGER NOT NULL,
    removal_attempts   INTEGER NOT NULL DEFAULT 0,
    last_removal_at    INTEGER,
    last_removal_error TEXT
);

CREATE INDEX IF NOT EXISTS ix_live_agent_event_queues_gateway ON live_agent_event_queues(namespace, gateway_id);

CREATE TABLE IF NOT EXISTS live_agent_practice_runs (
    id               TEXT PRIMARY KEY,
    namespace        TEXT NOT NULL,
    live_agent_id          TEXT NOT NULL,
    a2a_task_id      TEXT NOT NULL UNIQUE,
    requested_by     TEXT NOT NULL,
    source_kind      TEXT NOT NULL,
    schedule_id      TEXT,
    status           TEXT NOT NULL,
    created_at       INTEGER NOT NULL,
    completed_at     INTEGER,
    summary          TEXT,
    failure_reason   TEXT,
    failure_message  TEXT,
    reconnect_needed TEXT,
    report           TEXT,
    input_tokens     INTEGER,
    output_tokens    INTEGER
);

CREATE INDEX IF NOT EXISTS ix_live_agent_practice_runs_live_agent ON live_agent_practice_runs(namespace, live_agent_id, created_at);
CREATE INDEX IF NOT EXISTS ix_live_agent_practice_runs_created ON live_agent_practice_runs(created_at);

CREATE TABLE IF NOT EXISTS live_agent_scheduler_presence (
    namespace  TEXT PRIMARY KEY,
    gateway_id TEXT NOT NULL,
    seen_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS scheduled_task_approval_waits (
    execution_id    TEXT   NOT NULL REFERENCES scheduled_task_executions(id) ON DELETE CASCADE,
    request_id      TEXT   NOT NULL,
    since_ms        INTEGER NOT NULL,
    approvers       TEXT   NOT NULL,
    expires_ms      INTEGER,
    answered_ms     INTEGER,
    holder_instance TEXT,
    action          TEXT,
    PRIMARY KEY (execution_id, request_id)
);

CREATE TABLE IF NOT EXISTS live_agent_threads (
    thread_id   TEXT   PRIMARY KEY,
    session_id  TEXT   NOT NULL,
    last_run_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_live_agent_threads_last_run_at ON live_agent_threads (last_run_at);

CREATE TABLE IF NOT EXISTS live_agent_run_tool_calls (
    execution_id TEXT    NOT NULL REFERENCES scheduled_task_executions(id) ON DELETE CASCADE,
    call_id      TEXT    NOT NULL,
    tool_name    TEXT    NOT NULL,
    failed       INTEGER NOT NULL,
    recorded_at  INTEGER  NOT NULL,
    effect       TEXT,
    outcome      TEXT,
    error_class  TEXT,
    description  TEXT,
    arg_values   TEXT,
    approved_by  TEXT,
    declined_by  TEXT,
    reason       TEXT,
    PRIMARY KEY (execution_id, call_id)
);

CREATE TABLE IF NOT EXISTS live_agent_run_files (
    execution_id TEXT    NOT NULL REFERENCES scheduled_task_executions(id) ON DELETE CASCADE,
    filename     TEXT    NOT NULL,
    version      INTEGER NOT NULL,
    size_bytes   INTEGER  NOT NULL,
    mime_type    TEXT    NOT NULL,
    saved_at     INTEGER  NOT NULL,
    PRIMARY KEY (execution_id, filename)
);

-- +goose Down

DROP TABLE IF EXISTS live_agent_run_files;
DROP TABLE IF EXISTS live_agent_run_tool_calls;
DROP INDEX IF EXISTS idx_live_agent_threads_last_run_at;
DROP TABLE IF EXISTS live_agent_threads;
DROP TABLE IF EXISTS scheduled_task_approval_waits;
DROP TABLE IF EXISTS live_agent_scheduler_presence;
DROP INDEX IF EXISTS ix_live_agent_practice_runs_created;
DROP INDEX IF EXISTS ix_live_agent_practice_runs_live_agent;
DROP TABLE IF EXISTS live_agent_practice_runs;
DROP INDEX IF EXISTS ix_live_agent_event_queues_gateway;
DROP TABLE IF EXISTS live_agent_event_queues;

ALTER TABLE scheduled_task_executions DROP COLUMN approval_paused_ms;
ALTER TABLE scheduled_task_executions DROP COLUMN thread_key;
ALTER TABLE scheduled_task_executions DROP COLUMN last_progress_at;
ALTER TABLE scheduled_task_executions DROP COLUMN folded_into;
ALTER TABLE scheduled_task_executions DROP COLUMN awaiting_approvers;
ALTER TABLE scheduled_task_executions DROP COLUMN awaiting_approval_since;
ALTER TABLE scheduled_task_executions DROP COLUMN catch_up;
ALTER TABLE scheduled_task_executions DROP COLUMN event_payload;
ALTER TABLE scheduled_task_executions DROP COLUMN reconnect_needed;

DROP INDEX IF EXISTS ix_scheduled_tasks_live_agent_id;
ALTER TABLE scheduled_tasks DROP COLUMN live_agent_catch_up_at;
ALTER TABLE scheduled_tasks DROP COLUMN live_agent_held;
ALTER TABLE scheduled_tasks DROP COLUMN live_agent_id;
