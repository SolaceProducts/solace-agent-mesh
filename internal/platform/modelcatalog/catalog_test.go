// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package modelcatalog

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const tableJSON = `{"sourceCommit": "0123456789abcdef0123456789abcdef01234567", "dataAsOf": "2026-11-20T08:30:00Z", "providers": {
  "openai": {"id": "openai", "models": {
    "gpt-4o": {"cost": {"input": 2.5, "output": 10, "cache_read": 1.25}, "limit": {"context": 128000, "input": 100000, "output": 16384}},
    "shared-model": {"cost": {"input": 1, "output": 2}, "limit": {"context": 1000}},
    "jev-1.13.0": {"cost": {"input": 1, "output": 2}, "limit": {"context": 1000}},
    "limits-only": {"limit": {"context": 32000, "output": 4096}},
    "nothing-known": {"name": "Nothing Known"},
    "jev-limits": {"limit": {"context": 1000}},
    "fine-rate": {"cost": {"input": 0.00875, "output": 0.00005}},
    "too-pricey": {"cost": {"input": 2000000, "output": 1}, "limit": {"context": 8000}},
    "input-only": {"cost": {"input": 1}, "limit": {"context": 8000}},
    "half-cache": {"cost": {"input": 1, "output": 2, "cache_write": 1.5}}
  }},
  "anthropic": {"id": "anthropic", "models": {
    "claude-sonnet-4-5": {"cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75}, "limit": {"context": 200000, "output": 64000}}
  }},
  "google": {"id": "google", "models": {
    "gemini-2.5-flash": {"cost": {"input": 0.3, "output": 2.5, "cache_read": 0.075}, "limit": {"context": 1048576, "output": 65536}}
  }},
  "google-vertex": {"id": "google-vertex", "models": {
    "claude-sonnet-4-5@20250929": {"cost": {"input": 3, "output": 15}, "limit": {"context": 200000}}
  }},
  "amazon-bedrock": {"id": "amazon-bedrock", "models": {
    "us.anthropic.claude-sonnet-4-5-20250929-v1:0": {"cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75}, "limit": {"context": 200000}}
  }},
  "azure": {"id": "azure", "models": {
    "gpt-4o": {"cost": {"input": 5, "output": 20}, "limit": {"context": 128000}},
    "Phi-4": {"cost": {"input": 0.125, "output": 0.5}, "limit": {"context": 16000}}
  }},
  "mistral": {"id": "mistral", "models": {
    "shared-model": {"cost": {"input": 3, "output": 4}, "limit": {"context": 2000}},
    "mistral-small": {"cost": {"input": 0.1, "output": 0.3}, "limit": {"context": 128000}}
  }},
  "gateway-a": {"id": "gateway-a", "models": {
    "typesafe-ai/jev-1.13.0": {"type": "decision", "cost": {"input": 0.042, "output": 0}, "limit": {"context": 32000}},
    "typesafe-ai/jev": {"type": "decision", "cost": {"input": 0.042, "output": 0}, "limit": {"context": 32000}},
    "google/gemini-decision-1": {"type": "decision", "cost": {"input": 0.1, "output": 0}, "limit": {"context": 262144}},
    "vendor/unpriced-decision": {"type": "decision", "limit": {"context": 8000}},
    "vendor/jev-limits": {"type": "decision", "cost": {"input": 0.5, "output": 0}},
    "typesafe/jev-1.13": {"type": "decision", "cost": {"input": 0.042, "output": 0, "cache_read": 0}}
  }},
  "gateway-b": {"id": "gateway-b", "models": {
    "jev-1.13.0": {"type": "decision", "cost": {"input": 0.042, "output": 0}, "limit": {"context": 64000}},
    "jev-1.13": {"type": "decision", "cost": {"input": 0.042, "output": 0}},
    "jev": {"type": "decision", "cost": {"input": 0.084, "output": 0}, "limit": {"context": 64000}}
  }}
}}`

func fixtureTable(t *testing.T) Table {
	t.Helper()
	var table Table
	if err := json.Unmarshal([]byte(tableJSON), &table); err != nil {
		t.Fatalf("json.Unmarshal(tableJSON) error: %v", err)
	}
	return table
}

func ptr(s string) *string { return &s }

func TestLookupResolvesAModelConfigurationToItsCatalogEntry(t *testing.T) {
	parsed := catalogOf(fixtureTable(t))
	tests := []struct {
		name      string
		provider  string
		modelName string
		decision  bool
		want      Entry
		wantOK    bool
	}{
		{
			name:     "openai with cache read only prices cache writes at the input rate and takes the input limit",
			provider: "openai", modelName: "gpt-4o",
			want:   Entry{CatalogModelID: "openai/gpt-4o", Pricing: &Pricing{Input: "2.5", Output: "10", CacheRead: ptr("1.25"), CacheWrite: ptr("2.5")}, MaxInputTokens: 100000},
			wantOK: true,
		},
		{
			name:     "anthropic with both cache rates carries them and takes the context limit",
			provider: "anthropic", modelName: "claude-sonnet-4-5",
			want: Entry{CatalogModelID: "anthropic/claude-sonnet-4-5", Pricing: &Pricing{
				Input: "3", Output: "15", CacheRead: ptr("0.3"), CacheWrite: ptr("3.75"),
			}, MaxInputTokens: 200000},
			wantOK: true,
		},
		{
			name:     "a name padded with spaces is trimmed",
			provider: "anthropic", modelName: "  claude-sonnet-4-5 ",
			want: Entry{CatalogModelID: "anthropic/claude-sonnet-4-5", Pricing: &Pricing{
				Input: "3", Output: "15", CacheRead: ptr("0.3"), CacheWrite: ptr("3.75"),
			}, MaxInputTokens: 200000},
			wantOK: true,
		},
		{
			name:     "google ai studio strips the gemini prefix",
			provider: "google_ai_studio", modelName: "gemini/gemini-2.5-flash",
			want:   Entry{CatalogModelID: "google/gemini-2.5-flash", Pricing: &Pricing{Input: "0.3", Output: "2.5", CacheRead: ptr("0.075"), CacheWrite: ptr("0.3")}, MaxInputTokens: 1048576},
			wantOK: true,
		},
		{
			name:     "vertex ai strips its prefix and reads the vertex table",
			provider: "vertex_ai", modelName: "vertex_ai/claude-sonnet-4-5@20250929",
			want:   Entry{CatalogModelID: "google-vertex/claude-sonnet-4-5@20250929", Pricing: &Pricing{Input: "3", Output: "15"}, MaxInputTokens: 200000},
			wantOK: true,
		},
		{
			name:     "bedrock strips its prefix and keeps the regional id",
			provider: "bedrock", modelName: "bedrock/us.anthropic.claude-sonnet-4-5-20250929-v1:0",
			want: Entry{CatalogModelID: "amazon-bedrock/us.anthropic.claude-sonnet-4-5-20250929-v1:0", Pricing: &Pricing{
				Input: "3", Output: "15", CacheRead: ptr("0.3"), CacheWrite: ptr("3.75"),
			}, MaxInputTokens: 200000},
			wantOK: true,
		},
		{
			name:     "azure reads the azure table by deployment name",
			provider: "azure_openai", modelName: "gpt-4o",
			want:   Entry{CatalogModelID: "azure/gpt-4o", Pricing: &Pricing{Input: "5", Output: "20"}, MaxInputTokens: 128000},
			wantOK: true,
		},
		{
			name:     "azure matches a deployment name and its prefix whatever their case",
			provider: "azure_openai", modelName: "Azure/GPT-4o",
			want:   Entry{CatalogModelID: "azure/gpt-4o", Pricing: &Pricing{Input: "5", Output: "20"}, MaxInputTokens: 128000},
			wantOK: true,
		},
		{
			name:     "azure matches a table id that carries capitals",
			provider: "azure_openai", modelName: "phi-4",
			want:   Entry{CatalogModelID: "azure/Phi-4", Pricing: &Pricing{Input: "0.125", Output: "0.5"}, MaxInputTokens: 16000},
			wantOK: true,
		},
		{
			name:     "another provider's table is matched by exact case",
			provider: "openai", modelName: "GPT-4o",
		},
		{
			name:     "custom with a vendor prefix reads that vendor's table",
			provider: "custom", modelName: "anthropic/claude-sonnet-4-5",
			want: Entry{CatalogModelID: "anthropic/claude-sonnet-4-5", Pricing: &Pricing{
				Input: "3", Output: "15", CacheRead: ptr("0.3"), CacheWrite: ptr("3.75"),
			}, MaxInputTokens: 200000},
			wantOK: true,
		},
		{
			name:     "custom with a bare name found in one lab table takes it",
			provider: "custom", modelName: "gpt-4o",
			want:   Entry{CatalogModelID: "openai/gpt-4o", Pricing: &Pricing{Input: "2.5", Output: "10", CacheRead: ptr("1.25"), CacheWrite: ptr("2.5")}, MaxInputTokens: 100000},
			wantOK: true,
		},
		{
			name:     "custom with a bare name found in two lab tables matches nothing",
			provider: "custom", modelName: "shared-model",
		},
		{
			name:     "ollama strips its prefix before the lab search",
			provider: "ollama", modelName: "ollama/mistral-small",
			want:   Entry{CatalogModelID: "mistral/mistral-small", Pricing: &Pricing{Input: "0.1", Output: "0.3"}, MaxInputTokens: 128000},
			wantOK: true,
		},
		{
			name:     "typesafe takes the price every provider lists for the decision model, not a lab's model of that name, and no context window",
			provider: "typesafe", modelName: "jev-1.13.0",
			want:   Entry{CatalogModelID: "gateway-a/typesafe-ai/jev-1.13.0", Pricing: &Pricing{Input: "0.042", Output: "0"}},
			wantOK: true,
		},
		{
			name:     "a decision model providers price differently matches nothing",
			provider: "typesafe", modelName: "jev", decision: true,
		},
		{
			name:     "decision model listings that differ only in cache rates agree, and the suggestion carries no cache rates",
			provider: "typesafe", modelName: "typesafe/jev-1.13", decision: true,
			want:   Entry{CatalogModelID: "gateway-a/typesafe/jev-1.13", Pricing: &Pricing{Input: "0.042", Output: "0"}},
			wantOK: true,
		},
		{
			name:     "a decision model its provider's own table lacks is found among the decision models",
			provider: "google_ai_studio", modelName: "gemini-decision-1", decision: true,
			want:   Entry{CatalogModelID: "gateway-a/google/gemini-decision-1", Pricing: &Pricing{Input: "0.1", Output: "0"}},
			wantOK: true,
		},
		{
			name:     "a decision model its provider's own table lists takes that entry",
			provider: "openai", modelName: "gpt-4o", decision: true,
			want:   Entry{CatalogModelID: "openai/gpt-4o", Pricing: &Pricing{Input: "2.5", Output: "10", CacheRead: ptr("1.25"), CacheWrite: ptr("2.5")}, MaxInputTokens: 100000},
			wantOK: true,
		},
		{
			name:     "a decision model its provider's own table lists without a price takes the price other providers agree on",
			provider: "openai", modelName: "jev-limits", decision: true,
			want:   Entry{CatalogModelID: "gateway-a/vendor/jev-limits", Pricing: &Pricing{Input: "0.5", Output: "0"}},
			wantOK: true,
		},
		{
			name:     "a decision model named like a lab's chat model matches nothing",
			provider: "custom", modelName: "mistral-small", decision: true,
		},
		{
			name:     "a decision model listed without a price matches nothing",
			provider: "typesafe", modelName: "unpriced-decision", decision: true,
		},
		{
			name:     "a chat model is not looked up among the decision models",
			provider: "google_ai_studio", modelName: "gemini-decision-1",
		},
		{
			name:     "a name absent from the provider's table matches nothing",
			provider: "openai", modelName: "no-such-model",
		},
		{
			name:     "an empty name matches nothing",
			provider: "openai", modelName: "",
		},
		{
			name:     "a model with limits but no cost is unpriced",
			provider: "openai", modelName: "limits-only",
			want:   Entry{CatalogModelID: "openai/limits-only", MaxInputTokens: 32000},
			wantOK: true,
		},
		{
			name:     "a model with neither cost nor limits matches nothing",
			provider: "openai", modelName: "nothing-known",
		},
		{
			name:     "rates round to four decimal places",
			provider: "openai", modelName: "fine-rate",
			want:   Entry{CatalogModelID: "openai/fine-rate", Pricing: &Pricing{Input: "0.0088", Output: "0.0001"}},
			wantOK: true,
		},
		{
			name:     "a rate above what a price may be leaves the model unpriced",
			provider: "openai", modelName: "too-pricey",
			want:   Entry{CatalogModelID: "openai/too-pricey", MaxInputTokens: 8000},
			wantOK: true,
		},
		{
			name:     "a cost without an output rate leaves the model unpriced",
			provider: "openai", modelName: "input-only",
			want:   Entry{CatalogModelID: "openai/input-only", MaxInputTokens: 8000},
			wantOK: true,
		},
		{
			name:     "a cache write rate without a cache read rate is dropped",
			provider: "openai", modelName: "half-cache",
			want:   Entry{CatalogModelID: "openai/half-cache", Pricing: &Pricing{Input: "1", Output: "2"}},
			wantOK: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parsed.lookup(tc.provider, tc.modelName, tc.decision)
			if ok != tc.wantOK {
				t.Errorf("lookup(%q, %q, decision=%v) ok = %v, want %v", tc.provider, tc.modelName, tc.decision, ok, tc.wantOK)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("lookup(%q, %q, decision=%v) mismatch (-want +got):\n%s", tc.provider, tc.modelName, tc.decision, diff)
			}
		})
	}
}
