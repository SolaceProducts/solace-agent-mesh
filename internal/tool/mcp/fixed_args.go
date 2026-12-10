// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"fmt"
	"maps"
	"slices"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const FixedArgumentsKey = "fixed_arguments"

const sourceConnectorIDKey = "source_connector_id"

func DeclaresFixedArguments(raw map[string]any) bool {
	_, present := raw[FixedArgumentsKey]
	return present
}

func builtByConnector(raw map[string]any) bool {
	id, _ := raw[sourceConnectorIDKey].(string)
	return id != ""
}

func parseFixedArguments(cfg *ToolsetConfig, raw map[string]any) error {
	value, present := raw[FixedArgumentsKey]
	if !present || value == nil {
		return nil
	}
	if !builtByConnector(raw) {
		return fmt.Errorf("mcp tool config: %s is set only by a connector and is not supported on a hand-written tool entry", FixedArgumentsKey)
	}
	fixed, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("mcp tool config: %s must be a map of argument name to value, got %T", FixedArgumentsKey, value)
	}
	for name := range fixed {
		if name == "" {
			return fmt.Errorf("mcp tool config: %s has an empty argument name", FixedArgumentsKey)
		}
	}
	if len(fixed) > 0 {
		cfg.FixedArguments = maps.Clone(fixed)
	}
	return nil
}

func (t *MCPTool) bindFixedArguments(fixed map[string]any) *MCPTool {
	declared := maps.Clone(fixed)
	maps.DeleteFunc(declared, func(name string, _ any) bool { return !schemaDeclares(t.parameters, name) })
	if len(declared) == 0 {
		return t
	}
	t.fixedArgs = declared
	t.parameters = withoutProperties(t.parameters, slices.Sorted(maps.Keys(declared)))
	return t
}

var composedSchemaKeywords = []string{"allOf", "anyOf", "oneOf", "$ref", "if", "then", "else", "not", "dependentSchemas", "patternProperties"}

func schemaDeclares(schema *tool.JSONSchema, name string) bool {
	if schema == nil {
		return false
	}
	if _, ok := schema.Properties[name]; ok {
		return true
	}
	if rawProps, present := schema.Raw["properties"]; present {
		props, plain := rawProps.(map[string]any)
		if !plain {
			return true
		}
		if _, ok := props[name]; ok {
			return true
		}
	}
	return slices.ContainsFunc(composedSchemaKeywords, func(keyword string) bool {
		_, ok := schema.Raw[keyword]
		return ok
	})
}

func unboundFixedArguments(fixed map[string]any, tools []*MCPTool) []string {
	var unbound []string
	for _, name := range slices.Sorted(maps.Keys(fixed)) {
		if !slices.ContainsFunc(tools, func(t *MCPTool) bool { _, ok := t.fixedArgs[name]; return ok }) {
			unbound = append(unbound, name)
		}
	}
	return unbound
}

func withFixedArguments(args, fixed map[string]any) map[string]any {
	if len(fixed) == 0 {
		return args
	}
	merged := make(map[string]any, len(args)+len(fixed))
	maps.Copy(merged, args)
	maps.Copy(merged, fixed)
	return merged
}

func withoutProperties(schema *tool.JSONSchema, names []string) *tool.JSONSchema {
	if schema == nil {
		return nil
	}
	bound := func(name string) bool { return slices.Contains(names, name) }
	out := &tool.JSONSchema{
		Type:       schema.Type,
		Properties: maps.Clone(schema.Properties),
		Required:   slices.DeleteFunc(slices.Clone(schema.Required), bound),
	}
	for _, name := range names {
		delete(out.Properties, name)
	}
	if schema.Raw != nil {
		out.Raw = rawWithoutProperties(schema.Raw, bound)
	}
	return out
}

func rawWithoutProperties(raw map[string]any, bound func(string) bool) map[string]any {
	out := maps.Clone(raw)
	if props, ok := raw["properties"].(map[string]any); ok {
		kept := maps.Clone(props)
		maps.DeleteFunc(kept, func(name string, _ any) bool { return bound(name) })
		out["properties"] = kept
	}
	switch required := raw["required"].(type) {
	case []any:
		out["required"] = slices.DeleteFunc(slices.Clone(required), func(v any) bool {
			name, _ := v.(string)
			return bound(name)
		})
	case []string:
		out["required"] = slices.DeleteFunc(slices.Clone(required), bound)
	}
	return out
}
