// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package schema

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

const agentMemoryHead = "apps:\n  - name: probe_agent\n    app_config:\n      agent_name: probe_agent\n      description: An agent used to probe the memory block.\n"
const agentMemoryTail = "      agent_card:\n        description: Probes the memory block in tests.\n        skills:\n          - id: probe\n            name: Probe\n            description: Probes.\n"

func TestAnAgentConfigCarryingAgentMemoryValidatesOnlyWithTheFlagOn(t *testing.T) {
	block := "      agent_memory:\n        enabled: true\n        max_entries: 50\n        search_min_score: 0.2\n        pipeline:\n          background: true\n          pre_compaction: true\n          instructions: Keep only durable facts.\n        decision:\n          model_alias: judge\n          min_confidence: 0.8\n          screen_saves: true\n          filter_recall: false\n"
	cases := []struct {
		name      string
		flag      string
		wantValid bool
	}{
		{"flag on", "true", true},
		{"flag off", "false", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SAM_FEATURE_AGENT_MEMORY", tc.flag)
			result, err := ValidateConfig([]byte(agentMemoryHead + block + agentMemoryTail))
			if err != nil {
				t.Fatalf("ValidateConfig: %v", err)
			}
			if result.Valid != tc.wantValid {
				t.Errorf("agent with an agent_memory block valid = %v, want %v; errors %+v", result.Valid, tc.wantValid, result.Errors)
			}
		})
	}
}

func TestTheAgentMemoryBlockIsHeldToTheKeysAndRangesTheAgentParses(t *testing.T) {
	t.Setenv("SAM_FEATURE_AGENT_MEMORY", "true")
	cases := []struct {
		name      string
		block     string
		wantValid bool
	}{
		{"empty block", "      agent_memory: {}\n", true},
		{"an unknown key", "      agent_memory:\n        write_approval: true\n", false},
		{"an unknown pipeline key", "      agent_memory:\n        pipeline:\n          nightly: true\n", false},
		{"an unknown decision key", "      agent_memory:\n        decision:\n          model_alias: judge\n          strict: true\n", false},
		{"a decision without a model alias", "      agent_memory:\n        decision:\n          screen_saves: true\n", false},
		{"a negative limit", "      agent_memory:\n        max_entries: -1\n", false},
		{"a limit above the cap", "      agent_memory:\n        max_entries: 1000000001\n", false},
		{"a limit at the cap", "      agent_memory:\n        max_entries: 1000000000\n", true},
		{"a fractional limit", "      agent_memory:\n        max_entries: 2.5\n", false},
		{"a minimum confidence above one", "      agent_memory:\n        decision:\n          model_alias: judge\n          min_confidence: 1.5\n", false},
		{"a negative search score", "      agent_memory:\n        search_min_score: -0.1\n", false},
		{"enabled as text", "      agent_memory:\n        enabled: maybe\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ValidateConfig([]byte(agentMemoryHead + tc.block + agentMemoryTail))
			if err != nil {
				t.Fatalf("ValidateConfig: %v", err)
			}
			if result.Valid != tc.wantValid {
				t.Errorf("valid = %v, want %v; errors %+v", result.Valid, tc.wantValid, result.Errors)
			}
		})
	}
}

func TestTheAgentSchemaDocumentsAgentMemoryOnlyWithTheFlagOn(t *testing.T) {
	for _, flag := range []string{"true", "false"} {
		t.Run(flag, func(t *testing.T) {
			t.Setenv("SAM_FEATURE_AGENT_MEMORY", flag)
			doc, err := SchemaContentFiltered("agent")
			if err != nil {
				t.Fatalf("SchemaContentFiltered: %v", err)
			}
			if got := strings.Contains(string(doc), "agent_memory"); got != (flag == "true") {
				t.Errorf("agent schema mentions agent_memory = %v with the flag %s", got, flag)
			}
			if strings.Contains(string(doc), "x-sam-feature") {
				t.Error("the feature marker leaked into the published schema")
			}
		})
	}
}

func featureMarkers(node any, found *[]any) {
	switch v := node.(type) {
	case map[string]any:
		if marker, ok := v[featureMarker]; ok {
			*found = append(*found, marker)
		}
		for _, child := range v {
			featureMarkers(child, found)
		}
	case []any:
		for _, child := range v {
			featureMarkers(child, found)
		}
	}
}

func TestEveryFeatureMarkerInTheSchemasNamesARegisteredFlag(t *testing.T) {
	reg := features.NewRegistry()
	if err := features.LoadFlags(reg); err != nil {
		t.Fatalf("LoadFlags: %v", err)
	}
	total := 0
	for name, raw := range SchemaFiles() {
		var doc any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		var markers []any
		featureMarkers(doc, &markers)
		for _, marker := range markers {
			total++
			key, isString := marker.(string)
			if !isString {
				t.Errorf("%s: %s is %#v, want a flag name", name, featureMarker, marker)
				continue
			}
			if _, registered := reg.Get(key); !registered {
				t.Errorf("%s: %s names %q, which features.yaml does not register: the property would be hidden whatever the flag says", name, featureMarker, key)
			}
		}
	}
	if total == 0 {
		t.Error("no schema carries an x-sam-feature marker, so this guard checks nothing")
	}
}
