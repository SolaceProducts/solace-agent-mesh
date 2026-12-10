// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package samapp

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func TestParseModelConfig_PropagateTraceContext(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		raw  map[string]any
		want *bool
	}{
		"absent defaults to unset":  {map[string]any{"model": "openai/gpt-4o"}, nil},
		"false":                     {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": false}, new(false)},
		"true":                      {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": true}, new(true)},
		"null is treated as absent": {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": nil}, nil},
		"quoted false":              {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": "false"}, new(false)},
		"quoted TRUE":               {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": "TRUE"}, new(true)},
		"quoted false with spaces":  {map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": " false "}, new(false)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := ParseModelConfig(c.raw, slog.Default())
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(c.want, cfg.PropagateTraceContext); diff != "" {
				t.Fatalf("PropagateTraceContext mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestParseModelConfig_PropagateTraceContextRejectsAnythingButTrueOrFalse(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]any{
		"word":          "no",
		"quoted zero":   "0",
		"quoted one":    "1",
		"short letter":  "t",
		"number":        0,
		"float":         1.0,
		"list of bools": []any{true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseModelConfig(map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": value}, slog.Default())
			if err == nil {
				t.Fatalf("want an error for %#v", value)
			}
			if !strings.Contains(err.Error(), "propagate_trace_context must be true or false") {
				t.Fatalf("error = %q, want it to name the key and the accepted values", err)
			}
		})
	}
}

func TestParseModelConfig_PropagateTraceContextIsNotForwardedToTheProvider(t *testing.T) {
	t.Parallel()
	raw := map[string]any{"model": "openai/gpt-4o", "propagate_trace_context": false}
	WithModelParams(raw, map[string]any{"propagate_trace_context": false, "top_p": 0.9})
	cfg, err := ParseModelConfig(raw, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(map[string]any{"top_p": 0.9}, cfg.RequestDefaults.ExtraParams); diff != "" {
		t.Fatalf("ExtraParams mismatch (-want +got):\n%s", diff)
	}
	if _, leaked := cfg.ProviderConfig[llm.PropagateTraceContextKey]; leaked {
		t.Fatalf("ProviderConfig carries the key: %v", cfg.ProviderConfig)
	}
}
