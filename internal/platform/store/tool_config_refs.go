// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

const (
	ToolConfigOwnerToolset = "toolset"
	ToolConfigOwnerSkill   = "skill"
)

type SharedToolConfig struct {
	OwnerKind    string `db:"owner_kind"`
	OwnerID      string `db:"owner_id"`
	OwnerName    string `db:"owner_name"`
	ConfigValues string `db:"config_values"`
}

type AgentToolConfigBinding struct {
	AgentID       string  `db:"agent_id"`
	AgentName     string  `db:"agent_name"`
	AgentType     string  `db:"agent_type"`
	OwnerKind     string  `db:"owner_kind"`
	OwnerID       string  `db:"owner_id"`
	ConfigValues  *string `db:"config_values"`
	ExcludedTools *string `db:"excluded_tools"`
}

type ToolConfigRefRepo struct {
	db *DB
}

func NewToolConfigRefRepo(db *DB) *ToolConfigRefRepo {
	return &ToolConfigRefRepo{db: db}
}

func (r *ToolConfigRefRepo) ListSharedToolConfigs(ctx context.Context) ([]SharedToolConfig, error) {
	return dbutil.QueryRows[SharedToolConfig](ctx, r.db,
		`SELECT 'toolset' AS owner_kind, CAST(tp.id AS TEXT) AS owner_id, tp.name AS owner_name, tc.config_values AS config_values
		 FROM toolset_configs tc JOIN tool_packages tp ON tp.id = tc.package_id
		 WHERE tc.config_values IS NOT NULL
		 UNION ALL
		 SELECT 'skill', CAST(s.id AS TEXT), s.name, sc.config_values
		 FROM skill_configs sc JOIN skills s ON s.id = sc.skill_id
		 WHERE sc.config_values IS NOT NULL`,
	)
}

func (r *ToolConfigRefRepo) ListAgentToolConfigBindings(ctx context.Context) ([]AgentToolConfigBinding, error) {
	return dbutil.QueryRows[AgentToolConfigBinding](ctx, r.db,
		`SELECT CAST(a.id AS TEXT) AS agent_id, a.name AS agent_name, a.type AS agent_type, 'toolset' AS owner_kind, CAST(tp.id AS TEXT) AS owner_id, atc.config_values AS config_values, ats.excluded_tools AS excluded_tools
		 FROM agents a
		 JOIN agent_toolsets ats ON ats.agent_id = a.id
		 JOIN tool_packages tp ON tp.name = ats.toolset
		 LEFT JOIN agent_toolset_configs atc ON atc.agent_id = a.id AND atc.package_id = tp.id
		 UNION ALL
		 SELECT CAST(a.id AS TEXT), a.name, a.type, 'skill', CAST(ags.skill_id AS TEXT), ags.config_values, NULL
		 FROM agents a
		 JOIN agent_skills ags ON ags.agent_id = a.id`,
	)
}
