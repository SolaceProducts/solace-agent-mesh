// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tablegen

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/modelcatalog"
)

const (
	sourceCommit = "0123456789abcdef0123456789abcdef01234567"
	olderCommit  = "fedcba9876543210fedcba9876543210fedcba98"

	azureTableUnusable  = "provider table \"azure\" has no priced model\nprovider table \"azure\" has no model with a context window"
	openaiTableUnusable = "provider table \"openai\" has no priced model\nprovider table \"openai\" has no model with a context window"
)

var (
	collectedAt = time.Date(2026, time.November, 20, 8, 30, 0, 0, time.UTC)
	checkedAt   = time.Date(2026, time.November, 21, 8, 30, 0, 0, time.UTC)
)

func rate(perMillion float64) *float64 { return &perMillion }

func priced(input, output float64) modelcatalog.Model {
	return modelcatalog.Model{Cost: &modelcatalog.Cost{Input: rate(input), Output: rate(output)}, Limit: modelcatalog.Limit{Context: 1000}}
}

func tableWith(overrides map[string]modelcatalog.ProviderTable) modelcatalog.Table {
	providers := map[string]modelcatalog.ProviderTable{}
	for _, id := range []string{"openai", "anthropic", "google", "google-vertex", "amazon-bedrock", "azure"} {
		providers[id] = modelcatalog.ProviderTable{Models: map[string]modelcatalog.Model{"model-a": priced(1, 2)}}
	}
	for id, provider := range overrides {
		providers[id] = provider
	}
	return modelcatalog.Table{SourceCommit: sourceCommit, DataAsOf: collectedAt, Providers: providers}
}

func TestReduceKeepsPricesLimitsAndTypeOfTheModelsSuggestionsRead(t *testing.T) {
	const upstream = `{
  "openai": {"id": "openai", "name": "OpenAI", "env": ["OPENAI_API_KEY"], "models": {
    "gpt-4o": {"id": "gpt-4o", "name": "GPT-4o", "attachment": true,
      "cost": {"input": 2.5, "output": 10, "cache_read": 1.25, "reasoning": 4},
      "limit": {"context": 128000, "input": 100000, "output": 16384}},
    "jev": {"type": "decision", "cost": {"input": 0.042, "output": 0}, "limit": {"context": 32000, "output": 100}},
    "unpriced": {"name": "Unpriced"}
  }},
  "some-gateway": {"id": "some-gateway", "models": {
    "openai/gpt-4o": {"cost": {"input": 3, "output": 12}, "limit": {"context": 128000}},
    "vendor/jev": {"type": "decision", "cost": {"input": 0.05, "output": 0}}
  }},
  "chat-only-gateway": {"id": "chat-only-gateway", "models": {
    "openai/gpt-4o": {"cost": {"input": 3, "output": 12}}
  }},
  "alias-only": {"id": "alias-only", "models": {}}
}`
	got, err := Reduce([]byte(upstream), sourceCommit, time.Date(2026, time.November, 20, 0, 30, 0, 999, time.FixedZone("PST", -8*60*60)))
	if err != nil {
		t.Fatalf("Reduce(upstream) error: %v", err)
	}
	want := modelcatalog.Table{
		SourceCommit: sourceCommit,
		DataAsOf:     collectedAt,
		Providers: map[string]modelcatalog.ProviderTable{"openai": {Models: map[string]modelcatalog.Model{
			"gpt-4o":   {Cost: &modelcatalog.Cost{Input: rate(2.5), Output: rate(10), CacheRead: rate(1.25)}, Limit: modelcatalog.Limit{Context: 128000, Input: 100000}},
			"jev":      {Type: "decision", Cost: &modelcatalog.Cost{Input: rate(0.042), Output: rate(0)}, Limit: modelcatalog.Limit{Context: 32000}},
			"unpriced": {},
		}}, "some-gateway": {Models: map[string]modelcatalog.Model{
			"vendor/jev": {Type: "decision", Cost: &modelcatalog.Cost{Input: rate(0.05), Output: rate(0)}},
		}}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Reduce(upstream) mismatch (-want +got):\n%s", diff)
	}
}

func TestCheckRefusesATableThatWouldDropSuggestions(t *testing.T) {
	tenModels := map[string]modelcatalog.Model{}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		tenModels[id] = priced(1, 2)
	}
	noCommit := tableWith(nil)
	noCommit.SourceCommit = ""
	noDate := tableWith(nil)
	noDate.DataAsOf = time.Time{}
	datedWithinClockSkew := tableWith(nil)
	datedWithinClockSkew.DataAsOf = checkedAt.Add(24 * time.Hour)
	datedInTheFuture := tableWith(nil)
	datedInTheFuture.DataAsOf = checkedAt.Add(24*time.Hour + time.Second)
	fourOpenAIModels := map[string]modelcatalog.Model{"a": priced(1, 2), "b": priced(1, 2), "c": priced(1, 2), "d": priced(1, 2)}
	tests := []struct {
		name     string
		previous modelcatalog.Table
		next     modelcatalog.Table
		want     string
	}{
		{name: "the first table, with every provider table priced, is accepted", next: tableWith(nil)},
		{
			name:     "a table that kept seven in ten of the previous models is accepted",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: tenModels}, "more": {Models: map[string]modelcatalog.Model{"k": priced(1, 2), "l": priced(1, 2), "m": priced(1, 2), "n": priced(1, 2)}}}),
			next:     tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: map[string]modelcatalog.Model{"a": priced(1, 2), "b": priced(1, 2), "c": priced(1, 2), "d": priced(1, 2), "e": priced(1, 2), "f": priced(1, 2), "g": priced(1, 2), "h": priced(1, 2)}}}),
		},
		{
			name:     "a table that kept fewer than seven in ten of the previous models is refused",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: tenModels}, "more": {Models: map[string]modelcatalog.Model{"k": priced(1, 2), "l": priced(1, 2), "m": priced(1, 2), "n": priced(1, 2)}}}),
			next:     tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: map[string]modelcatalog.Model{"a": priced(1, 2), "b": priced(1, 2), "c": priced(1, 2), "d": priced(1, 2), "e": priced(1, 2), "f": priced(1, 2), "g": priced(1, 2)}}}),
			want:     "the table shrank from 20 models to 13",
		},
		{
			name: "a provider table that suggestions read and that is gone is refused",
			next: tableWith(map[string]modelcatalog.ProviderTable{"azure": {}}),
			want: azureTableUnusable,
		},
		{
			name: "a provider table that suggestions read with no context window left is refused",
			next: tableWith(map[string]modelcatalog.ProviderTable{"google": {Models: map[string]modelcatalog.Model{"prices-only": {Cost: &modelcatalog.Cost{Input: rate(1), Output: rate(2)}}}}}),
			want: `provider table "google" has no model with a context window`,
		},
		{
			name:     "a lab table that the previous table had may go",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"mistral": {Models: map[string]modelcatalog.Model{"mistral-small": priced(1, 2)}}}),
			next:     tableWith(nil),
		},
		{
			name:     "a table outside the ones suggestions read may go",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"some-gateway": {Models: map[string]modelcatalog.Model{"vendor/jev": priced(1, 2)}}}),
			next:     tableWith(nil),
		},
		{
			name: "a provider table that suggestions read with no price left is refused",
			next: tableWith(map[string]modelcatalog.ProviderTable{"google": {Models: map[string]modelcatalog.Model{"limits-only": {Limit: modelcatalog.Limit{Context: 8000}}}}}),
			want: `provider table "google" has no priced model`,
		},
		{
			name: "a negative price is refused",
			next: tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: map[string]modelcatalog.Model{"bad": priced(1, -2)}}}),
			want: "model extra/bad has a negative price or limit",
		},
		{
			name: "a negative limit is refused",
			next: tableWith(map[string]modelcatalog.ProviderTable{"extra": {Models: map[string]modelcatalog.Model{"bad": {Limit: modelcatalog.Limit{Input: -1}}}}}),
			want: "model extra/bad has a negative price or limit",
		},
		{name: "a table without its source commit is refused", next: noCommit, want: "the table names no source commit"},
		{name: "a table without its date is refused", next: noDate, want: "the table carries no date"},
		{name: "a table dated a day after the check is accepted", next: datedWithinClockSkew},
		{name: "a table dated more than a day after the check is refused", next: datedInTheFuture, want: "the table's date 2026-11-22 is in the future"},
		{
			name:     "a provider table that kept half of its model ids is accepted",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"openai": {Models: fourOpenAIModels}}),
			next:     tableWith(map[string]modelcatalog.ProviderTable{"openai": {Models: map[string]modelcatalog.Model{"a": priced(1, 2), "b": priced(1, 2), "renamed-c": priced(1, 2), "renamed-d": priced(1, 2)}}}),
		},
		{
			name:     "a provider table whose model ids were mostly renamed is refused",
			previous: tableWith(map[string]modelcatalog.ProviderTable{"openai": {Models: fourOpenAIModels}}),
			next:     tableWith(map[string]modelcatalog.ProviderTable{"openai": {Models: map[string]modelcatalog.Model{"a": priced(1, 2), "renamed-b": priced(1, 2), "renamed-c": priced(1, 2), "renamed-d": priced(1, 2)}}}),
			want:     `provider table "openai" kept 1 of its 4 model ids`,
		},
		{
			name:     "a provider table whose model ids were all renamed is refused",
			previous: tableWith(nil),
			next:     tableWith(map[string]modelcatalog.ProviderTable{"azure": {Models: map[string]modelcatalog.Model{"renamed-a": priced(1, 2)}}}),
			want:     `provider table "azure" kept 0 of its 1 model ids`,
		},
		{
			name: "every problem is reported at once",
			next: tableWith(map[string]modelcatalog.ProviderTable{"azure": {}, "openai": {}}),
			want: azureTableUnusable + "\n" + openaiTableUnusable,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if err := Check(tc.previous, tc.next, checkedAt); err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("Check() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBundledTablePassesTheChecksARefreshRuns(t *testing.T) {
	bundled, err := modelcatalog.BundledTable()
	if err != nil {
		t.Fatalf("BundledTable() error: %v", err)
	}
	if err := Check(bundled, bundled, time.Now()); err != nil {
		t.Errorf("Check(bundled table) = %v, want nil", err)
	}
}

func TestSummaryListsWhatChangedInTheTablesSuggestionsRead(t *testing.T) {
	previous := modelcatalog.Table{SourceCommit: olderCommit, DataAsOf: time.Date(2026, time.November, 13, 9, 0, 0, 0, time.UTC), Providers: map[string]modelcatalog.ProviderTable{
		"openai": {Models: map[string]modelcatalog.Model{
			"kept":     priced(1, 2),
			"repriced": {Cost: &modelcatalog.Cost{Input: rate(2.5), Output: rate(10), CacheRead: rate(1.25)}},
			"retired":  priced(3, 4),
			"odd`id|x": priced(1, 2),
		}},
		"some-gateway": {Models: map[string]modelcatalog.Model{"repriced-elsewhere": priced(1, 2)}},
	}}
	next := modelcatalog.Table{SourceCommit: sourceCommit, DataAsOf: collectedAt, Providers: map[string]modelcatalog.ProviderTable{
		"openai": {Models: map[string]modelcatalog.Model{
			"kept":     priced(1, 2),
			"repriced": {Cost: &modelcatalog.Cost{Input: rate(2), Output: rate(8), CacheRead: rate(1), CacheWrite: rate(2.5)}},
			"launched": priced(5, 6),
			"odd`id|x": priced(1, 3),
		}},
		"some-gateway": {Models: map[string]modelcatalog.Model{"repriced-elsewhere": priced(7, 8)}},
	}}
	const want = "### Model catalog table\n\n" +
		"| | Previous | New |\n|---|---|---|\n" +
		"| Source commit | `fedcba9876` | `0123456789` |\n" +
		"| Data as of | 2026-11-13 | 2026-11-20 |\n" +
		"| Providers | 2 | 2 |\n" +
		"| Models | 5 | 5 |\n\n" +
		"In the provider tables that suggestions read: 1 models added, 1 removed, 2 with changed prices.\n" +
		"\n| Model | Previous (input / output / cache read / cache write) | New |\n|---|---|---|\n" +
		"| `openai/odd'id/x` | 1 / 2 / - / - | 1 / 3 / - / - |\n" +
		"| `openai/repriced` | 2.5 / 10 / 1.25 / - | 2 / 8 / 1 / 2.5 |\n"
	if diff := cmp.Diff(want, Summary(previous, next)); diff != "" {
		t.Errorf("Summary(previous, next) mismatch (-want +got):\n%s", diff)
	}
}

func TestSummaryOfTheFirstTableHasNoPreviousColumnValues(t *testing.T) {
	next := modelcatalog.Table{SourceCommit: sourceCommit, DataAsOf: collectedAt, Providers: map[string]modelcatalog.ProviderTable{
		"anthropic": {Models: map[string]modelcatalog.Model{"launched": priced(5, 6)}},
	}}
	const want = "### Model catalog table\n\n" +
		"| | Previous | New |\n|---|---|---|\n" +
		"| Source commit | `none` | `0123456789` |\n" +
		"| Data as of | none | 2026-11-20 |\n" +
		"| Providers | 0 | 1 |\n" +
		"| Models | 0 | 1 |\n\n" +
		"In the provider tables that suggestions read: 1 models added, 0 removed, 0 with changed prices.\n"
	if diff := cmp.Diff(want, Summary(modelcatalog.Table{}, next)); diff != "" {
		t.Errorf("Summary(no table, next) mismatch (-want +got):\n%s", diff)
	}
}
