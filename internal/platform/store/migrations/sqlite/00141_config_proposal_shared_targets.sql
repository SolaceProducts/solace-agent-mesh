-- +goose Up
DROP INDEX IF EXISTS ux_config_proposal_changes_open_target;
DROP INDEX IF EXISTS ux_config_proposals_open_target;

-- +goose Down
CREATE UNIQUE INDEX IF NOT EXISTS ux_config_proposals_open_target ON config_proposals(surface, target_ref)
    WHERE status IN ('proposed', 'approved');
CREATE UNIQUE INDEX IF NOT EXISTS ux_config_proposal_changes_open_target
    ON config_proposal_changes(surface, target_ref) WHERE is_open;
