// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"fmt"
	"strings"
	"time"
)

type usageTokensWire struct {
	UncachedInput int64 `json:"uncachedInput"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cacheRead"`
	CacheWrite    int64 `json:"cacheWrite"`
}

func (t usageTokensWire) total() int64 {
	return t.UncachedInput + t.Output + t.CacheRead + t.CacheWrite
}

type usageWindowWire struct {
	StartTime time.Time `json:"startTime"`
	EndTime   time.Time `json:"endTime"`
}

type usageFiguresWire struct {
	Cost          string          `json:"cost"`
	Tokens        usageTokensWire `json:"tokens"`
	Calls         int64           `json:"calls"`
	UnpricedCalls int64           `json:"unpricedCalls"`
	Activities    int64           `json:"activities"`
	ShareOfSpend  *float64        `json:"shareOfSpend"`
}

type usageBudgetWire struct {
	EffectiveAmount *string  `json:"effectiveAmount"`
	PeriodSpend     string   `json:"periodSpend"`
	UsagePercent    *float64 `json:"usagePercent"`
	Status          string   `json:"status"`
}

type usageComparisonWire struct {
	ChangePercent *float64 `json:"changePercent"`
}

type usageUserWire struct {
	Email *string `json:"email"`
}

type usageReportWire struct {
	Scope            string               `json:"scope"`
	DataAsOf         *time.Time           `json:"dataAsOf"`
	HistoryComplete  bool                 `json:"historyComplete"`
	Window           usageWindowWire      `json:"window"`
	ComparisonWindow *usageWindowWire     `json:"comparisonWindow"`
	Totals           usageFiguresWire     `json:"totals"`
	Comparison       *usageComparisonWire `json:"comparison"`
	MeshBudget       *usageBudgetWire     `json:"meshBudget"`
	Budget           *usageBudgetWire     `json:"budget"`
	ID               *string              `json:"id"`
	Name             *string              `json:"name"`
	BookedName       *string              `json:"bookedName"`
	User             *usageUserWire       `json:"user"`
}

type usageRowWire struct {
	ID         *string        `json:"id"`
	Name       *string        `json:"name"`
	BookedName *string        `json:"bookedName"`
	User       *usageUserWire `json:"user"`
	usageFiguresWire
}

type usageListWire struct {
	Data []usageRowWire `json:"data"`
	Meta struct {
		Pagination struct {
			Count int `json:"count"`
		} `json:"pagination"`
	} `json:"meta"`
}

func usageDayRange(start, end time.Time) string {
	switch {
	case start.Equal(end):
		return start.Format(usageLabelLayout)
	case start.Year() == end.Year():
		return start.Format("Jan 2") + " – " + end.Format(usageLabelLayout)
	}
	return start.Format(usageLabelLayout) + " – " + end.Format(usageLabelLayout)
}

func usageWindowRange(w usageWindowWire) string {
	return usageDayRange(w.StartTime.UTC(), w.EndTime.UTC().Add(-time.Nanosecond).Truncate(24*time.Hour))
}

func usageHeading(title string, q usageQuery, w usageWindowWire) string {
	if q.period == "" {
		return "**" + title + " for " + usageWindowRange(w) + "** (UTC)\n\n"
	}
	return "**" + title + " for " + q.windowPhrase() + "** (" + usageWindowRange(w) + ", UTC)\n\n"
}

func usageCost(f usageFiguresWire) string {
	if f.Calls > 0 && f.UnpricedCalls == f.Calls && isZeroUsageMoney(f.Cost) {
		return "no price set"
	}
	return formatUsageMoneyWithFloor(f.Cost, 2)
}

func usageTokensLine(t usageTokensWire) string {
	return fmt.Sprintf("%s (uncached input %s · output %s · cache read %s · cache write %s)",
		commaInt64(t.total()), commaInt64(t.UncachedInput), commaInt64(t.Output), commaInt64(t.CacheRead), commaInt64(t.CacheWrite))
}

func usageUnpricedLine(f usageFiguresWire) string {
	if f.UnpricedCalls <= 0 {
		return ""
	}
	calls, pronoun := "calls", "Their"
	if f.Calls == 1 {
		calls = "call"
	}
	if f.UnpricedCalls == 1 {
		pronoun = "Its"
	}
	return fmt.Sprintf("%s out of %s %s in the selected period used a model with no price set. %s cost is not included.\n\n",
		commaInt64(f.UnpricedCalls), commaInt64(f.Calls), calls, pronoun)
}

func usageFiguresLines(b *strings.Builder, f usageFiguresWire, comparison string) {
	if f.Calls == 0 {
		b.WriteString("- **Cost:** " + formatUsageMoneyWithFloor(f.Cost, 2) + " (no usage in this period)\n")
		return
	}
	b.WriteString("- **Cost:** " + usageCost(f) + comparison + "\n")
	b.WriteString("- **Tokens:** " + usageTokensLine(f.Tokens) + "\n")
	fmt.Fprintf(b, "- **LLM calls:** %s across %s\n", commaInt64(f.Calls), plural(f.Activities, "activity", "activities"))
}

func usageComparisonPhrase(r usageReportWire) string {
	if r.Comparison == nil || r.Comparison.ChangePercent == nil || r.ComparisonWindow == nil {
		return ""
	}
	change := *r.Comparison.ChangePercent
	since := " compared with " + usageWindowRange(*r.ComparisonWindow)
	switch {
	case change > 0:
		return ", up " + formatUsagePercent(change) + since
	case change < 0:
		return ", down " + formatUsagePercent(-change) + since
	}
	return ", unchanged" + since
}

func usageBudgetLine(label string, budget *usageBudgetWire) string {
	if budget == nil {
		return ""
	}
	spent := formatUsageMoneyWithFloor(budget.PeriodSpend, 2)
	if budget.EffectiveAmount == nil {
		return "- **" + label + ":** no limit, " + spent + " spent this budget period\n"
	}
	used := ""
	if budget.UsagePercent != nil {
		used = formatUsagePercent(*budget.UsagePercent) + ", "
	}
	return fmt.Sprintf("- **%s:** %s this budget period, %s spent (%s%s)\n",
		label, formatBudgetMoney(*budget.EffectiveAmount), spent, used, budget.Status)
}

func usageFooter(b *strings.Builder, r usageReportWire) {
	if !r.HistoryComplete {
		b.WriteString("_Usage history is still being built; figures for days before the last two may read low._\n\n")
	}
	b.WriteString("_Costs use the prices set on each model.")
	if r.DataAsOf != nil {
		b.WriteString(" Figures as of " + r.DataAsOf.UTC().Format(usageAsOfLayout) + ".")
	}
	b.WriteString("_\n")
}

type usageReport struct {
	body     string
	nextStep string
}

func (r usageReport) withNextStep() string {
	if r.nextStep == "" {
		return r.body
	}
	return r.body + "\n" + r.nextStep + "\n"
}

func renderUsageSummary(q usageQuery, sum usageReportWire) usageReport {
	var b strings.Builder
	b.WriteString(usageHeading("Cost", q, sum.Window))
	usageFiguresLines(&b, sum.Totals, usageTrendPhrase(sum))
	b.WriteString(usageBudgetLine("Mesh budget", sum.MeshBudget))
	b.WriteString("\n" + usageUnpricedLine(sum.Totals))
	usageFooter(&b, sum)
	report := usageReport{body: b.String()}
	if hasPricedUsage(sum.Totals) {
		report.nextStep = "Want the cost by agent?"
	}
	return report
}

func renderUsageSelf(q usageQuery, own usageReportWire, preface string) string {
	var b strings.Builder
	if preface != "" {
		b.WriteString(preface + " Here is your own usage instead.\n\n")
	}
	b.WriteString(usageHeading("Your own usage", q, own.Window))
	usageFiguresLines(&b, own.Totals, "")
	b.WriteString(usageBudgetLine("Your budget", own.Budget))
	b.WriteString("\n" + usageUnpricedLine(own.Totals))
	usageFooter(&b, own)
	return b.String()
}

func renderUsageSubject(q usageQuery, r usageReportWire) usageReport {
	var b strings.Builder
	singular := usageKinds[q.subject.kind].singular
	b.WriteString(usageHeading("Cost of "+singular+" `"+codeSafe(usageSubjectName(r, q.subject.ref))+"`", q, r.Window))
	usageFiguresLines(&b, r.Totals, "")
	b.WriteString(usageBudgetLine("Budget", r.Budget))
	b.WriteString("\n" + usageUnpricedLine(r.Totals))
	usageFooter(&b, r)
	return usageReport{body: b.String()}
}

func usageSubjectName(r usageReportWire, fallback string) string {
	for _, name := range []*string{r.Name, r.BookedName} {
		if name != nil && *name != "" {
			return *name
		}
	}
	if r.User != nil && r.User.Email != nil && *r.User.Email != "" {
		return *r.User.Email
	}
	return fallback
}

func usageRowName(row usageRowWire) string {
	for _, name := range []*string{row.Name, row.BookedName} {
		if name != nil && *name != "" {
			return *name
		}
	}
	if row.User != nil && row.User.Email != nil && *row.User.Email != "" {
		return *row.User.Email
	}
	return "(unnamed)"
}

func usageRowCost(f usageFiguresWire) string {
	cost := usageCost(f)
	if f.UnpricedCalls > 0 && cost != "no price set" {
		cost += fmt.Sprintf(" (%s of %s calls unpriced)", commaInt64(f.UnpricedCalls), commaInt64(f.Calls))
	}
	return cost
}

func usageShare(f usageFiguresWire) string {
	if f.ShareOfSpend == nil || isZeroUsageMoney(f.Cost) {
		return "—"
	}
	return formatUsagePercent(*f.ShareOfSpend)
}

func renderUsageBreakdown(q usageQuery, sum usageReportWire, list usageListWire) usageReport {
	var b strings.Builder
	singular := usageKinds[q.breakdown].singular
	b.WriteString(usageHeading("Cost by "+singular, q, sum.Window))
	total := sum.Totals
	if total.Calls == 0 {
		b.WriteString("No usage in this period.\n\n")
		usageFooter(&b, sum)
		return usageReport{body: b.String()}
	}
	top, hasTop := usageCostliest(list)
	if hasTop {
		b.WriteString(usageLeadLine(q.breakdown, top, list.Meta.Pagination.Count))
	}
	fmt.Fprintf(&b, "Total: **%s**%s · %s tokens · %s LLM calls\n\n",
		usageCost(total), usageTrendPhrase(sum), commaInt64(total.Tokens.total()), commaInt64(total.Calls))
	if len(list.Data) > 0 {
		b.WriteString("| " + strings.ToUpper(singular[:1]) + singular[1:] + " | Cost | Share | Tokens | Calls |\n")
		b.WriteString("|---|---|---|---|---|\n")
		for _, row := range list.Data {
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s |\n",
				mdSafe(usageRowName(row)), usageRowCost(row.usageFiguresWire), usageShare(row.usageFiguresWire),
				commaInt64(row.Tokens.total()), commaInt64(row.Calls))
		}
		b.WriteString("\n")
	}
	b.WriteString(usageUnpricedLine(total))
	b.WriteString(usageShownLine(q.breakdown, len(list.Data), list.Meta.Pagination.Count) + "\n\n")
	usageFooter(&b, sum)
	report := usageReport{body: b.String()}
	if name, ok := usageNameToOffer(q.breakdown, top, hasTop); ok {
		report.nextStep = "Want `" + codeSafe(name) + "`'s own report?"
	}
	return report
}

func usageNameToOffer(kind string, top usageRowWire, hasTop bool) (string, bool) {
	if !hasTop || !usageKinds[kind].byName {
		return "", false
	}
	for _, name := range []*string{top.Name, top.BookedName} {
		if name != nil && *name != "" {
			return *name, true
		}
	}
	return "", false
}

func usageCostliest(list usageListWire) (usageRowWire, bool) {
	if len(list.Data) == 0 {
		return usageRowWire{}, false
	}
	top := list.Data[0]
	if top.UnpricedCalls == top.Calls || isZeroUsageMoney(top.Cost) {
		return usageRowWire{}, false
	}
	return top, true
}

func usageLeadLine(kind string, top usageRowWire, count int) string {
	name := "`" + codeSafe(usageRowName(top)) + "`"
	cost := "**" + usageCost(top.usageFiguresWire) + "**"
	if count == 1 {
		return fmt.Sprintf("%s is the only %s with usage: %s.\n\n", name, usageKinds[kind].singular, cost)
	}
	if share := usageShare(top.usageFiguresWire); share != "—" {
		return fmt.Sprintf("%s cost the most: %s, %s of the total.\n\n", name, cost, share)
	}
	return fmt.Sprintf("%s cost the most: %s.\n\n", name, cost)
}

func usageTrendPhrase(r usageReportWire) string {
	if phrase := usageComparisonPhrase(r); phrase != "" {
		return phrase
	}
	return ", with no earlier period to compare with"
}

func hasPricedUsage(f usageFiguresWire) bool {
	return f.Calls > f.UnpricedCalls
}

func usageShownLine(kind string, shown, count int) string {
	noun := kind
	if count == 1 {
		noun = usageKinds[kind].singular
	}
	if shown >= count {
		return fmt.Sprintf("Showing all %d %s, highest cost first.", count, noun)
	}
	return fmt.Sprintf("Showing the top %d of %d %s by cost.", shown, count, noun)
}

func renderUsageCandidates(q usageQuery, rows []usageRowWire, count int) string {
	s := q.subject
	var b strings.Builder
	fmt.Fprintf(&b, "Several %s match `%s`. Which one did you mean?\n\n", s.kind, codeSafe(s.ref))
	for _, row := range rows {
		b.WriteString("- `" + codeSafe(usageRowName(row)) + "`")
		if row.ID != nil {
			b.WriteString(" (id `" + *row.ID + "`)")
		}
		b.WriteString("\n")
	}
	if count > len(rows) {
		fmt.Fprintf(&b, "\n%d more match; use a longer name or the id.\n", count-len(rows))
	}
	return b.String()
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return commaInt64(n) + " " + many
}
