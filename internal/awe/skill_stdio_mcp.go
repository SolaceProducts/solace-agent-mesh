// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"log/slog"
	"os"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

const allowSkillStdioMCPEnvVar = "SAM_ALLOW_SKILL_MCP_STDIO"

const deprecatedSkillStdioMCPFlag = "skill_mcp_stdio"

func skillStdioMCPAllowed(registry *features.Registry, logger *slog.Logger) bool {
	if raw := strings.TrimSpace(os.Getenv(allowSkillStdioMCPEnvVar)); raw != "" {
		switch strings.ToLower(raw) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		default:
			logger.Warn("unrecognised value for SAM_ALLOW_SKILL_MCP_STDIO; stdio mcp from skills stays refused",
				"valueLength", len(raw))
			return false
		}
	}
	if registry != nil && registry.IsEnabled(deprecatedSkillStdioMCPFlag) {
		logger.Warn("SAM_FEATURE_SKILL_MCP_STDIO is deprecated and will be removed; set SAM_ALLOW_SKILL_MCP_STDIO=true instead")
		return true
	}
	return false
}
