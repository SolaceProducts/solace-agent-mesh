// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/toolinit"
)

const (
	usageUnpricedModel = "usage-canary-unpriced-model"
	usagePlatformAgent = "usage-canary-platform-agent"
	usageBookedAgent   = "usage-canary-booked-agent"
	usageCostPerCent   = 100_000_000
)

func usageSpend(t *testing.T, db *store.DB, model string, cost *spend.Cost, edit func(*store.SpendLedgerEntry)) {
	t.Helper()
	day := time.Now().UTC().Truncate(24 * time.Hour)
	entry := store.SpendLedgerEntry{
		ID: idgen.New(), CompletedTime: day.UnixMilli(), UserSub: new("spender@example.com"), Surface: "agent",
		AgentName: new("Researcher"), ModelName: new(model), TraceID: new(idgen.New()), UncachedInputTokens: 1, Cost: cost,
	}
	if edit != nil {
		edit(&entry)
	}
	if _, err := store.NewSpendLedgerRepo(db).Insert(t.Context(), []store.SpendLedgerEntry{entry}); err != nil {
		t.Fatalf("file a call: %v", err)
	}
	if err := store.NewSpendRollupRepo(db).RefreshDay(t.Context(), day.UnixMilli(), true); err != nil {
		t.Fatalf("roll up: %v", err)
	}
}

func centsCost(cents int64) *spend.Cost {
	return &spend.Cost{UncachedInput: cents * usageCostPerCent}
}

func bindActivityReporting(t *testing.T, h *TestHarness) {
	t.Helper()
	tools := h.agents[0].Tools()
	for _, name := range toolinit.LookupBuiltinGroup("activity_reporting", toolinit.Options{}) {
		built := toolinit.LookupBuiltinTool(name, nil, toolinit.Options{})
		if built == nil || tools.GetTool(name) != nil {
			continue
		}
		if err := tools.Register(built); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	if tools.GetTool("report_usage") == nil {
		t.Fatal("the activity_reporting toolset does not carry report_usage")
	}
}

func captureDefaultLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func toolResponses(h *TestHarness, toolName string) []string {
	requests := h.llmClient.Recorder().Requests()
	if len(requests) == 0 {
		return nil
	}
	var responses []string
	for _, msg := range requests[len(requests)-1].Messages {
		if msg.Role == "tool" && msg.ToolName == toolName {
			responses = append(responses, msg.Content)
		}
	}
	return responses
}

func formatCents(cents int64) string {
	whole := fmt.Sprintf("%d", cents/100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("$%s.%02d", whole, cents%100)
}

func TestReportUsage_AnAgentReadsThePlatformsCostOverTheBroker(t *testing.T) {
	defaultLogs := captureDefaultLogs(t)
	scenario, err := LoadScenario("testdata/usage_report_admin.yaml")
	if err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	h := New(t, scenario)
	t.Cleanup(h.Cleanup)
	if err = h.Setup(t.Context()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	db := h.platformCore.DB()
	platformAgent := idgen.New()
	if _, err = db.ExecContext(t.Context(), `INSERT INTO agents (id, name, type, is_ephemeral, created_by, updated_by, created_time, updated_time)
		VALUES (?, ?, 'standard', 0, 'test', 'test', 0, 0)`, platformAgent, usagePlatformAgent); err != nil {
		t.Fatalf("add a platform agent: %v", err)
	}
	usageSpend(t, db, "usage-priced-model", centsCost(1_234_511), func(e *store.SpendLedgerEntry) { e.AgentName = new(usageBookedAgent) })
	usageSpend(t, db, "usage-priced-model", centsCost(4_321), func(e *store.SpendLedgerEntry) { e.AgentName, e.AgentID = nil, new(platformAgent) })
	usageSpend(t, db, usageUnpricedModel, nil, nil)
	bindActivityReporting(t, h)

	collected, err := h.Run(t.Context())
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	h.AssertEvents(t, collected, scenario.ExpectedGatewayOutput)
	h.AssertLLMRequests(t)
	h.AssertLogsOmit(t)

	svc := &usage.Service{
		Usage:   store.NewSpendUsageRepo(db, rbac.UserListingHiddenIDs()),
		Budgets: usage.Budgets{Assignments: store.NewBudgetAssignmentsRepo(db), Budgets: store.NewBudgetsRepo(db), TopUps: store.NewBudgetTopUpsRepo(db)},
		Logger:  slog.New(slog.DiscardHandler),
		Now:     time.Now,
	}
	want, err := svc.Summary(t.Context(), usage.WindowRequest{Period: "this_month"})
	if err != nil {
		t.Fatalf("service summary: %v", err)
	}
	if want.Totals.Cost != 1_238_832*usageCostPerCent || want.Totals.UnpricedCalls != 1 {
		t.Fatalf("the service's summary = cost %d, %d unpriced calls; want the seeded $12,388.32 and 1", want.Totals.Cost, want.Totals.UnpricedCalls)
	}
	responses := toolResponses(h, "report_usage")
	if len(responses) != 5 {
		t.Fatalf("the model received %d report_usage responses, want 5", len(responses))
	}
	if line := "- **Cost:** " + formatCents(want.Totals.Cost/usageCostPerCent); !strings.Contains(responses[0], line) {
		t.Errorf("the summary the model received is missing the service's total %q:\n%s", line, responses[0])
	}
	for i, want := range [][]string{
		{"**Cost for this month**", "- **LLM calls:** 3 across", "1 out of 3 calls in the selected period used a model with no price set."},
		{"Cost of model `" + usageUnpricedModel + "`", "- **Cost:** no price set"},
		{"Cost of agent `" + usagePlatformAgent + "`", "- **Cost:** $43.21"},
		{"Cost of agent `" + usageBookedAgent + "`", "- **Cost:** $12,345.11"},
		{"**Cost by agent for this month**", "| `" + usageBookedAgent + "` | $12,345.11 |", "| `" + usagePlatformAgent + "` | $43.21 |", "| `Researcher` | no price set |"},
	} {
		for _, line := range want {
			if !strings.Contains(responses[i], line) {
				t.Errorf("report_usage response %d is missing %q:\n%s", i, line, responses[i])
			}
		}
		if strings.Contains(responses[i], "$0.00") {
			t.Errorf("report_usage response %d shows an unpriced call as $0:\n%s", i, responses[i])
		}
	}

	for _, marker := range []string{usageUnpricedModel, usagePlatformAgent, usageBookedAgent, "USAGE-CANARY-question", "12345.11", "12,345.11", "12388.32", "12,388.32"} {
		if strings.Contains(defaultLogs.String(), marker) {
			t.Errorf("a record logged through slog.Default carries %q", marker)
		}
	}
}
