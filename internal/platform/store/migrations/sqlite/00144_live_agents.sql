-- +goose Up
CREATE TABLE IF NOT EXISTS live_agents (
    id                      TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    handle                  TEXT NOT NULL,
    goal                    TEXT NOT NULL,
    agent_id                TEXT NOT NULL UNIQUE REFERENCES agents(id),
    status                  TEXT NOT NULL,
    paused_reason           TEXT,
    principal_user_id       TEXT NOT NULL UNIQUE REFERENCES users(id),
    principal_role_id       TEXT NOT NULL UNIQUE REFERENCES rbac_roles(id),
    created_by              TEXT NOT NULL,
    updated_by              TEXT NOT NULL,
    created_time            INTEGER NOT NULL,
    updated_time            INTEGER NOT NULL,
    ask_before_saving_notes INTEGER NOT NULL DEFAULT 1,
    budget_id               TEXT,
    icon                    TEXT,
    color                   TEXT,
    own_agent               INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT ck_live_agents_status CHECK (status IN ('draft', 'active', 'paused', 'error')),
    CONSTRAINT ck_live_agents_paused_reason CHECK (
        (status = 'paused' AND paused_reason IS NOT NULL AND paused_reason IN ('owner', 'needs_reconnect', 'budget', 'guardrail', 'no_owner', 'owner_access'))
        OR (status <> 'paused' AND paused_reason IS NULL)
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agents_handle ON live_agents (LOWER(handle));

CREATE TABLE IF NOT EXISTS live_agent_owners (
    live_agent_id         TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users(id),
    created_by      TEXT NOT NULL,
    created_time    INTEGER NOT NULL,
    PRIMARY KEY (live_agent_id, user_id)
);

CREATE INDEX IF NOT EXISTS ix_live_agent_owners_user_id ON live_agent_owners(user_id);

CREATE TABLE IF NOT EXISTS live_agent_schedules (
    id                  TEXT PRIMARY KEY,
    live_agent_id             TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    schedule_type       TEXT NOT NULL,
    schedule_expression TEXT NOT NULL,
    timezone            TEXT NOT NULL,
    source_text         TEXT,
    instruction         TEXT,
    enabled             INTEGER NOT NULL,
    created_by          TEXT NOT NULL,
    updated_by          TEXT NOT NULL,
    created_time        INTEGER NOT NULL,
    updated_time        INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_schedules_type CHECK (schedule_type IN ('cron', 'interval', 'one_time'))
);

CREATE INDEX IF NOT EXISTS ix_live_agent_schedules_live_agent_id ON live_agent_schedules(live_agent_id);

CREATE TABLE IF NOT EXISTS live_agent_ask_first_rules (
    id                  TEXT PRIMARY KEY,
    live_agent_id             TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    applies_to          TEXT NOT NULL,
    tool_name           TEXT NOT NULL,
    action              TEXT NOT NULL,
    approver_user_ids   TEXT NOT NULL,
    approver_places     TEXT NOT NULL,
    show_arguments      INTEGER NOT NULL,
    source_text         TEXT,
    locked              INTEGER NOT NULL DEFAULT 0,
    created_by          TEXT NOT NULL,
    updated_by          TEXT NOT NULL,
    created_time        INTEGER NOT NULL,
    updated_time        INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_ask_first_rules_target CHECK (
        (applies_to = 'tool' AND tool_name <> '')
        OR (applies_to = 'side_effecting' AND tool_name = '' AND action = 'ask')
    ),
    CONSTRAINT ck_live_agent_ask_first_rules_action CHECK (action IN ('ask', 'allow'))
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_ask_first_rules_target ON live_agent_ask_first_rules (live_agent_id, applies_to, tool_name);

CREATE TABLE IF NOT EXISTS live_agent_subscriptions (
    id                    TEXT PRIMARY KEY,
    live_agent_id               TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    catalog_entry_id      TEXT NOT NULL REFERENCES event_catalog_entries(id),
    instruction           TEXT,
    event_filter          TEXT,
    source_text           TEXT,
    enabled               INTEGER NOT NULL,
    created_by            TEXT NOT NULL,
    updated_by            TEXT NOT NULL,
    created_time          INTEGER NOT NULL,
    updated_time          INTEGER NOT NULL,
    thread_key_expression TEXT,
    thread_idle_days      INTEGER,
    CONSTRAINT ux_live_agent_subscriptions_live_agent_entry UNIQUE (live_agent_id, catalog_entry_id)
);

CREATE INDEX IF NOT EXISTS ix_live_agent_subscriptions_catalog_entry_id ON live_agent_subscriptions(catalog_entry_id);

CREATE TABLE IF NOT EXISTS live_agent_guardrail_policies (
    id                  TEXT PRIMARY KEY,
    scope_kind          TEXT NOT NULL,
    scope_ref           TEXT NOT NULL,
    document            TEXT NOT NULL,
    revision            INTEGER NOT NULL,
    recompile_revision  INTEGER NOT NULL,
    evaluated_revision  INTEGER NOT NULL DEFAULT 0,
    created_by          TEXT NOT NULL,
    updated_by          TEXT NOT NULL,
    created_time        INTEGER NOT NULL,
    updated_time        INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_guardrail_policies_scope CHECK (scope_kind IN ('deployment'))
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_guardrail_policies_scope ON live_agent_guardrail_policies (scope_kind, scope_ref);

CREATE TABLE IF NOT EXISTS live_agent_guardrail_pauses (
    live_agent_id          TEXT PRIMARY KEY REFERENCES live_agents(id) ON DELETE CASCADE,
    policy_revision  INTEGER NOT NULL,
    violations       TEXT NOT NULL,
    created_time     INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS live_agent_setups (
    id             TEXT PRIMARY KEY,
    live_agent_id        TEXT NOT NULL UNIQUE REFERENCES live_agents(id) ON DELETE CASCADE,
    status         TEXT NOT NULL,
    plan           TEXT NOT NULL,
    steps          TEXT NOT NULL,
    error_message  TEXT,
    created_by     TEXT NOT NULL,
    created_time   INTEGER NOT NULL,
    updated_time   INTEGER NOT NULL,
    completed_time INTEGER,
    CONSTRAINT ck_live_agent_setups_status CHECK (status IN ('in_progress', 'succeeded', 'failed'))
);

CREATE TABLE IF NOT EXISTS live_agent_follow_ups (
    id                 TEXT PRIMARY KEY,
    live_agent_id            TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    fire_time          INTEGER NOT NULL,
    reason             TEXT NOT NULL,
    status             TEXT NOT NULL,
    set_task_id        TEXT,
    fired_execution_id TEXT,
    cancelled_by       TEXT,
    created_time       INTEGER NOT NULL,
    updated_time       INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_follow_ups_status CHECK (status IN ('pending', 'fired', 'replaced', 'cancelled'))
);

CREATE INDEX IF NOT EXISTS ix_live_agent_follow_ups_live_agent_id ON live_agent_follow_ups(live_agent_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_follow_ups_pending ON live_agent_follow_ups(live_agent_id) WHERE status = 'pending';

CREATE TABLE IF NOT EXISTS live_agent_run_feedback (
    live_agent_id      TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    run_id       TEXT NOT NULL,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    mark         TEXT NOT NULL,
    comment      TEXT,
    created_time INTEGER NOT NULL,
    updated_time INTEGER NOT NULL,
    PRIMARY KEY (live_agent_id, run_id, user_id),
    CONSTRAINT ck_live_agent_run_feedback_mark CHECK (mark IN ('useful', 'not_needed', 'wrong'))
);

CREATE INDEX IF NOT EXISTS ix_live_agent_run_feedback_user_id ON live_agent_run_feedback(user_id);

CREATE TABLE IF NOT EXISTS live_agent_success_checks (
    id           TEXT PRIMARY KEY,
    live_agent_id      TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    question     TEXT NOT NULL,
    answer_type  TEXT NOT NULL,
    options      TEXT NOT NULL,
    met_answers  TEXT NOT NULL,
    created_by   TEXT NOT NULL,
    updated_by   TEXT NOT NULL,
    created_time INTEGER NOT NULL,
    updated_time INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_success_checks_answer_type CHECK (answer_type IN ('yes_no', 'choice'))
);

CREATE INDEX IF NOT EXISTS ix_live_agent_success_checks_live_agent_id ON live_agent_success_checks(live_agent_id);

CREATE TABLE IF NOT EXISTS live_agent_run_judgments (
    live_agent_id        TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    run_id         TEXT NOT NULL,
    status         TEXT NOT NULL,
    reason         TEXT,
    model_alias    TEXT,
    results        TEXT,
    run_ended_time INTEGER NOT NULL,
    claimed_time   INTEGER NOT NULL,
    judged_time    INTEGER,
    PRIMARY KEY (live_agent_id, run_id),
    CONSTRAINT ck_live_agent_run_judgments_status CHECK (status IN ('judging', 'judged', 'not_judged'))
);

CREATE TABLE IF NOT EXISTS live_agent_peer_agents (
    id            TEXT PRIMARY KEY,
    live_agent_id       TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    agent_id      TEXT NOT NULL REFERENCES agents(id),
    created_by    TEXT NOT NULL,
    created_time  INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_peer_agents_peer ON live_agent_peer_agents(live_agent_id, agent_id);
CREATE INDEX IF NOT EXISTS ix_live_agent_peer_agents_agent_id ON live_agent_peer_agents(agent_id);

CREATE TABLE IF NOT EXISTS live_agent_schedule_proposals (
    id                  TEXT PRIMARY KEY,
    live_agent_id             TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    schedule_type       TEXT NOT NULL,
    schedule_expression TEXT NOT NULL,
    timezone            TEXT NOT NULL,
    timing_key          TEXT NOT NULL,
    instruction         TEXT NOT NULL,
    reason              TEXT NOT NULL,
    status              TEXT NOT NULL,
    slot                INTEGER NOT NULL,
    decided_by          TEXT,
    decided_time        INTEGER,
    decline_reason      TEXT,
    schedule_id         TEXT,
    proposed_task_id    TEXT,
    created_time        INTEGER NOT NULL,
    updated_time        INTEGER NOT NULL,
    CONSTRAINT ck_live_agent_schedule_proposals_type CHECK (schedule_type IN ('cron', 'interval')),
    CONSTRAINT ck_live_agent_schedule_proposals_status CHECK (status IN ('pending', 'approved', 'declined', 'withdrawn')),
    CONSTRAINT ck_live_agent_schedule_proposals_slot CHECK (slot BETWEEN 1 AND 3)
);

CREATE INDEX IF NOT EXISTS ix_live_agent_schedule_proposals_live_agent_id ON live_agent_schedule_proposals(live_agent_id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_schedule_proposals_slot ON live_agent_schedule_proposals(live_agent_id, slot) WHERE status = 'pending';
CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_schedule_proposals_timing ON live_agent_schedule_proposals(live_agent_id, timing_key) WHERE status = 'pending';

CREATE TABLE IF NOT EXISTS live_agent_peer_workflows (
    id            TEXT PRIMARY KEY,
    live_agent_id       TEXT NOT NULL REFERENCES live_agents(id) ON DELETE CASCADE,
    workflow_id   TEXT NOT NULL REFERENCES workflows(id),
    created_by    TEXT NOT NULL,
    created_time  INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_live_agent_peer_workflows_peer ON live_agent_peer_workflows(live_agent_id, workflow_id);
CREATE INDEX IF NOT EXISTS ix_live_agent_peer_workflows_workflow_id ON live_agent_peer_workflows(workflow_id);

-- +goose Down
DROP INDEX IF EXISTS ix_live_agent_peer_workflows_workflow_id;
DROP INDEX IF EXISTS ux_live_agent_peer_workflows_peer;
DROP TABLE IF EXISTS live_agent_peer_workflows;
DROP INDEX IF EXISTS ux_live_agent_schedule_proposals_timing;
DROP INDEX IF EXISTS ux_live_agent_schedule_proposals_slot;
DROP INDEX IF EXISTS ix_live_agent_schedule_proposals_live_agent_id;
DROP TABLE IF EXISTS live_agent_schedule_proposals;
DROP INDEX IF EXISTS ix_live_agent_peer_agents_agent_id;
DROP INDEX IF EXISTS ux_live_agent_peer_agents_peer;
DROP TABLE IF EXISTS live_agent_peer_agents;
DROP TABLE IF EXISTS live_agent_run_judgments;
DROP INDEX IF EXISTS ix_live_agent_success_checks_live_agent_id;
DROP TABLE IF EXISTS live_agent_success_checks;
DROP INDEX IF EXISTS ix_live_agent_run_feedback_user_id;
DROP TABLE IF EXISTS live_agent_run_feedback;
DROP INDEX IF EXISTS ux_live_agent_follow_ups_pending;
DROP INDEX IF EXISTS ix_live_agent_follow_ups_live_agent_id;
DROP TABLE IF EXISTS live_agent_follow_ups;
DROP TABLE IF EXISTS live_agent_setups;
DROP TABLE IF EXISTS live_agent_guardrail_pauses;
DROP INDEX IF EXISTS ux_live_agent_guardrail_policies_scope;
DROP TABLE IF EXISTS live_agent_guardrail_policies;
DROP INDEX IF EXISTS ix_live_agent_subscriptions_catalog_entry_id;
DROP TABLE IF EXISTS live_agent_subscriptions;
DROP INDEX IF EXISTS ux_live_agent_ask_first_rules_target;
DROP TABLE IF EXISTS live_agent_ask_first_rules;
DROP INDEX IF EXISTS ix_live_agent_schedules_live_agent_id;
DROP TABLE IF EXISTS live_agent_schedules;
DROP INDEX IF EXISTS ix_live_agent_owners_user_id;
DROP TABLE IF EXISTS live_agent_owners;
DROP INDEX IF EXISTS ux_live_agents_handle;
DROP TABLE IF EXISTS live_agents;
