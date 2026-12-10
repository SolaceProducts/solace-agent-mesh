// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
)

func memoryBlock(memory map[string]any) config.Config {
	return config.FromMap(map[string]any{"agent_name": "support", "agent_memory": memory})
}

func TestEveryAgentMemorySettingReachesTheRunningConfig(t *testing.T) {
	t.Parallel()
	ac, err := ParseAgentConfig(memoryBlock(map[string]any{
		"enabled": true, "digest_max_chars": 1500, "max_entries": 50, "max_total_chars": 9000, "max_entry_chars": 300,
		"search_min_score": 1, "recall_limit": 4,
		"decision": map[string]any{"model_alias": " jev ", "screen_saves": false, "filter_recall": false, "min_confidence": 1},
		"pipeline": map[string]any{"background": true, "pre_compaction": true, "instructions": "keep units"},
	}))
	if err != nil {
		t.Fatalf("ParseAgentConfig: %v", err)
	}
	m := ac.AgentMemory
	if m == nil || !m.Enabled {
		t.Fatalf("agent memory = %+v, want it enabled", m)
	}
	l := m.Limits
	if l.DigestMaxChars != 1500 || l.MaxEntries != 50 || l.MaxTotalChars != 9000 || l.MaxEntryChars != 300 || l.RecallLimit != 4 || l.SearchMinScore != 1 {
		t.Errorf("limits = %+v, want every limit as configured, an integer search_min_score included", l)
	}
	if d := m.Decision; d == nil || d.ModelAlias != "jev" || d.Gate.ScreenSaves || d.Gate.FilterRecall || d.Gate.MinConfidence != 1 {
		t.Errorf("decision = %+v, want alias jev, screen_saves and filter_recall off, min_confidence 1", d)
	}
	if p := m.Pipeline; !p.Background || !p.PreCompaction || p.Instructions != "keep units" {
		t.Errorf("pipeline = %+v, want background and pre_compaction on with the instructions", p)
	}
}

func TestAgentMemoryLimitsAndConfidenceAreHeldToTheirRanges(t *testing.T) {
	t.Parallel()
	refused := []struct {
		name  string
		block map[string]any
		want  string
	}{
		{"negative digest_max_chars", map[string]any{"digest_max_chars": -1}, "must not be negative"},
		{"negative max_total_chars", map[string]any{"max_total_chars": -1}, "must not be negative"},
		{"negative max_entry_chars", map[string]any{"max_entry_chars": -1}, "must not be negative"},
		{"negative max_entries", map[string]any{"max_entries": -1}, "must not be negative"},
		{"negative search_min_score", map[string]any{"search_min_score": -0.5}, "must not be negative"},
		{"negative integer search_min_score", map[string]any{"search_min_score": -1}, "must not be negative"},
		{"min_confidence below 0", map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": -0.1}}, "between 0 and 1"},
		{"min_confidence above 1", map[string]any{"decision": map[string]any{"model_alias": "jev", "min_confidence": 1.01}}, "between 0 and 1"},
		{"a blank model_alias", map[string]any{"decision": map[string]any{"model_alias": "  "}}, "model_alias is required"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseAgentConfig(memoryBlock(tc.block)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	accepted := []map[string]any{
		{"digest_max_chars": 0, "max_total_chars": 0, "max_entry_chars": 0, "search_min_score": 0},
		{"decision": map[string]any{"model_alias": "jev", "min_confidence": 0}},
		{"decision": map[string]any{"model_alias": "jev", "min_confidence": 1}},
		{"decision": map[string]any{"model_alias": "jev", "min_confidence": 0.7}},
	}
	for _, block := range accepted {
		if _, err := ParseAgentConfig(memoryBlock(block)); err != nil {
			t.Errorf("%v: err = %v, want it accepted", block, err)
		}
	}
}
