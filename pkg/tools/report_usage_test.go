// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

var usageTestNow = time.Date(2026, time.November, 10, 14, 5, 0, 0, time.UTC)

const usageTestAgentID = "01a1c731-7d6e-7505-9a2f-3535c23774ad"

const usageTestFooter = "_Costs use the prices set on each model. Figures as of Nov 10, 2026 14:05 UTC._\n"

type usageCall struct {
	app, method, path string
	body              map[string]any
}

type cannedUsageQuerier struct {
	replies  map[string]string
	sequence map[string][]string
	errs     map[string]error
	calls    []usageCall
}

func (q *cannedUsageQuerier) Custom(_ context.Context, app, method, path string, body json.RawMessage) (json.RawMessage, error) {
	call := usageCall{app: app, method: method, path: path}
	if err := json.Unmarshal(body, &call.body); err != nil {
		return nil, err
	}
	q.calls = append(q.calls, call)
	if err := q.errs[path]; err != nil {
		return nil, err
	}
	if next := q.sequence[path]; len(next) > 0 {
		q.sequence[path] = next[1:]
		return json.RawMessage(next[0]), nil
	}
	reply, ok := q.replies[path]
	if !ok {
		return nil, &control.ClientError{Code: control.ErrNotFound, Message: usageErrNotFound + ": resource not found"}
	}
	return json.RawMessage(reply), nil
}

func (q *cannedUsageQuerier) paths() []string {
	paths := make([]string, len(q.calls))
	for i, c := range q.calls {
		paths[i] = c.path
	}
	return paths
}

func runReportUsage(t *testing.T, q tool.ControlQuerier, args map[string]any) *tool.Result {
	t.Helper()
	got, _ := runReportUsageIn(t, q, args)
	return got
}

func runReportUsageIn(t *testing.T, q tool.ControlQuerier, args map[string]any) (*tool.Result, *artifact.ScopedService) {
	t.Helper()
	rt := NewReportUsageTool()
	rt.now = func() time.Time { return usageTestNow }
	svc := &artifact.ScopedService{Inner: memory.New(), Scope: "namespace", Namespace: "ns"}
	toolCtx := &tool.Context{ControlQuerier: q, ArtifactService: svc, AgentName: "a", UserID: "u", SessionID: "s"}
	got, err := rt.Execute(t.Context(), args, toolCtx)
	if err != nil {
		t.Fatalf("Execute(%v): %v", args, err)
	}
	return got, svc
}

func usageReportOf(t *testing.T, got *tool.Result) string {
	t.Helper()
	if got.Status != tool.StatusSuccess {
		t.Fatalf("status %s: %s", got.Status, got.Message)
	}
	for _, obj := range got.DataObjects {
		if strings.HasSuffix(obj.Name, "_digest.json") {
			var digest struct{ Report string }
			if err := json.Unmarshal(obj.Content, &digest); err != nil {
				t.Fatalf("decode digest %s: %v", obj.Content, err)
			}
			return digest.Report
		}
	}
	t.Fatalf("data objects = %+v, want a digest", got.DataObjects)
	return ""
}

func usageDataObject(t *testing.T, got *tool.Result, name string) tool.DataObject {
	t.Helper()
	for _, obj := range got.DataObjects {
		if obj.Name == name {
			return obj
		}
	}
	t.Fatalf("data objects = %+v, want %s", got.DataObjects, name)
	return tool.DataObject{}
}

const usageTestTenantSummary = `{
	"scope":"tenant","dataAsOf":"2026-11-10T14:05:00.000Z","historyComplete":true,
	"window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},
	"comparisonWindow":{"startTime":"2026-10-27T00:00:00.000Z","endTime":"2026-11-03T00:00:00.000Z"},
	"currency":"USD",
	"totals":{"cost":"1240.5800000000","tokens":{"uncachedInput":30102000,"output":6000000,"cacheRead":12000000,"cacheWrite":108334},"calls":12480,"unpricedCalls":3,"activities":3102},
	"comparison":{"cost":"1103.6000000000","changePercent":12.41},
	"meshBudget":{"effectiveAmount":"5000.0000000000","periodSpend":"3115.2500000000","usagePercent":62.305,"status":"ok"}
}`

const usageTestSelfSummary = `{
	"scope":"self","dataAsOf":"2026-11-10T14:05:00.000Z","historyComplete":true,
	"window":{"startTime":"2026-11-01T00:00:00.000Z","endTime":"2026-11-11T00:00:00.000Z"},
	"currency":"USD",
	"totals":{"cost":"42.1700000000","tokens":{"uncachedInput":1200000,"output":404221,"cacheRead":300000,"cacheWrite":0},"calls":310,"unpricedCalls":0,"activities":88,"shareOfSpend":null},
	"budget":{"effectiveAmount":"100.0000000000","periodSpend":"42.1700000000","usagePercent":42.17,"status":"ok"},
	"months":[]
}`

const usageTestModels = `{"data":[
	{"id":"11111111-1111-4111-8111-111111111111","name":"gpt-4o","bookedName":null,"cost":"2104.3300000000","shareOfSpend":61.67,"tokens":{"uncachedInput":70112000},"calls":18200,"unpricedCalls":0},
	{"id":null,"name":"claude|sonnet","bookedName":"claude|sonnet","cost":"1307.7400000000","shareOfSpend":38.33,"tokens":{"uncachedInput":45000000},"calls":10820,"unpricedCalls":20},
	{"id":null,"name":"local-llama","bookedName":"local-llama","cost":"0.0000000000","shareOfSpend":0,"tokens":{"uncachedInput":5288112},"calls":2000,"unpricedCalls":2000}
],"meta":{"pagination":{"pageNumber":1,"count":5,"pageSize":3,"nextPage":2,"totalPages":2}}}`

func TestReportUsage_RejectsArgumentsItCannotSend(t *testing.T) {
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"period": "24h"}, "period must be one of today, this_month"},
		{map[string]any{"period": "last_7_days", "startDate": "2026-11-01", "endDate": "2026-11-02"}, "either period or startDate and endDate"},
		{map[string]any{"startDate": "2026-11-01"}, "startDate and endDate go together"},
		{map[string]any{"startDate": "Nov 1", "endDate": "2026-11-02"}, "startDate must be a date"},
		{map[string]any{"startDate": "2026-11-03", "endDate": "2026-11-02"}, "startDate must not be after endDate"},
		{map[string]any{"breakdown": "teams"}, "breakdown must be one of agents, workflows, users, models"},
		{map[string]any{"agent": "a", "model": "m"}, "at most one of agent, workflow, user or model"},
		{map[string]any{"agent": "a", "breakdown": "models"}, "either breakdown or a single subject"},
		{map[string]any{"user": "alice"}, "user must be a user id (UUID)"},
		{map[string]any{"breakdown": "agents", "limit": 0}, "limit must be a whole number from 1 to 100"},
		{map[string]any{"breakdown": "agents", "limit": 101}, "limit must be a whole number from 1 to 100"},
		{map[string]any{"breakdown": "agents", "limit": "ten"}, "limit must be a whole number from 1 to 100"},
	} {
		q := &cannedUsageQuerier{}
		got := runReportUsage(t, q, tc.args)
		if got.Status != tool.StatusError || !strings.Contains(got.Message, tc.want) {
			t.Errorf("%v = %s %q, want an error containing %q", tc.args, got.Status, got.Message, tc.want)
		}
		if len(q.calls) != 0 {
			t.Errorf("%v sent %v, want nothing sent", tc.args, q.paths())
		}
	}
}

func TestReportUsage_DispatchesEachCombinationToItsEndpoint(t *testing.T) {
	week := map[string]any{"period": "last_7_days"}
	for _, tc := range []struct {
		name  string
		args  map[string]any
		calls []usageCall
	}{
		{"summary by default", map[string]any{},
			[]usageCall{{path: "usage/summary", body: map[string]any{"period": "this_month"}}}},
		{"today as one custom day", map[string]any{"period": "today"},
			[]usageCall{{path: "usage/summary", body: map[string]any{"startDate": "2026-11-10", "endDate": "2026-11-10"}}}},
		{"custom dates", map[string]any{"startDate": "2026-10-01", "endDate": "2026-10-31"},
			[]usageCall{{path: "usage/summary", body: map[string]any{"startDate": "2026-10-01", "endDate": "2026-10-31"}}}},
		{"breakdown", map[string]any{"period": "last_7_days", "breakdown": "models", "limit": 3},
			[]usageCall{
				{path: "usage/summary", body: week},
				{path: "usage/models", body: map[string]any{"period": "last_7_days", "pageSize": float64(3), "population": "spenders"}},
			}},
		{"subject by id", map[string]any{"period": "last_7_days", "agent": usageTestAgentID},
			[]usageCall{{path: "usage/agents/" + usageTestAgentID, body: week}}},
		{"user by id", map[string]any{"period": "last_7_days", "user": usageTestAgentID},
			[]usageCall{{path: "usage/users/" + usageTestAgentID, body: week}}},
		{"platform subject by name", map[string]any{"period": "last_7_days", "agent": "sales helper"},
			[]usageCall{
				{path: "usage/agents", body: map[string]any{"period": "last_7_days", "name": "sales helper", "pageSize": float64(10), "population": "all"}},
				{path: "usage/agents/" + usageTestAgentID, body: week},
			}},
		{"workflow by id", map[string]any{"period": "last_7_days", "workflow": usageTestAgentID},
			[]usageCall{{path: "usage/workflows/" + usageTestAgentID, body: week}}},
		{"breakdown by workflow", map[string]any{"period": "last_7_days", "breakdown": "workflows"},
			[]usageCall{
				{path: "usage/summary", body: week},
				{path: "usage/workflows", body: map[string]any{"period": "last_7_days", "pageSize": float64(10), "population": "spenders"}},
			}},
		{"booked subject by name", map[string]any{"period": "last_7_days", "model": "local-llama"},
			[]usageCall{
				{path: "usage/models", body: map[string]any{"period": "last_7_days", "name": "local-llama", "pageSize": float64(10), "population": "all"}},
				{path: "usage/models/byName", body: map[string]any{"period": "last_7_days", "name": "local-llama"}},
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &cannedUsageQuerier{replies: map[string]string{
				"usage/summary":                       usageTestTenantSummary,
				"usage/models":                        usageTestModels,
				"usage/agents":                        `{"data":[{"id":"` + usageTestAgentID + `","name":"Sales Helper","bookedName":null,"cost":"4.1000000000"}],"meta":{"pagination":{"count":1}}}`,
				"usage/agents/" + usageTestAgentID:    `{"scope":"tenant","name":"Sales Helper","window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},"totals":{"cost":"4.1000000000","calls":3}}`,
				"usage/workflows":                     `{"data":[{"id":"` + usageTestAgentID + `","name":"Onboarding","bookedName":null,"cost":"2.0000000000","shareOfSpend":100,"calls":2}],"meta":{"pagination":{"count":1}}}`,
				"usage/workflows/" + usageTestAgentID: `{"scope":"tenant","name":"Onboarding","window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},"totals":{"cost":"2.0000000000","calls":2}}`,
				"usage/users/" + usageTestAgentID:     `{"scope":"tenant","name":"Alice","window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},"totals":{"cost":"1.0000000000","calls":1}}`,
				"usage/models/byName":                 `{"scope":"tenant","name":"local-llama","window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},"totals":{"cost":"0.0000000000","calls":2000,"unpricedCalls":2000}}`,
			}}
			got := runReportUsage(t, q, tc.args)
			if got.Status != tool.StatusSuccess {
				t.Fatalf("status %s: %s", got.Status, got.Message)
			}
			if len(q.calls) != len(tc.calls) {
				t.Fatalf("calls = %v, want %d", q.paths(), len(tc.calls))
			}
			for i, want := range tc.calls {
				call := q.calls[i]
				if call.app != "platform" || call.method != "get" || call.path != want.path || !mapsEqualJSON(call.body, want.body) {
					t.Errorf("call %d = %s %s %s %v, want platform get %s %v", i, call.app, call.method, call.path, call.body, want.path, want.body)
				}
			}
		})
	}
}

func mapsEqualJSON(a, b map[string]any) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

func TestReportUsage_RendersATenantSummary(t *testing.T) {
	got := runReportUsage(t, &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestTenantSummary}}, map[string]any{"period": "last_7_days"})
	want := "**Cost for the last 7 days** (Nov 3 – Nov 9, 2026, UTC)\n\n" +
		"- **Cost:** $1,240.58, up 12.4% compared with Oct 27 – Nov 2, 2026\n" +
		"- **Tokens:** 48,210,334 (uncached input 30,102,000 · output 6,000,000 · cache read 12,000,000 · cache write 108,334)\n" +
		"- **LLM calls:** 12,480 across 3,102 activities\n" +
		"- **Mesh budget:** $5,000 this budget period, $3,115.25 spent (62.3%, ok)\n\n" +
		"3 out of 12,480 calls in the selected period used a model with no price set. Their cost is not included.\n\n" +
		usageTestFooter +
		"\nWant the cost by agent?\n"
	if report := usageReportOf(t, got); report != want {
		t.Errorf("summary =\n%s\nwant\n%s", report, want)
	}
	data := usageDataObject(t, got, "usage_report_last_7_days_data.json")
	if data.Disposition != tool.DispositionArtifact {
		t.Fatalf("data object = %+v, want the raw reply saved as an artifact", data)
	}
	var saved map[string]json.RawMessage
	if err := json.Unmarshal(data.Content, &saved); err != nil || len(saved["summary"]) == 0 {
		t.Errorf("artifact = %s, want the summary reply under summary", data.Content)
	}
}

func TestReportUsage_RendersABreakdownWithAnUnpricedModel(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestTenantSummary, "usage/models": usageTestModels}}
	got := usageReportOf(t, runReportUsage(t, q, map[string]any{"period": "last_7_days", "breakdown": "models", "limit": 3}))
	for _, line := range []string{
		"**Cost by model for the last 7 days** (Nov 3 – Nov 9, 2026, UTC)",
		"`gpt-4o` cost the most: **$2,104.33**, 61.6% of the total.",
		"Total: **$1,240.58**, up 12.4% compared with Oct 27 – Nov 2, 2026 · 48,210,334 tokens · 12,480 LLM calls",
		"| Model | Cost | Share | Tokens | Calls |",
		"| `gpt-4o` | $2,104.33 | 61.6% | 70,112,000 | 18,200 |",
		"| `claude\\|sonnet` | $1,307.74 (20 of 10,820 calls unpriced) | 38.3% | 45,000,000 | 10,820 |",
		"| `local-llama` | no price set | — | 5,288,112 | 2,000 |",
		"3 out of 12,480 calls in the selected period used a model with no price set. Their cost is not included.",
		"Showing the top 3 of 5 models by cost.",
		"\nWant `gpt-4o`'s own report?\n",
	} {
		if !strings.Contains(got, line) {
			t.Errorf("breakdown is missing %q:\n%s", line, got)
		}
	}
	if strings.Contains(got, "$0.00") {
		t.Errorf("an unpriced model reads as $0:\n%s", got)
	}
}

func TestReportUsage_LeadsABreakdownWithItsCostliestPricedSubject(t *testing.T) {
	for _, tc := range []struct {
		name, breakdown, list, wantLead, wantNext string
	}{
		{"the only subject", "models", `{"data":[{"name":"gpt-4o","cost":"12.5000000000","calls":4,"shareOfSpend":100}],"meta":{"pagination":{"count":1}}}`,
			"`gpt-4o` is the only model with usage: **$12.50**.", "Want `gpt-4o`'s own report?"},
		{"a costliest subject with no price", "models", `{"data":[{"name":"local-llama","cost":"0.0000000000","calls":4,"unpricedCalls":4}],"meta":{"pagination":{"count":2}}}`,
			"", ""},
		{"a costliest subject known only by its booked name", "agents", `{"data":[{"id":null,"name":null,"bookedName":"Code Review Agent","cost":"12.5000000000","calls":4,"shareOfSpend":80}],"meta":{"pagination":{"count":2}}}`,
			"`Code Review Agent` cost the most: **$12.50**, 80.0% of the total.", "Want `Code Review Agent`'s own report?"},
		{"a costliest user is offered no report, since users are looked up only by id", "users", `{"data":[{"id":"22222222-2222-4222-8222-222222222222","name":"Alice Example","user":{"email":"alice@example.com"},"cost":"12.5000000000","calls":4,"shareOfSpend":80}],"meta":{"pagination":{"count":2}}}`,
			"`Alice Example` cost the most: **$12.50**, 80.0% of the total.", ""},
		{"a costliest user with no display name is named by email", "users", `{"data":[{"id":null,"name":null,"user":{"email":"alice@example.com"},"cost":"12.5000000000","calls":4,"shareOfSpend":80}],"meta":{"pagination":{"count":2}}}`,
			"`alice@example.com` cost the most: **$12.50**, 80.0% of the total.", ""},
		{"a costliest subject with no name is offered no report", "agents", `{"data":[{"id":null,"name":null,"bookedName":null,"cost":"12.5000000000","calls":4}],"meta":{"pagination":{"count":2}}}`,
			"`(unnamed)` cost the most: **$12.50**.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestTenantSummary, "usage/" + tc.breakdown: tc.list}}
			got := usageReportOf(t, runReportUsage(t, q, map[string]any{"period": "last_7_days", "breakdown": tc.breakdown}))
			_, body, _ := strings.Cut(got, "UTC)\n\n")
			lead, _, _ := strings.Cut(body, "Total: ")
			if want := strings.TrimSpace(tc.wantLead); strings.TrimSpace(lead) != want {
				t.Errorf("lead = %q, want %q\n%s", lead, want, got)
			}
			_, footer, _ := strings.Cut(got, "UTC._\n")
			if strings.TrimSpace(footer) != tc.wantNext {
				t.Errorf("next step = %q, want %q\n%s", footer, tc.wantNext, got)
			}
		})
	}
}

func TestReportUsage_SaysWhenThereIsNoEarlierPeriodToCompareWith(t *testing.T) {
	summary := strings.Replace(usageTestTenantSummary, `"comparison":{"cost":"1103.6000000000","changePercent":12.41},`, "", 1)
	summary = strings.Replace(summary, `"comparisonWindow":{"startTime":"2026-10-27T00:00:00.000Z","endTime":"2026-11-03T00:00:00.000Z"},`, "", 1)
	q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": summary}}
	got := usageReportOf(t, runReportUsage(t, q, map[string]any{"period": "last_90_days"}))
	if want := "- **Cost:** $1,240.58, with no earlier period to compare with\n"; !strings.Contains(got, want) {
		t.Errorf("summary is missing %q:\n%s", want, got)
	}
}

func usageTenantSummaryWith(t *testing.T, old, replacement string) string {
	t.Helper()
	if !strings.Contains(usageTestTenantSummary, old) {
		t.Fatalf("tenant summary fixture has no %q", old)
	}
	return strings.Replace(usageTestTenantSummary, old, replacement, 1)
}

func TestReportUsage_StatesTheTrendBudgetAndHistoryOfASummary(t *testing.T) {
	for _, tc := range []struct {
		name, old, replacement, wantLine string
	}{
		{"a fall in cost reads as down", `"changePercent":12.41`, `"changePercent":-8.2`,
			"- **Cost:** $1,240.58, down 8.2% compared with Oct 27 – Nov 2, 2026\n"},
		{"no change in cost reads as unchanged", `"changePercent":12.41`, `"changePercent":0`,
			"- **Cost:** $1,240.58, unchanged compared with Oct 27 – Nov 2, 2026\n"},
		{"a budget with no limit reads as no limit", `"effectiveAmount":"5000.0000000000","periodSpend":"3115.2500000000","usagePercent":62.305`, `"effectiveAmount":null,"periodSpend":"3115.2500000000","usagePercent":null`,
			"- **Mesh budget:** no limit, $3,115.25 spent this budget period\n"},
		{"a budget with no usage percent leaves the percent out", `"usagePercent":62.305`, `"usagePercent":null`,
			"- **Mesh budget:** $5,000 this budget period, $3,115.25 spent (ok)\n"},
		{"incomplete history warns that older days may read low", `"historyComplete":true`, `"historyComplete":false`,
			"\n\n_Usage history is still being built; figures for days before the last two may read low._\n\n_Costs use the prices set on each model."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTenantSummaryWith(t, tc.old, tc.replacement)}}
			got := usageReportOf(t, runReportUsage(t, q, map[string]any{"period": "last_7_days"}))
			if !strings.Contains(got, tc.wantLine) {
				t.Errorf("summary is missing %q:\n%s", tc.wantLine, got)
			}
		})
	}
}

const usageTestEmptySummary = `{
	"scope":"tenant","dataAsOf":"2026-11-10T14:05:00.000Z","historyComplete":true,
	"window":{"startTime":"2026-11-03T00:00:00.000Z","endTime":"2026-11-10T00:00:00.000Z"},
	"totals":{"cost":"0.0000000000","tokens":{},"calls":0,"unpricedCalls":0,"activities":0}
}`

func TestReportUsage_ReportsNoUsageWithoutFiguresOrAnOffer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       map[string]any
		replies    map[string]string
		wantReport string
	}{
		{"a summary", map[string]any{"period": "last_7_days"},
			map[string]string{"usage/summary": usageTestEmptySummary},
			"**Cost for the last 7 days** (Nov 3 – Nov 9, 2026, UTC)\n\n- **Cost:** $0.00 (no usage in this period)\n\n" + usageTestFooter},
		{"a breakdown", map[string]any{"period": "last_7_days", "breakdown": "agents"},
			map[string]string{"usage/summary": usageTestEmptySummary, "usage/agents": `{"data":[],"meta":{"pagination":{"count":0}}}`},
			"**Cost by agent for the last 7 days** (Nov 3 – Nov 9, 2026, UTC)\n\nNo usage in this period.\n\n" + usageTestFooter},
		{"a subject", map[string]any{"period": "today", "model": "gpt-4o"},
			map[string]string{
				"usage/models":        `{"data":[{"id":null,"name":"gpt-4o","bookedName":"gpt-4o","cost":"0.0000000000"}],"meta":{"pagination":{"count":1}}}`,
				"usage/models/byName": `{"scope":"tenant","historyComplete":true,"name":"gpt-4o","bookedName":"gpt-4o","window":{"startTime":"2026-11-10T00:00:00.000Z","endTime":"2026-11-11T00:00:00.000Z"},"totals":{"cost":"0.0000000000","calls":0,"unpricedCalls":0,"activities":0}}`,
			},
			"**Cost of model `gpt-4o` for today** (Nov 10, 2026, UTC)\n\n- **Cost:** $0.00 (no usage in this period)\n\n_Costs use the prices set on each model._\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runReportUsage(t, &cannedUsageQuerier{replies: tc.replies}, tc.args)
			if report := usageReportOf(t, got); report != tc.wantReport {
				t.Errorf("report =\n%s\nwant\n%s", report, tc.wantReport)
			}
			if !strings.HasSuffix(got.Message, "»") {
				t.Errorf("message = %q, want the embed alone, with no follow-up question", got.Message)
			}
		})
	}
}

func TestReportUsage_EndsASubjectsReportWithoutAnOffer(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{
		"usage/models":        `{"data":[{"id":null,"name":"gpt-4o","bookedName":"gpt-4o","cost":"9.5000000000"}],"meta":{"pagination":{"count":1}}}`,
		"usage/models/byName": `{"scope":"tenant","historyComplete":true,"name":"gpt-4o","bookedName":"gpt-4o","window":{"startTime":"2026-11-10T00:00:00.000Z","endTime":"2026-11-11T00:00:00.000Z"},"totals":{"cost":"9.5000000000","calls":3,"unpricedCalls":0,"activities":1}}`,
	}}
	got := runReportUsage(t, q, map[string]any{"period": "today", "model": "gpt-4o"})
	if !strings.HasSuffix(got.Message, "»") {
		t.Errorf("message = %q, want the embed alone", got.Message)
	}
	if report := usageReportOf(t, got); !strings.HasSuffix(report, "_Costs use the prices set on each model._\n") {
		t.Errorf("subject report does not end with its footer:\n%s", report)
	}
}

func TestReportUsage_RendersASubjectWithOnlyUnpricedCalls(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{
		"usage/models":        `{"data":[{"id":null,"name":"local-llama","bookedName":"local-llama","cost":"0.0000000000"}],"meta":{"pagination":{"count":1}}}`,
		"usage/models/byName": `{"scope":"tenant","historyComplete":true,"name":"local-llama","bookedName":"local-llama","window":{"startTime":"2026-11-10T00:00:00.000Z","endTime":"2026-11-11T00:00:00.000Z"},"totals":{"cost":"0.0000000000","calls":1,"unpricedCalls":1,"activities":1}}`,
	}}
	got := usageReportOf(t, runReportUsage(t, q, map[string]any{"period": "today", "model": "local-llama"}))
	want := "**Cost of model `local-llama` for today** (Nov 10, 2026, UTC)\n\n" +
		"- **Cost:** no price set\n" +
		"- **Tokens:** 0 (uncached input 0 · output 0 · cache read 0 · cache write 0)\n" +
		"- **LLM calls:** 1 across 1 activity\n\n" +
		"1 out of 1 call in the selected period used a model with no price set. Its cost is not included.\n\n" +
		"_Costs use the prices set on each model._\n"
	if got != want {
		t.Errorf("subject =\n%s\nwant\n%s", got, want)
	}
}

func TestReportUsage_RendersACallersOwnUsage(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestSelfSummary}}
	got := usageReportOf(t, runReportUsage(t, q, map[string]any{}))
	want := "**Your own usage for this month** (Nov 1 – Nov 10, 2026, UTC)\n\n" +
		"- **Cost:** $42.17\n" +
		"- **Tokens:** 1,904,221 (uncached input 1,200,000 · output 404,221 · cache read 300,000 · cache write 0)\n" +
		"- **LLM calls:** 310 across 88 activities\n" +
		"- **Your budget:** $100 this budget period, $42.17 spent (42.1%, ok)\n\n" +
		usageTestFooter
	if got != want {
		t.Errorf("own usage =\n%s\nwant\n%s", got, want)
	}

	q = &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestSelfSummary}}
	got = usageReportOf(t, runReportUsage(t, q, map[string]any{"breakdown": "agents"}))
	if !strings.HasPrefix(got, "A breakdown by agent needs permission to read all usage. Here is your own usage instead.\n\n**Your own usage") {
		t.Errorf("refused breakdown =\n%s", got)
	}
	if !slices.Equal(q.paths(), []string{"usage/summary"}) {
		t.Errorf("calls = %v, want the list never asked for", q.paths())
	}
}

func TestReportUsage_AsksWhichSubjectAnAmbiguousNameMeans(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{
		"usage/agents": `{"data":[{"id":"` + usageTestAgentID + `","name":"Sales Helper"},{"id":null,"name":"Sales Bot","bookedName":"Sales Bot"}],"meta":{"pagination":{"count":12}}}`,
	}}
	got := usageReportOf(t, runReportUsage(t, q, map[string]any{"agent": "sales"}))
	want := "Several agents match `sales`. Which one did you mean?\n\n" +
		"- `Sales Helper` (id `" + usageTestAgentID + "`)\n" +
		"- `Sales Bot`\n\n" +
		"10 more match; use a longer name or the id.\n"
	if got != want {
		t.Errorf("ambiguous name =\n%s\nwant\n%s", got, want)
	}
}

func TestReportUsage_ResolvesANameToTheSubjectItMeans(t *testing.T) {
	const otherID = "01a1c731-7d6e-7505-9a2f-3535c23774ae"
	row := func(id, name string) string {
		if id == "" {
			return `{"id":null,"name":"` + name + `","bookedName":"` + name + `"}`
		}
		return `{"id":"` + id + `","name":"` + name + `"}`
	}
	list := func(count int, rows ...string) string {
		return `{"data":[` + strings.Join(rows, ",") + `],"meta":{"pagination":{"count":` + strconv.Itoa(count) + `}}}`
	}
	partials := make([]string, 10)
	for i := range partials {
		partials[i] = row("", "Sales Bot "+strconv.Itoa(i))
	}
	for _, tc := range []struct {
		name    string
		lists   []string
		paths   []string
		answers string
	}{
		{"the exact name among partial matches", []string{list(2, row(otherID, "Sales Bot"), row(usageTestAgentID, "Sales"))},
			[]string{"usage/agents", "usage/agents/" + usageTestAgentID}, "Cost of agent"},
		{"the only partial match", []string{list(1, row(usageTestAgentID, "Sales Helper"))},
			[]string{"usage/agents", "usage/agents/" + usageTestAgentID}, "Cost of agent"},
		{"several exact matches", []string{list(2, row(usageTestAgentID, "Sales"), row("", "sales"))},
			[]string{"usage/agents"}, "Several agents match `sales`"},
		{"no match", []string{list(0)},
			[]string{"usage/agents"}, "No usage found for agent `sales`"},
		{"the exact name ranked past the first page", []string{list(12, partials...), list(12, append(partials, row(usageTestAgentID, "Sales"))...)},
			[]string{"usage/agents", "usage/agents", "usage/agents/" + usageTestAgentID}, "Cost of agent"},
		{"no exact name on the wider page either", []string{list(12, partials...), list(12, partials...)},
			[]string{"usage/agents", "usage/agents"}, "2 more match; use a longer name or the id."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &cannedUsageQuerier{
				sequence: map[string][]string{"usage/agents": tc.lists},
				replies: map[string]string{
					"usage/agents/" + usageTestAgentID: `{"scope":"tenant","name":"Sales","window":{"startTime":"2026-11-01T00:00:00.000Z","endTime":"2026-11-11T00:00:00.000Z"},"totals":{"cost":"4.1000000000","calls":3}}`,
				},
			}
			got := runReportUsage(t, q, map[string]any{"agent": "sales"})
			if !slices.Equal(q.paths(), tc.paths) {
				t.Fatalf("calls = %v, want %v", q.paths(), tc.paths)
			}
			if answer := got.Message + usageDigestIfAny(got); !strings.Contains(answer, tc.answers) {
				t.Errorf("answer = %q, want it to contain %q", answer, tc.answers)
			}
			if len(tc.lists) == 2 && q.calls[1].body["pageSize"] != float64(usageExactSearchLimit) {
				t.Errorf("wider lookup body = %v, want pageSize %d", q.calls[1].body, usageExactSearchLimit)
			}
		})
	}
}

func usageDigestIfAny(got *tool.Result) string {
	for _, obj := range got.DataObjects {
		if strings.HasSuffix(obj.Name, "_digest.json") {
			return string(obj.Content)
		}
	}
	return ""
}

func TestReportUsage_LeavesANameLookupItMayNotListToThePlatform(t *testing.T) {
	q := &cannedUsageQuerier{errs: map[string]error{
		"usage/agents": &control.ClientError{Code: control.ErrOperationFailed, Message: usageErrBreakdownRefused + " the *:*:read_usage scope"},
	}}
	got := runReportUsage(t, q, map[string]any{"agent": "Researcher", "period": "last_30_days"})
	if got.Message != "No usage found for agent `Researcher` in the last 30 days." {
		t.Errorf("message = %q", got.Message)
	}
	if !slices.Equal(q.paths(), []string{"usage/agents", "usage/agents/byName"}) {
		t.Errorf("calls = %v", q.paths())
	}
}

func TestReportUsage_AnswersAFailureWithoutAFigureOrAName(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"older platform pod", &control.ClientError{Code: control.ErrOperationFailed, Message: "unknown resource: usage"},
			"Cost figures aren't available yet: the platform is being upgraded. Try again shortly."},
		{"no platform", &control.ClientError{Code: control.ErrNotFound, Message: "app not found: platform"},
			"Cost figures aren't available: the platform service isn't reachable."},
		{"authentication", &control.ClientError{Code: control.ErrAuthDenied, Message: "Authentication failed"},
			"Your sign-in couldn't be verified for usage figures."},
		{"broker", errors.New("control request failed: timeout"),
			"Couldn't reach the platform for usage figures. Try again shortly."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := runReportUsage(t, &cannedUsageQuerier{errs: map[string]error{"usage/summary": tc.err}}, map[string]any{})
			if got.Status != tool.StatusError || got.Message != tc.want {
				t.Errorf("message = %s %q, want %q", got.Status, got.Message, tc.want)
			}
		})
	}

	got := runReportUsage(t, &cannedUsageQuerier{replies: map[string]string{"usage/summary": `not json`}}, map[string]any{})
	if got.Message != "The platform's usage figures could not be read. Try again later." {
		t.Errorf("unreadable reply = %q", got.Message)
	}
}

func TestReportUsage_ReturnsACancellationAsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	q := &cannedUsageQuerier{errs: map[string]error{"usage/summary": context.Canceled}}
	if _, err := NewReportUsageTool().Execute(ctx, map[string]any{}, &tool.Context{ControlQuerier: q}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestReportUsage_ReturnsTheReportAsAnEmbedFollowedByItsNextStep(t *testing.T) {
	q := &cannedUsageQuerier{replies: map[string]string{"usage/summary": usageTestTenantSummary, "usage/models": usageTestModels}}
	got, svc := runReportUsageIn(t, q, map[string]any{"period": "last_7_days", "breakdown": "models", "limit": 3})
	const name = "usage_report_last_7_days_by-models.md"
	const nextStep = "Want `gpt-4o`'s own report?"
	embed, question, found := strings.Cut(got.Message, "\n\n")
	if !found || !strings.HasPrefix(embed, "«artifact_content:"+name+":") || !strings.HasSuffix(embed, "»") || question != nextStep {
		t.Fatalf("message = %q, want an embed of %s followed by %q", got.Message, name, nextStep)
	}
	saved, _, err := svc.Inner.Load(t.Context(), svc.Resolve("a", "u", "s", name), nil)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	if strings.Contains(string(saved), nextStep) {
		t.Errorf("saved report holds the next step, which belongs in the message:\n%s", saved)
	}
	if report := usageReportOf(t, got); report != string(saved)+"\n"+nextStep+"\n" {
		t.Errorf("digest report =\n%s\nwant the saved report followed by the next step:\n%s", report, saved)
	}
	meta := artifact.LoadCompanionMetadata(t.Context(), svc, "a", "u", "s", name, nil)
	if tags, _ := meta["tags"].([]any); len(tags) != 1 || tags[0] != a2a.ArtifactTagWorking {
		t.Errorf("%s tags = %v, want [__working]", name, meta["tags"])
	}
	digest := usageDataObject(t, got, "usage_report_last_7_days_by-models_digest.json")
	if digest.Disposition != tool.DispositionInline {
		t.Errorf("digest = %+v, want it inline for the model", digest)
	}
}
