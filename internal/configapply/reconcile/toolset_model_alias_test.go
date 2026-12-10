// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"context"
	"reflect"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

const modelAliasKey = "_model_alias"

var modelAliasTools = []apiv2.ToolsetTool{
	toolWithConfigKeys("lookup", "region"),
	{ToolName: "summarize"},
}

func TestCheckToolsetConfigKeys_ModelAlias(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		config map[string]any
	}{
		{name: "flat model alias is accepted", config: map[string]any{modelAliasKey: "fast"}},
		{name: "model alias on a tool with settings is accepted", config: map[string]any{"lookup": map[string]any{modelAliasKey: "fast"}}},
		{name: "model alias on a tool with no settings is accepted", config: map[string]any{"summarize": map[string]any{modelAliasKey: "fast"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := checkToolsetConfigKeys("ledger", modelAliasTools, tc.config); err != nil {
				t.Errorf("checkToolsetConfigKeys error = %v, want nil", err)
			}
		})
	}
}

func TestProjectConfigByTools_ModelAlias(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		flat map[string]any
		want map[string]any
	}{
		{
			name: "flat model alias reaches every tool",
			flat: map[string]any{modelAliasKey: "fast", "region": "us"},
			want: map[string]any{
				"lookup":    map[string]any{modelAliasKey: "fast", "region": "us"},
				"summarize": map[string]any{modelAliasKey: "fast"},
			},
		},
		{
			name: "per-tool model alias wins over the flat one",
			flat: map[string]any{modelAliasKey: "fast", "summarize": map[string]any{modelAliasKey: "smart"}},
			want: map[string]any{
				"lookup":    map[string]any{modelAliasKey: "fast"},
				"summarize": map[string]any{modelAliasKey: "smart"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := projectConfigByTools(modelAliasTools, tc.flat); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("projection = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestToolsetConfigPatch_ModelAlias(t *testing.T) {
	t.Parallel()
	stored := map[string]any{
		"lookup":    map[string]any{"region": "us", modelAliasKey: "fast"},
		"summarize": map[string]any{modelAliasKey: "fast"},
	}
	tests := []struct {
		name    string
		desired map[string]any
		wantSet bool
		want    map[string]any
	}{
		{
			name:    "an unchanged alias sends no update",
			desired: stored,
			wantSet: false,
			want:    nil,
		},
		{
			name: "a changed alias on a tool with no settings is sent",
			desired: map[string]any{
				"lookup":    map[string]any{"region": "us", modelAliasKey: "fast"},
				"summarize": map[string]any{modelAliasKey: "smart"},
			},
			wantSet: true,
			want:    map[string]any{"summarize": map[string]any{modelAliasKey: "smart"}},
		},
		{
			name:    "a removed alias is cleared",
			desired: map[string]any{"lookup": map[string]any{"region": "us"}, "summarize": map[string]any{modelAliasKey: "fast"}},
			wantSet: true,
			want:    map[string]any{"lookup": map[string]any{modelAliasKey: nil}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, err := toolsetConfigPatch(modelAliasTools, tc.desired, stored)
			if err != nil {
				t.Fatalf("toolsetConfigPatch(%v, stored): %v", tc.desired, err)
			}
			if body.Values.Set != tc.wantSet || !reflect.DeepEqual(normalizeJSON(t, body.Values.Value), normalizeJSON(t, tc.want)) {
				t.Errorf("values = %#v (set=%t), want %#v (set=%t)", body.Values.Value, body.Values.Set, tc.want, tc.wantSet)
			}
		})
	}
}

func TestToolsetConfigChanged_FlatModelAlias(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		stored      map[string]any
		wantChanged bool
	}{
		{
			name: "flat alias matching every stored tool is unchanged",
			stored: map[string]any{
				"lookup":    map[string]any{modelAliasKey: "fast"},
				"summarize": map[string]any{modelAliasKey: "fast"},
			},
		},
		{
			name: "flat alias differing from one stored tool is a change",
			stored: map[string]any{
				"lookup":    map[string]any{modelAliasKey: "fast"},
				"summarize": map[string]any{modelAliasKey: "smart"},
			},
			wantChanged: true,
		},
		{
			name:        "flat alias missing from a stored tool is a change",
			stored:      map[string]any{"lookup": map[string]any{modelAliasKey: "fast"}},
			wantChanged: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			td := &toolsetDesired{name: "ledger", config: map[string]any{modelAliasKey: "fast"}}
			existing := wire.ToolsetResponse{ID: "id-1", Name: "ledger", Tools: modelAliasTools}
			fetch := func(_ context.Context, _ string) (*wire.ToolsetConfiguration, error) {
				return &wire.ToolsetConfiguration{Values: tc.stored}, nil
			}

			changed, _, err := toolsetConfigChanged(t.Context(), td, existing, fetch)

			if err != nil {
				t.Fatalf("toolsetConfigChanged: %v", err)
			}
			if changed != tc.wantChanged {
				t.Errorf("changed = %t, want %t", changed, tc.wantChanged)
			}
		})
	}
}
