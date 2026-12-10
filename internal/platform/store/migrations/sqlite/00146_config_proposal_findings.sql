
-- +goose Up
CREATE TABLE IF NOT EXISTS config_proposal_findings (
    proposal_id     TEXT NOT NULL REFERENCES config_proposals(id) ON DELETE CASCADE,
    finding_ref     TEXT NOT NULL,
    finding_id      TEXT NOT NULL,
    handler_type    TEXT,
    handler_name    TEXT NOT NULL,
    evidence        TEXT NOT NULL,
    change_ordinals TEXT NOT NULL,
    is_open         BOOLEAN NOT NULL,
    PRIMARY KEY (proposal_id, finding_ref)
);

INSERT INTO config_proposal_findings (proposal_id, finding_ref, finding_id, handler_type, handler_name, evidence,
    change_ordinals, is_open)
SELECT p.id, p.finding_ref, p.finding_id, p.handler_type, p.handler_name, p.evidence,
    COALESCE((SELECT group_concat(ordinal, ',') FROM (SELECT ordinal
        FROM config_proposal_changes WHERE proposal_id = p.id ORDER BY ordinal)), '0'),
    p.status IN ('proposed', 'approved') AND NOT EXISTS (
        SELECT 1 FROM config_proposals n
        WHERE n.finding_ref = p.finding_ref AND n.status IN ('proposed', 'approved')
            AND (n.created_time > p.created_time OR (n.created_time = p.created_time AND n.id > p.id)))
FROM config_proposals p WHERE p.finding_ref IS NOT NULL AND p.status <> 'discarded'
ON CONFLICT DO NOTHING;

CREATE UNIQUE INDEX IF NOT EXISTS ux_config_proposal_findings_open
    ON config_proposal_findings(finding_ref) WHERE is_open;

CREATE INDEX IF NOT EXISTS ix_config_proposal_findings_finding ON config_proposal_findings(finding_ref);

-- +goose Down
DROP INDEX IF EXISTS ix_config_proposal_findings_finding;
DROP INDEX IF EXISTS ux_config_proposal_findings_open;
DROP TABLE IF EXISTS config_proposal_findings;
