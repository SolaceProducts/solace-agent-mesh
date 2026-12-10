// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"testing"
)

func TestTheAgentCardAdvertisesMemoryToolsOnlyWhileMemoryIsOn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		flagOn bool
		want   bool
	}{
		{"memory on", true, true},
		{"flag off", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newMemoryTestAgent(t, tc.flagOn)
			for _, name := range memoryToolNames {
				if err := agent.tools.Register(&builtinMemoryTool{testBuiltinTool{name: name, description: "memory tool"}}); err != nil {
					t.Fatalf("Register(%s): %v", name, err)
				}
			}
			if err := agent.tools.Register(&testBuiltinTool{name: "other_tool", description: "another tool"}); err != nil {
				t.Fatalf("Register(other_tool): %v", err)
			}
			card := agent.BuildAgentCard()
			var advertised []string
			for _, ext := range card.Capabilities.Extensions {
				if ext.URI != "https://solace.com/a2a/extensions/sam/tools" {
					continue
				}
				tools, _ := ext.Params["tools"].([]any)
				for _, td := range tools {
					if m, ok := td.(map[string]any); ok {
						name, _ := m["name"].(string)
						advertised = append(advertised, name)
					}
				}
			}
			has := func(name string) bool {
				for _, id := range advertised {
					if id == name {
						return true
					}
				}
				return false
			}
			if got := has("memory_search") && has("memory_save"); got != tc.want {
				t.Errorf("card advertises the memory tools = %v, want %v; tools: %v", got, tc.want, advertised)
			}
			if !has("other_tool") {
				t.Errorf("card lost an unrelated tool; tools: %v", advertised)
			}
		})
	}
}
