// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package modelcatalog

import (
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/pricing"
)

type Entry struct {
	CatalogModelID string
	DataAsOf       time.Time
	Pricing        *Pricing
	MaxInputTokens int
}

type Pricing struct {
	Input      string
	Output     string
	CacheRead  *string
	CacheWrite *string
}

type Table struct {
	SourceCommit string                   `json:"sourceCommit"`
	DataAsOf     time.Time                `json:"dataAsOf"`
	Providers    map[string]ProviderTable `json:"providers"`
}

type ProviderTable struct {
	Models map[string]Model `json:"models"`
}

type Model struct {
	Type  string `json:"type,omitempty"`
	Cost  *Cost  `json:"cost,omitempty"`
	Limit Limit  `json:"limit,omitzero"`
}

const decisionModelType = "decision"

type Cost struct {
	Input      *float64 `json:"input,omitempty"`
	Output     *float64 `json:"output,omitempty"`
	CacheRead  *float64 `json:"cache_read,omitempty"`
	CacheWrite *float64 `json:"cache_write,omitempty"`
}

type Limit struct {
	Context int `json:"context,omitempty"`
	Input   int `json:"input,omitempty"`
}

type catalog struct {
	dataAsOf       time.Time
	tables         map[string]map[string]Model
	decisionModels map[string][]Entry
}

func catalogOf(table Table) *catalog {
	tables := make(map[string]map[string]Model, len(table.Providers))
	for id, p := range table.Providers {
		tables[id] = p.Models
	}
	return &catalog{dataAsOf: table.DataAsOf, tables: tables, decisionModels: pricedDecisionModelsByBareName(tables)}
}

func pricedDecisionModelsByBareName(tables map[string]map[string]Model) map[string][]Entry {
	byName := map[string][]Entry{}
	for table, models := range tables {
		for id, m := range models {
			price := m.Cost.pricing()
			if m.Type != decisionModelType || price == nil {
				continue
			}
			name := bareName(id)
			byName[name] = append(byName[name], Entry{CatalogModelID: table + "/" + id, Pricing: &Pricing{Input: price.Input, Output: price.Output}})
		}
	}
	for _, listings := range byName {
		sort.Slice(listings, func(i, j int) bool { return listings[i].CatalogModelID < listings[j].CatalogModelID })
	}
	return byName
}

func bareName(id string) string {
	return id[strings.LastIndex(id, "/")+1:]
}

var providerTables = map[string]string{
	"openai":           "openai",
	"anthropic":        "anthropic",
	"google_ai_studio": "google",
	"vertex_ai":        "google-vertex",
	"bedrock":          "amazon-bedrock",
	"azure_openai":     "azure",
}

var vendorPrefixes = map[string]string{
	"openai/":    "openai",
	"anthropic/": "anthropic",
	"gemini/":    "google",
	"vertex_ai/": "google-vertex",
	"bedrock/":   "amazon-bedrock",
	"azure/":     "azure",
}

const ollamaPrefix = "ollama/"

var labTables = []string{
	"openai", "anthropic", "google", "xai", "mistral", "deepseek", "cohere",
	"moonshotai", "zai", "minimax", "meta", "perplexity", "alibaba", "ai21", "nvidia",
}

const decisionOnlyProvider = "typesafe"

const deploymentNamedTable = "azure"

func SuggestedFromTables() []string {
	seen := map[string]bool{}
	for _, table := range providerTables {
		seen[table] = true
	}
	for _, table := range labTables {
		seen[table] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func ProviderTables() []string {
	seen := map[string]bool{}
	for _, table := range providerTables {
		seen[table] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func (m Model) Decision() bool {
	return m.Type == decisionModelType
}

func (m Model) HasContextWindow() bool {
	return m.Limit.maxInputTokens() > 0
}

func (m Model) Priced() bool {
	return m.Cost.pricing() != nil
}

func (c *catalog) lookup(provider, modelName string, decisionModel bool) (Entry, bool) {
	name := strings.TrimSpace(modelName)
	if name == "" {
		return Entry{}, false
	}
	if decisionModel || provider == decisionOnlyProvider {
		return c.decisionEntry(provider, name)
	}
	if table, known := providerTables[provider]; known {
		return c.providerEntry(table, name)
	}
	name = strings.TrimPrefix(name, ollamaPrefix)
	for prefix, table := range vendorPrefixes {
		if bare, cut := strings.CutPrefix(name, prefix); cut {
			return c.entryOf(table, bare)
		}
	}
	return c.uniqueLabEntry(name)
}

func (c *catalog) decisionEntry(provider, name string) (Entry, bool) {
	if table, known := providerTables[provider]; known {
		if entry, ok := c.providerEntry(table, name); ok && entry.Pricing != nil {
			return entry, true
		}
	}
	listings := c.decisionModels[bareName(name)]
	if len(listings) == 0 {
		return Entry{}, false
	}
	for _, other := range listings[1:] {
		if listings[0].Pricing.Input != other.Pricing.Input || listings[0].Pricing.Output != other.Pricing.Output {
			return Entry{}, false
		}
	}
	return listings[0], true
}

func (c *catalog) providerEntry(table, name string) (Entry, bool) {
	if table != deploymentNamedTable {
		return c.entryOf(table, stripVendorPrefixOf(table, name))
	}
	return c.entryIgnoringCase(table, stripVendorPrefixOf(table, strings.ToLower(name)))
}

func (c *catalog) entryIgnoringCase(table, name string) (Entry, bool) {
	if entry, ok := c.entryOf(table, name); ok {
		return entry, true
	}
	var found Entry
	matches := 0
	for id := range c.tables[table] {
		if !strings.EqualFold(id, name) {
			continue
		}
		if entry, ok := c.entryOf(table, id); ok {
			found = entry
			matches++
		}
	}
	return found, matches == 1
}

func stripVendorPrefixOf(table, name string) string {
	for prefix, prefixTable := range vendorPrefixes {
		if prefixTable != table {
			continue
		}
		if bare, cut := strings.CutPrefix(name, prefix); cut {
			return bare
		}
	}
	return name
}

func (c *catalog) uniqueLabEntry(name string) (Entry, bool) {
	var found Entry
	matches := 0
	for _, table := range labTables {
		if entry, ok := c.entryOf(table, name); ok {
			found = entry
			matches++
		}
	}
	if matches != 1 {
		return Entry{}, false
	}
	return found, true
}

func (c *catalog) entryOf(table, id string) (Entry, bool) {
	m, ok := c.tables[table][id]
	if !ok {
		return Entry{}, false
	}
	entry := Entry{
		CatalogModelID: table + "/" + id,
		Pricing:        m.Cost.pricing(),
		MaxInputTokens: m.Limit.maxInputTokens(),
	}
	if entry.Pricing == nil && entry.MaxInputTokens == 0 {
		return Entry{}, false
	}
	return entry, true
}

func (l Limit) maxInputTokens() int {
	if l.Input > 0 {
		return l.Input
	}
	if l.Context > 0 {
		return l.Context
	}
	return 0
}

func (c *Cost) pricing() *Pricing {
	if c == nil || c.Input == nil || c.Output == nil {
		return nil
	}
	input, inputOK := rateOf(*c.Input)
	output, outputOK := rateOf(*c.Output)
	if !inputOK || !outputOK {
		return nil
	}
	p := &Pricing{Input: input, Output: output}
	if c.CacheRead == nil {
		return p
	}
	read, readOK := rateOf(*c.CacheRead)
	write, writeOK := c.cacheWriteRate(input)
	if readOK && writeOK {
		p.CacheRead, p.CacheWrite = &read, &write
	}
	return p
}

func (c *Cost) cacheWriteRate(input string) (string, bool) {
	if c.CacheWrite == nil {
		return input, true
	}
	return rateOf(*c.CacheWrite)
}

func rateOf(perMillion float64) (string, bool) {
	if math.IsNaN(perMillion) || math.IsInf(perMillion, 0) {
		return "", false
	}
	scale := math.Pow10(pricing.DecimalPlaces)
	rounded := math.Round(perMillion*scale) / scale
	amount, err := pricing.ParseAmount(strconv.FormatFloat(rounded, 'f', pricing.DecimalPlaces, 64))
	if err != nil {
		return "", false
	}
	return amount.String(), true
}
