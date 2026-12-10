// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"math"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/pkg/schema"
)

func TestParseAgentConfigAgentMemory(t *testing.T) {
	t.Parallel()
	base := func(memory any) config.Config {
		m := map[string]any{"agent_name": "support"}
		if memory != nil {
			m["agent_memory"] = memory
		}
		return config.FromMap(m)
	}

	ac, err := ParseAgentConfig(base(nil))
	if err != nil || ac.AgentMemory != nil {
		t.Fatalf("absent block: %+v, %v", ac.AgentMemory, err)
	}

	ac, err = ParseAgentConfig(base(map[string]any{
		"enabled": true, "digest_max_chars": 1500, "max_entries": 50.0, "search_min_score": 0.2,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if m := ac.AgentMemory; m == nil || !m.Enabled || m.Limits.DigestMaxChars != 1500 ||
		m.Limits.MaxEntries != 50 || m.Limits.SearchMinScore != 0.2 || m.Limits.RecallLimit != 0 {
		t.Fatalf("parsed = %+v", ac.AgentMemory)
	}

	for limit, want := range map[int]int{8: 8, 0: -1} {
		ac, err = ParseAgentConfig(base(map[string]any{"enabled": true, "recall_limit": limit}))
		if err != nil || ac.AgentMemory.Limits.RecallLimit != want {
			t.Fatalf("recall_limit %d: parsed %+v, %v; want %d", limit, ac.AgentMemory, err, want)
		}
	}

	ac, err = ParseAgentConfig(base(map[string]any{
		"enabled": true, "decision": map[string]any{"model_alias": "jev", "filter_recall": false},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if d := ac.AgentMemory.Decision; d == nil || d.ModelAlias != "jev" || !d.Gate.ScreenSaves || d.Gate.FilterRecall {
		t.Fatalf("decision = %+v", ac.AgentMemory.Decision)
	}

	ac, err = ParseAgentConfig(base(map[string]any{
		"enabled": true, "pipeline": map[string]any{"background": true, "instructions": " keep customer preferences "},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if p := ac.AgentMemory.Pipeline; !p.Background || p.PreCompaction || p.Instructions != "keep customer preferences" {
		t.Fatalf("pipeline = %+v", p)
	}

	ac, err = ParseAgentConfig(base(map[string]any{
		"enabled": "yes", "decision": map[string]any{"model_alias": "jev", "screen_saves": "off"}, "pipeline": map[string]any{"background": "ON"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if m := ac.AgentMemory; !m.Enabled || m.Decision.Gate.ScreenSaves || !m.Pipeline.Background {
		t.Fatalf("spelled-out booleans parsed as %+v", m)
	}

	ac, err = ParseAgentConfig(base(map[string]any{"decision": map[string]any{"model_alias": "jev"}, "pipeline": map[string]any{"instructions": "keep it short"}}))
	if err != nil {
		t.Fatal(err)
	}
	if m := ac.AgentMemory; m.Enabled || !m.Decision.Gate.ScreenSaves || !m.Decision.Gate.FilterRecall || m.Pipeline.Background || m.Pipeline.PreCompaction {
		t.Fatalf("a block with no booleans parsed as %+v (decision %+v), want memory off, the gate on and learning off", m, m.Decision)
	}

	ac, err = ParseAgentConfig(base(map[string]any{
		"enabled": true, "max_entries": "50", "search_min_score": "0.25", "recall_limit": "4",
		"decision": map[string]any{"model_alias": "jev", "min_confidence": "0.9"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if m := ac.AgentMemory; m.Limits.MaxEntries != 50 || m.Limits.SearchMinScore != 0.25 || m.Limits.RecallLimit != 4 || m.Decision.Gate.MinConfidence != 0.9 {
		t.Fatalf("numbers written as strings parsed as %+v (decision %+v)", m.Limits, m.Decision.Gate)
	}

	for _, bad := range []struct {
		block any
		want  string
	}{
		{map[string]any{"enabled": true, "scopes": []any{"project"}}, "agent_memory.scopes is not supported"},
		{map[string]any{"write_approval": true}, "agent_memory.write_approval is not supported"},
		{map[string]any{"pipeline": map[string]any{"enabled": true}}, "agent_memory.pipeline.enabled is not supported"},
		{map[string]any{"pipeline": "on"}, "pipeline must be a mapping"},
		{map[string]any{"max_entries": -1}, "must not be negative"},
		{map[string]any{"recall_limit": -2}, "recall_limit must not be negative"},
		{"yes", "must be a mapping"},
		{map[string]any{"decision": map[string]any{"min_confidence": 0.8}}, "model_alias is required"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": 2}}, "between 0 and 1"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "api_key": "x"}}, "decision.api_key is not supported"},
		{map[string]any{"enabled": "maybe"}, "agent_memory.enabled must be true or false"},
		{map[string]any{"max_entries": "ten"}, "agent_memory.max_entries must be a finite number"},
		{map[string]any{"digest_max_chars": true}, "agent_memory.digest_max_chars must be a finite number"},
		{map[string]any{"search_min_score": "high"}, "agent_memory.search_min_score must be a finite number"},
		{map[string]any{"recall_limit": "abc"}, "agent_memory.recall_limit must be a finite number"},
		{map[string]any{"max_total_chars": "lots"}, "agent_memory.max_total_chars must be a finite number"},
		{map[string]any{"max_entry_chars": []any{1}}, "agent_memory.max_entry_chars must be a finite number"},
		{map[string]any{"search_min_score": "NaN"}, "agent_memory.search_min_score must be a finite number"},
		{map[string]any{"search_min_score": math.NaN()}, "agent_memory.search_min_score must be a finite number"},
		{map[string]any{"search_min_score": -0.1}, "agent_memory.search_min_score must not be negative"},
		{map[string]any{"max_entries": "Inf"}, "agent_memory.max_entries must be a finite number"},
		{map[string]any{"max_entries": math.Inf(1)}, "agent_memory.max_entries must be a finite number"},
		{map[string]any{"max_entries": 2.7}, "agent_memory.max_entries must be a whole number"},
		{map[string]any{"max_entries": -0.5}, "agent_memory.max_entries must be a whole number"},
		{map[string]any{"max_entries": 1e30}, "agent_memory.max_entries must be at most 1000000000"},
		{map[string]any{"max_entries": "1e30"}, "agent_memory.max_entries must be at most 1000000000"},
		{map[string]any{"recall_limit": 0.5}, "agent_memory.recall_limit must be a whole number"},
		{map[string]any{"digest_max_chars": 1000000001}, "agent_memory.digest_max_chars must be at most 1000000000"},
		{map[string]any{"max_entries": 1000000001}, "agent_memory.max_entries must be at most 1000000000"},
		{map[string]any{"max_total_chars": 1000000001}, "agent_memory.max_total_chars must be at most 1000000000"},
		{map[string]any{"max_entry_chars": 1000000001}, "agent_memory.max_entry_chars must be at most 1000000000"},
		{map[string]any{"recall_limit": 1000000001}, "agent_memory.recall_limit must be at most 1000000000"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": math.NaN()}}, "agent_memory.decision.min_confidence must be a finite number"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": "NaN"}}, "agent_memory.decision.min_confidence must be a finite number"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": math.Inf(1)}}, "agent_memory.decision.min_confidence must be a finite number"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": -0.1}}, "between 0 and 1"},
		{map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": "sure"}}, "agent_memory.decision.min_confidence must be a finite number"},
		{map[string]any{"enabled": true, "decision": map[string]any{"model_alias": "jev", "screen_saves": "flase"}}, "agent_memory.decision.screen_saves must be true or false"},
		{map[string]any{"enabled": true, "decision": map[string]any{"model_alias": "jev", "filter_recall": "ture"}}, "agent_memory.decision.filter_recall must be true or false"},
		{map[string]any{"enabled": true, "pipeline": map[string]any{"background": "nope"}}, "agent_memory.pipeline.background must be true or false"},
		{map[string]any{"enabled": true, "pipeline": map[string]any{"pre_compaction": 3}}, "agent_memory.pipeline.pre_compaction must be true or false"},
	} {
		if _, err := ParseAgentConfig(base(bad.block)); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%v: err = %v, want %q", bad.block, err, bad.want)
		}
	}
}

func TestTheCountLimitsAcceptTheCapItself(t *testing.T) {
	t.Parallel()
	block := map[string]any{"enabled": true, "digest_max_chars": 1e9, "max_entries": 1000000000, "max_total_chars": "1000000000", "max_entry_chars": 1e9, "recall_limit": 1e9}
	ac, err := ParseAgentConfig(config.FromMap(map[string]any{"agent_name": "support", "agent_memory": block}))
	if err != nil {
		t.Fatalf("ParseAgentConfig at the cap = %v, want it accepted", err)
	}
	if got := ac.AgentMemory.Limits.MaxEntries; got != agentmemory.MaxCountLimit {
		t.Errorf("MaxEntries = %d, want %d", got, agentmemory.MaxCountLimit)
	}
}

func TestABareOrEmptyAgentMemoryKeyIsIgnoredLikeAnUnsetOne(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		block any
	}{
		{"a bare key", nil},
		{"an empty string from a template", ""},
		{"a blank string", "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ac, err := ParseAgentConfig(config.FromMap(map[string]any{"agent_name": "support", "agent_memory": tc.block}))
			if err != nil {
				t.Fatalf("ParseAgentConfig with agent_memory %#v = %v; want no error, as when the key is absent", tc.block, err)
			}
			if ac.AgentMemory != nil {
				t.Errorf("agent_memory %#v parsed to %+v, want no memory config", tc.block, ac.AgentMemory)
			}
		})
	}
}

func TestAnEmptyKeyInsideTheAgentMemoryBlockIsIgnoredLikeAnUnsetOne(t *testing.T) {
	t.Parallel()
	blocks := []map[string]any{
		{"enabled": nil},
		{"enabled": ""},
		{"pipeline": nil},
		{"decision": nil},
		{"pipeline": map[string]any{"background": nil, "pre_compaction": ""}},
		{"max_entries": nil, "recall_limit": nil, "search_min_score": "", "digest_max_chars": nil},
	}
	for _, block := range blocks {
		ac, err := ParseAgentConfig(config.FromMap(map[string]any{"agent_name": "support", "agent_memory": block}))
		if err != nil {
			t.Errorf("ParseAgentConfig with agent_memory %#v = %v; want an empty value read as unset", block, err)
			continue
		}
		if ac.AgentMemory == nil || ac.AgentMemory.Enabled || ac.AgentMemory.Decision != nil || ac.AgentMemory.Pipeline.Background || ac.AgentMemory.Limits.RecallLimit != 0 {
			t.Errorf("agent_memory %#v parsed to %+v, want memory off with no pipeline or decision and the default recall limit", block, ac.AgentMemory)
		}
	}
}

func TestAMalformedAgentMemoryValueStillRefusesTheLoad(t *testing.T) {
	t.Parallel()
	for _, block := range []any{"yes", 3, []any{"a"}, map[string]any{"enabled": []any{true}}, map[string]any{"pipeline": "on"}} {
		if _, err := ParseAgentConfig(config.FromMap(map[string]any{"agent_name": "support", "agent_memory": block})); err == nil {
			t.Errorf("ParseAgentConfig with agent_memory %#v = nil error, want the malformed value refused", block)
		}
	}
}

func schemaKeys(t *testing.T, node map[string]any) []string {
	t.Helper()
	props, ok := node["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema node has no properties: %v", node)
	}
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestTheAgentSchemaListsExactlyTheKeysTheParserAccepts(t *testing.T) {
	t.Parallel()
	raw, err := schema.SchemaContent("agent")
	if err != nil {
		t.Fatalf("SchemaContent: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal the agent schema: %v", err)
	}
	memory := doc["properties"].(map[string]any)["agent_memory"].(map[string]any)
	nested := func(parent map[string]any, key string) map[string]any {
		return parent["properties"].(map[string]any)[key].(map[string]any)
	}
	cases := []struct {
		name   string
		node   map[string]any
		parsed []string
	}{
		{"agent_memory", memory, agentMemoryKeys},
		{"agent_memory.pipeline", nested(memory, "pipeline"), agentMemoryPipelineKeys},
		{"agent_memory.decision", nested(memory, "decision"), agentMemoryDecisionKeys},
	}
	for _, tc := range cases {
		want := slices.Sorted(slices.Values(tc.parsed))
		if got := schemaKeys(t, tc.node); !slices.Equal(got, want) {
			t.Errorf("%s: schema keys %v, parser keys %v", tc.name, got, want)
		}
	}
}
