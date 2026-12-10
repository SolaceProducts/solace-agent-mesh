-- +goose Up
CREATE INDEX IF NOT EXISTS ix_config_proposals_finding_ref ON config_proposals(finding_ref);

-- +goose Down
DROP INDEX IF EXISTS ix_config_proposals_finding_ref;
