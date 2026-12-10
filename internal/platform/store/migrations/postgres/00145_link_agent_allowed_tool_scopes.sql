-- +goose Up
ALTER TABLE link_agents ADD COLUMN IF NOT EXISTS allowed_tool_scopes TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE link_agents DROP COLUMN IF EXISTS allowed_tool_scopes;
