// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type toolConfigOwner struct {
	kind string
	id   string
}

type toolModelAliasUsers struct {
	namedBy      []string
	agentIDs     map[string]struct{}
	overriddenBy []string
}

func (u toolModelAliasUsers) empty() bool {
	return len(u.namedBy) == 0 && len(u.overriddenBy) == 0
}

func (u toolModelAliasUsers) usedByAgent(agentID string) bool {
	_, ok := u.agentIDs[agentID]
	return ok
}

type toolModelAliasSettings map[string]*string

func findToolModelAliasUsers(ctx context.Context, refs *store.ToolConfigRefRepo, alias string, logger *slog.Logger) (toolModelAliasUsers, error) {
	users := toolModelAliasUsers{agentIDs: map[string]struct{}{}}
	shared, err := refs.ListSharedToolConfigs(ctx)
	if err != nil {
		return users, fmt.Errorf("list toolset and skill tool configs: %w", err)
	}
	sharedAliases := make(map[toolConfigOwner]toolModelAliasSettings, len(shared))
	for _, row := range shared {
		aliases := readToolModelAliasSettings(&row.ConfigValues, logger, "ownerKind", row.OwnerKind, "ownerID", row.OwnerID)
		sharedAliases[toolConfigOwner{kind: row.OwnerKind, id: row.OwnerID}] = aliases
		if aliases.names(alias) {
			users.namedBy = append(users.namedBy, row.OwnerKind+" "+strconv.Quote(row.OwnerName))
		}
	}
	bindings, err := refs.ListAgentToolConfigBindings(ctx)
	if err != nil {
		return users, fmt.Errorf("list agent tool configs: %w", err)
	}
	for _, b := range bindings {
		excluded := excludedToolNames(b, logger)
		overrides := readToolModelAliasSettings(b.ConfigValues, logger, "agentID", b.AgentID, "ownerKind", b.OwnerKind, "ownerID", b.OwnerID).without(excluded)
		if overrides.names(alias) {
			users.overriddenBy = appendUniqueStr(users.overriddenBy, "agent "+strconv.Quote(b.AgentName))
		}
		inherited := sharedAliases[toolConfigOwner{kind: b.OwnerKind, id: b.OwnerID}].without(excluded)
		if inherited.overlaidWith(overrides).names(alias) {
			users.agentIDs[b.AgentID] = struct{}{}
		}
	}
	slices.Sort(users.namedBy)
	slices.Sort(users.overriddenBy)
	return users, nil
}

func readToolModelAliasSettings(configValues *string, logger *slog.Logger, ownerAttrs ...any) toolModelAliasSettings {
	if configValues == nil || *configValues == "" {
		return nil
	}
	var byTool map[string]any
	if err := json.Unmarshal([]byte(*configValues), &byTool); err != nil {
		logger.Warn("tool config values are not valid JSON; skipping them when finding the tools that use a model",
			append(ownerAttrs, "error", err)...)
		return nil
	}
	settings := toolModelAliasSettings{}
	for tool, raw := range byTool {
		toolVals, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if value, present := toolVals[ToolModelAliasKey]; present && value == nil {
			settings[tool] = nil
		} else if alias, isString := ToolModelAliasOf(toolVals); isString {
			settings[tool] = &alias
		}
	}
	return settings
}

func excludedToolNames(b store.AgentToolConfigBinding, logger *slog.Logger) []string {
	if b.ExcludedTools == nil || *b.ExcludedTools == "" {
		return nil
	}
	var tools []string
	if err := json.Unmarshal([]byte(*b.ExcludedTools), &tools); err != nil {
		logger.Warn("agent's excluded tools are not valid JSON; counting every tool when finding the tools that use a model",
			"agentID", b.AgentID, "ownerID", b.OwnerID, "error", err)
		return nil
	}
	return tools
}

func ToolModelAliasOf(toolVals map[string]any) (string, bool) {
	alias, isString := toolVals[ToolModelAliasKey].(string)
	return alias, isString
}

func (s toolModelAliasSettings) without(tools []string) toolModelAliasSettings {
	if len(tools) == 0 || len(s) == 0 {
		return s
	}
	out := make(toolModelAliasSettings, len(s))
	for tool, alias := range s {
		if !slices.Contains(tools, tool) {
			out[tool] = alias
		}
	}
	return out
}

func (s toolModelAliasSettings) overlaidWith(overrides toolModelAliasSettings) toolModelAliasSettings {
	effective := make(toolModelAliasSettings, len(s)+len(overrides))
	for tool, alias := range s {
		effective[tool] = alias
	}
	for tool, alias := range overrides {
		if alias == nil {
			delete(effective, tool)
		} else {
			effective[tool] = alias
		}
	}
	return effective
}

func (s toolModelAliasSettings) names(alias string) bool {
	for _, a := range s {
		if a != nil && *a == alias {
			return true
		}
	}
	return false
}

func toolModelAliasRenameConflict(alias string, users toolModelAliasUsers) error {
	var parts []string
	if len(users.namedBy) > 0 {
		parts = append(parts, strings.Join(users.namedBy, ", ")+" "+pluralVerb(len(users.namedBy), "names", "name")+" it as a tool model")
	}
	if len(users.overriddenBy) > 0 {
		parts = append(parts, strings.Join(users.overriddenBy, ", ")+" "+pluralVerb(len(users.overriddenBy), "overrides", "override")+" a tool's model with it")
	}
	return &ConflictError{Message: fmt.Sprintf("cannot rename model %q: %s; point them at another model first.", alias, strings.Join(parts, "; "))}
}

func pluralVerb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
