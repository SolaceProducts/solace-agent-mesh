// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
)

func warningsFor(t *testing.T, values map[string]any) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(original) })

	if _, err := ParseAgentConfig(config.FromMap(values)); err != nil {
		t.Fatalf("ParseAgentConfig: %v", err)
	}

	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err == nil && rec["msg"] == emptyMemoryKeyWarning {
			out = append(out, rec)
		}
	}
	return out
}

func TestAnEmptyAgentMemoryValueIsReadAsUnsetAndSaysSoOnce(t *testing.T) {
	cases := []struct {
		name     string
		block    any
		wantKeys []string
	}{
		{"a bare agent_memory", nil, []string{"agent_memory"}},
		{"a blank agent_memory", "  ", []string{"agent_memory"}},
		{"an empty enabled", map[string]any{"enabled": nil}, []string{"agent_memory.enabled"}},
		{"an empty pipeline and decision", map[string]any{"pipeline": nil, "decision": ""}, []string{"agent_memory.decision", "agent_memory.pipeline"}},
		{"an empty limit", map[string]any{"max_entries": nil}, []string{"agent_memory.max_entries"}},
		{"nothing empty", map[string]any{"enabled": true, "max_entries": 5}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			warned := warningsFor(t, map[string]any{"agent_name": "support", "agent_memory": tc.block})
			var keys []string
			for _, rec := range warned {
				if rec["level"] != "WARN" || rec["agentName"] != "support" {
					t.Errorf("warning = %v, want a Warn naming the agent", rec)
				}
				keys = append(keys, rec["key"].(string))
			}
			if len(keys) != len(tc.wantKeys) {
				t.Fatalf("warned for keys %v, want %v", keys, tc.wantKeys)
			}
			for _, want := range tc.wantKeys {
				found := false
				for _, got := range keys {
					found = found || got == want
				}
				if !found {
					t.Errorf("no warning for %s; got %v", want, keys)
				}
			}
		})
	}
}

func TestAnAbsentAgentMemoryKeyIsNotWarnedAbout(t *testing.T) {
	if warned := warningsFor(t, map[string]any{"agent_name": "support"}); len(warned) != 0 {
		t.Errorf("warned about an agent with no agent_memory key: %v", warned)
	}
}
