// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/str"
)

const ToolModelAliasKey = str.ToolConfigModelAliasKey

const (
	unknownToolFieldMsg        = "unknown configuration field for this tool"
	unknownBundledToolFieldMsg = "unknown configuration field for this bundled tool"
)

func ReservedToolFieldKeys() []string {
	return []string{ToolModelAliasKey}
}

func isReservedToolField(key string) bool {
	return key == ToolModelAliasKey
}

func toolFieldProblems(schema map[string]configSchemaField, toolVals map[string]any, unknownFieldMsg string) map[string]string {
	problems := map[string]string{}
	for key, val := range toolVals {
		if isReservedToolField(key) {
			continue
		}
		entry, known := schema[key]
		if !known {
			problems[key] = unknownFieldMsg
			continue
		}
		if msg := validateConfigValueType(entry, val); msg != "" {
			problems[key] = msg
		}
	}
	return problems
}

func isOrphanToolField(schema map[string]configSchemaField, key string) bool {
	_, known := schema[key]
	return !known && !isReservedToolField(key)
}

func schemaFieldsByKey(fields []configSchemaField) map[string]configSchemaField {
	byKey := make(map[string]configSchemaField, len(fields))
	for _, f := range fields {
		byKey[f.Key] = f
	}
	return byKey
}

func isBlankToolModelAlias(key string, value any) bool {
	return key == ToolModelAliasKey && value == ""
}

type chatModelProblem int

const (
	chatModelUsable chatModelProblem = iota
	chatModelMissing
	chatModelNotConfigured
	chatModelIsDecision
)

func chatModelProblemOf(mc *store.ModelConfiguration) chatModelProblem {
	switch {
	case mc == nil:
		return chatModelMissing
	case !isConfigured(mc):
		return chatModelNotConfigured
	case mc.ModelType == store.ModelTypeDecision:
		return chatModelIsDecision
	default:
		return chatModelUsable
	}
}

func toolModelAliasDetails(ctx context.Context, models *store.ModelConfigRepo, values map[string]map[string]any) (map[string][]string, error) {
	details := map[string][]string{}
	for toolName, toolVals := range values {
		msg, err := toolModelAliasValueProblem(ctx, models, toolVals[ToolModelAliasKey])
		if err != nil {
			return nil, err
		}
		if msg != "" {
			path := toolName + "." + ToolModelAliasKey
			details[path] = append(details[path], msg)
		}
	}
	return details, nil
}

func toolModelAliasValueProblem(ctx context.Context, models *store.ModelConfigRepo, value any) (string, error) {
	if value == nil {
		return "", nil
	}
	alias, isString := value.(string)
	if !isString {
		return "must be a string naming a chat model configuration", nil
	}
	if alias == "" || models == nil {
		return "", nil
	}
	mc, err := models.GetByAlias(ctx, alias)
	if err != nil {
		return "", fmt.Errorf("look up tool model alias: %w", err)
	}
	switch chatModelProblemOf(mc) {
	case chatModelMissing:
		return fmt.Sprintf("no model configuration has the alias %q", alias), nil
	case chatModelNotConfigured:
		return fmt.Sprintf("model %q is not configured; configure it on the Models page first", alias), nil
	case chatModelIsDecision:
		return fmt.Sprintf("model %q is a decision model; a tool needs a chat model", alias), nil
	default:
		return "", nil
	}
}

func toolValuesByTool(values map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(values))
	for toolName, raw := range values {
		toolVals, ok := raw.(map[string]any)
		if !ok || IsReservedToolsetConfigKey(toolName) {
			continue
		}
		out[toolName] = toolVals
	}
	return out
}

func mergeFieldDetails(into map[string][]string, prefix string, from map[string][]string) {
	for path, msgs := range from {
		into[prefix+path] = append(into[prefix+path], msgs...)
	}
}
