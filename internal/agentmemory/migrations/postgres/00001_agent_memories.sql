-- +goose Up
CREATE TABLE IF NOT EXISTS agent_memories (
    id TEXT PRIMARY KEY,
    scope TEXT NOT NULL,
    scope_id TEXT NOT NULL,
    agent_name TEXT,
    kind TEXT NOT NULL CHECK (kind IN ('correction', 'preference', 'profile', 'fact', 'procedure')),
    content TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    origin TEXT NOT NULL CHECK (origin IN ('user_turn', 'tool_result', 'background', 'human_edit')),
    source_session_id TEXT NOT NULL DEFAULT '',
    source_task_id TEXT NOT NULL DEFAULT '',
    creator_type TEXT NOT NULL CHECK (creator_type IN ('human', 'agent')),
    version INTEGER NOT NULL DEFAULT 1,
    superseded_by TEXT,
    use_count INTEGER NOT NULL DEFAULT 0,
    last_used_at TEXT,
    expires_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    author_id TEXT NOT NULL DEFAULT '',
    provenance_at TEXT,
    review_state TEXT NOT NULL DEFAULT 'none' CHECK (review_state IN ('none', 'pending', 'approved', 'rejected')),
    CHECK ((scope IN ('user', 'project')) = (review_state = 'none'))
);

CREATE UNIQUE INDEX IF NOT EXISTS agent_memories_live_content_uq
    ON agent_memories (scope, scope_id, content_hash)
    WHERE superseded_by IS NULL;

CREATE INDEX IF NOT EXISTS agent_memories_scope_updated_idx
    ON agent_memories (scope, scope_id, updated_at);

CREATE INDEX IF NOT EXISTS agent_memories_review_idx
    ON agent_memories (scope, review_state, created_at)
    WHERE review_state <> 'none';

CREATE INDEX IF NOT EXISTS agent_memories_superseded_by_idx
    ON agent_memories (superseded_by)
    WHERE superseded_by IS NOT NULL;

CREATE INDEX IF NOT EXISTS agent_memories_superseded_updated_idx
    ON agent_memories (updated_at)
    WHERE superseded_by IS NOT NULL;

CREATE INDEX IF NOT EXISTS agent_memories_author_idx
    ON agent_memories (author_id)
    WHERE author_id <> '';

CREATE INDEX IF NOT EXISTS agent_memories_expires_idx
    ON agent_memories (expires_at)
    WHERE expires_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_memory_users (
    user_id TEXT PRIMARY KEY,
    disabled BOOLEAN NOT NULL DEFAULT FALSE,
    erased_at TEXT,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_memory_audit (
    id TEXT PRIMARY KEY,
    at TEXT NOT NULL,
    actor_type TEXT NOT NULL,
    actor_id TEXT NOT NULL,
    action TEXT NOT NULL,
    entry_id TEXT NOT NULL DEFAULT '',
    scope TEXT NOT NULL DEFAULT '',
    scope_id TEXT NOT NULL DEFAULT '',
    subject_user_id TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT '',
    source_task_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS agent_memory_audit_subject_at_idx
    ON agent_memory_audit (subject_user_id, at);

CREATE INDEX IF NOT EXISTS agent_memory_audit_at_idx
    ON agent_memory_audit (at);

CREATE TABLE IF NOT EXISTS agent_memory_watermarks (
    session_id TEXT NOT NULL,
    agent_name TEXT NOT NULL,
    user_id TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    user_uuid TEXT NOT NULL DEFAULT '',
    session_user_id TEXT NOT NULL,
    distilled_through TEXT,
    last_seen_at TEXT NOT NULL,
    distilled_at TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    last_attempt_at TEXT,
    next_attempt_at TEXT,
    PRIMARY KEY (session_id, agent_name, user_id)
);

CREATE INDEX IF NOT EXISTS agent_memory_watermarks_seen_idx
    ON agent_memory_watermarks (last_seen_at);
CREATE INDEX IF NOT EXISTS agent_memory_watermarks_user_only_idx
    ON agent_memory_watermarks (user_id);
CREATE INDEX IF NOT EXISTS agent_memory_watermarks_user_idx
    ON agent_memory_watermarks (agent_name, user_id, last_seen_at);

-- +goose Down
DROP INDEX IF EXISTS agent_memory_watermarks_user_only_idx;
DROP INDEX IF EXISTS agent_memory_watermarks_user_idx;
DROP INDEX IF EXISTS agent_memory_watermarks_seen_idx;
DROP TABLE IF EXISTS agent_memory_watermarks;
DROP INDEX IF EXISTS agent_memory_audit_at_idx;
DROP INDEX IF EXISTS agent_memory_audit_subject_at_idx;
DROP TABLE IF EXISTS agent_memory_audit;
DROP TABLE IF EXISTS agent_memory_users;
DROP INDEX IF EXISTS agent_memories_author_idx;
DROP INDEX IF EXISTS agent_memories_expires_idx;
DROP INDEX IF EXISTS agent_memories_superseded_updated_idx;
DROP INDEX IF EXISTS agent_memories_superseded_by_idx;
DROP INDEX IF EXISTS agent_memories_review_idx;
DROP INDEX IF EXISTS agent_memories_scope_updated_idx;
DROP INDEX IF EXISTS agent_memories_live_content_uq;
DROP TABLE IF EXISTS agent_memories;
