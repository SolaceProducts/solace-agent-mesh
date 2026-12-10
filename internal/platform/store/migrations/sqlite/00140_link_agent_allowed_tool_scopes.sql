-- +goose Up
ALTER TABLE link_agents ADD COLUMN allowed_tool_scopes TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE link_agents DROP COLUMN allowed_tool_scopes;
