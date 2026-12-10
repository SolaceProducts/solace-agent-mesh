// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tablegen

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/modelcatalog"
)

const (
	smallestShareOfPreviousModels = 0.7
	smallestShareOfProviderIDs    = 0.5
	clockSkewAllowed              = 24 * time.Hour
	mostPriceChangesListed        = 60
)

func Reduce(upstreamCatalog []byte, sourceCommit string, dataAsOf time.Time) (modelcatalog.Table, error) {
	var providers map[string]modelcatalog.ProviderTable
	if err := json.Unmarshal(upstreamCatalog, &providers); err != nil {
		return modelcatalog.Table{}, fmt.Errorf("decode upstream catalog: %w", err)
	}
	suggestedFrom := modelcatalog.SuggestedFromTables()
	for id, provider := range providers {
		if !slices.Contains(suggestedFrom, id) {
			maps.DeleteFunc(provider.Models, func(_ string, model modelcatalog.Model) bool { return !model.Decision() })
		}
		if len(provider.Models) == 0 {
			delete(providers, id)
		}
	}
	return modelcatalog.Table{SourceCommit: sourceCommit, DataAsOf: dataAsOf.UTC().Truncate(time.Second), Providers: providers}, nil
}

func Check(previous, next modelcatalog.Table, now time.Time) error {
	var problems []error
	if next.SourceCommit == "" {
		problems = append(problems, errors.New("the table names no source commit"))
	}
	if next.DataAsOf.IsZero() {
		problems = append(problems, errors.New("the table carries no date"))
	}
	if next.DataAsOf.After(now.Add(clockSkewAllowed)) {
		problems = append(problems, fmt.Errorf("the table's date %s is in the future", dateOf(next.DataAsOf)))
	}
	for _, id := range modelcatalog.ProviderTables() {
		if !hasModel(next.Providers[id], modelcatalog.Model.Priced) {
			problems = append(problems, fmt.Errorf("provider table %q has no priced model", id))
		}
		if !hasModel(next.Providers[id], modelcatalog.Model.HasContextWindow) {
			problems = append(problems, fmt.Errorf("provider table %q has no model with a context window", id))
		}
	}
	for _, id := range modelcatalog.ProviderTables() {
		before := previous.Providers[id].Models
		kept := modelIDsKept(before, next.Providers[id].Models)
		if float64(kept) < smallestShareOfProviderIDs*float64(len(before)) {
			problems = append(problems, fmt.Errorf("provider table %q kept %d of its %d model ids", id, kept, len(before)))
		}
	}
	problems = append(problems, valueProblems(next)...)
	before, after := modelCount(previous), modelCount(next)
	if float64(after) < smallestShareOfPreviousModels*float64(before) {
		problems = append(problems, fmt.Errorf("the table shrank from %d models to %d", before, after))
	}
	return errors.Join(problems...)
}

func modelIDsKept(before, after map[string]modelcatalog.Model) int {
	kept := 0
	for id := range before {
		if _, still := after[id]; still {
			kept++
		}
	}
	return kept
}

func hasModel(provider modelcatalog.ProviderTable, matches func(modelcatalog.Model) bool) bool {
	for _, model := range provider.Models {
		if matches(model) {
			return true
		}
	}
	return false
}

func valueProblems(table modelcatalog.Table) []error {
	var problems []error
	for _, providerID := range slices.Sorted(maps.Keys(table.Providers)) {
		models := table.Providers[providerID].Models
		for _, modelID := range slices.Sorted(maps.Keys(models)) {
			model := models[modelID]
			if model.Limit.Context < 0 || model.Limit.Input < 0 || hasNegativeRate(model.Cost) {
				problems = append(problems, fmt.Errorf("model %s/%s has a negative price or limit", providerID, modelID))
			}
		}
	}
	return problems
}

func hasNegativeRate(cost *modelcatalog.Cost) bool {
	if cost == nil {
		return false
	}
	for _, rate := range []*float64{cost.Input, cost.Output, cost.CacheRead, cost.CacheWrite} {
		if rate != nil && *rate < 0 {
			return true
		}
	}
	return false
}

func modelCount(table modelcatalog.Table) int {
	count := 0
	for _, provider := range table.Providers {
		count += len(provider.Models)
	}
	return count
}

type priceChange struct {
	model  string
	before string
	after  string
}

func Summary(previous, next modelcatalog.Table) string {
	var added, removed []string
	var changed []priceChange
	for _, providerID := range modelcatalog.SuggestedFromTables() {
		before, after := previous.Providers[providerID].Models, next.Providers[providerID].Models
		for modelID, model := range after {
			name := summaryCell(providerID + "/" + modelID)
			old, existed := before[modelID]
			switch {
			case !existed:
				added = append(added, name)
			case rates(old.Cost) != rates(model.Cost):
				changed = append(changed, priceChange{model: name, before: rates(old.Cost), after: rates(model.Cost)})
			}
		}
		for modelID := range before {
			if _, kept := after[modelID]; !kept {
				removed = append(removed, summaryCell(providerID+"/"+modelID))
			}
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Slice(changed, func(i, j int) bool { return changed[i].model < changed[j].model })

	var out strings.Builder
	fmt.Fprintf(&out, "### Model catalog table\n\n")
	fmt.Fprintf(&out, "| | Previous | New |\n|---|---|---|\n")
	fmt.Fprintf(&out, "| Source commit | `%s` | `%s` |\n", shortCommit(previous.SourceCommit), shortCommit(next.SourceCommit))
	fmt.Fprintf(&out, "| Data as of | %s | %s |\n", dateOf(previous.DataAsOf), dateOf(next.DataAsOf))
	fmt.Fprintf(&out, "| Providers | %d | %d |\n", len(previous.Providers), len(next.Providers))
	fmt.Fprintf(&out, "| Models | %d | %d |\n\n", modelCount(previous), modelCount(next))
	fmt.Fprintf(&out, "In the provider tables that suggestions read: %d models added, %d removed, %d with changed prices.\n", len(added), len(removed), len(changed))
	if len(changed) > 0 {
		fmt.Fprintf(&out, "\n| Model | Previous (input / output / cache read / cache write) | New |\n|---|---|---|\n")
		for _, change := range changed[:min(len(changed), mostPriceChangesListed)] {
			fmt.Fprintf(&out, "| `%s` | %s | %s |\n", change.model, change.before, change.after)
		}
		if len(changed) > mostPriceChangesListed {
			fmt.Fprintf(&out, "\n%d more price changes are not listed.\n", len(changed)-mostPriceChangesListed)
		}
	}
	return out.String()
}

func rates(cost *modelcatalog.Cost) string {
	if cost == nil {
		return "none"
	}
	parts := make([]string, 0, 4)
	for _, rate := range []*float64{cost.Input, cost.Output, cost.CacheRead, cost.CacheWrite} {
		if rate == nil {
			parts = append(parts, "-")
			continue
		}
		parts = append(parts, fmt.Sprintf("%g", *rate))
	}
	return strings.Join(parts, " / ")
}

var summaryCellBreakers = strings.NewReplacer("`", "'", "|", "/", "\n", " ", "\r", " ")

func summaryCell(upstreamText string) string {
	return summaryCellBreakers.Replace(upstreamText)
}

func shortCommit(commit string) string {
	if commit == "" {
		return "none"
	}
	return commit[:min(len(commit), 10)]
}

func dateOf(t time.Time) string {
	if t.IsZero() {
		return "none"
	}
	return t.UTC().Format(time.DateOnly)
}
