// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package schema

import (
	"strings"
	"testing"
)

func TestMemoryToolsAreDocumentedOnlyWithTheAgentMemoryFlagOn(t *testing.T) {
	cases := []struct {
		name string
		env  string
		want bool
	}{
		{"flag off", "false", false},
		{"flag on", "true", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SAM_FEATURE_AGENT_MEMORY", tc.env)
			if got := strings.Contains(GenerateToolGroupsTable(), "`memory_tools`"); got != tc.want {
				t.Errorf("tool group table lists memory_tools = %v, want %v", got, tc.want)
			}
			enriched, err := injectToolEnums([]byte("$defs:\n  builtin-group:\n    properties:\n      group_name:\n        type: string\n"))
			if err != nil {
				t.Fatalf("injectToolEnums: %v", err)
			}
			if got := strings.Contains(string(enriched), "memory_tools"); got != tc.want {
				t.Errorf("group_name enum lists memory_tools = %v, want %v", got, tc.want)
			}
			toolSchema, err := injectToolEnums([]byte("$defs:\n  builtin:\n    properties:\n      tool_name:\n        type: string\n"))
			if err != nil {
				t.Fatalf("injectToolEnums(tool_name): %v", err)
			}
			for _, name := range []string{"memory_search", "memory_save"} {
				if got := strings.Contains(string(toolSchema), name); got != tc.want {
					t.Errorf("tool_name description lists %s = %v, want %v", name, got, tc.want)
				}
				if !ValidBuiltinToolNames[name] {
					t.Errorf("%s stopped being a valid tool name: the flag hides it from documentation, not from validation", name)
				}
			}
			if !IsValidBuiltinGroup("memory_tools") {
				t.Error("memory_tools stopped being a valid group: the flag hides it from documentation, not from validation")
			}
		})
	}
}
