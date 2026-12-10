// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/pkg/tools"
)

type usageToolQuerier struct {
	platform *ManageablePlatform
	identity *auth.Identity
	paths    []string
}

func (q *usageToolQuerier) Custom(ctx context.Context, app, method, path string, body json.RawMessage) (json.RawMessage, error) {
	if app != "platform" {
		return nil, &control.ClientError{Code: control.ErrNotFound, Message: "app not found: " + app}
	}
	q.paths = append(q.paths, path)
	got, err := q.platform.HandleManagement(ctx, method, strings.Split(path, "/"), body, q.identity)
	if errors.Is(err, control.ErrResourceNotFound) {
		return nil, &control.ClientError{Code: control.ErrNotFound, Message: err.Error()}
	}
	if err != nil {
		return nil, &control.ClientError{Code: control.ErrOperationFailed, Message: err.Error()}
	}
	return json.Marshal(got)
}

type usageToolRun struct {
	result  *tool.Result
	report  string
	data    map[string]json.RawMessage
	querier *usageToolQuerier
}

func (e *usageEnv) reportUsage(identity *auth.Identity, args map[string]any) usageToolRun {
	e.t.Helper()
	q := &usageToolQuerier{platform: e.usageControlPlatform(), identity: identity}
	svc := &artifact.ScopedService{Inner: memory.New(), Scope: "namespace", Namespace: "ns"}
	toolCtx := &tool.Context{ControlQuerier: q, ArtifactService: svc, AgentName: "a", UserID: "u", SessionID: "s"}
	result, err := tools.NewReportUsageTool().Execute(e.t.Context(), args, toolCtx)
	if err != nil {
		e.t.Fatalf("report_usage %v: %v", args, err)
	}
	run := usageToolRun{result: result, querier: q}
	for _, obj := range result.DataObjects {
		switch {
		case strings.HasSuffix(obj.Name, "_data.json"):
			if err := json.Unmarshal(obj.Content, &run.data); err != nil {
				e.t.Fatalf("decode data artifact: %v", err)
			}
		case strings.HasSuffix(obj.Name, "_digest.json"):
			var digest struct{ Report string }
			if err := json.Unmarshal(obj.Content, &digest); err != nil {
				e.t.Fatalf("decode digest: %v", err)
			}
			run.report = digest.Report
		}
	}
	return run
}

func seedUsageToolSpend(e *usageEnv) (alice, salesHelper string) {
	alice = e.addUser("alice")
	salesHelper = idgen.New()
	e.exec(`INSERT INTO agents (id, name, type, is_ephemeral, created_by, updated_by, created_time, updated_time)
		VALUES (?, 'Sales Helper', 'standard', 0, 'test', 'test', 0, 0)`, salesHelper)
	e.file(1_250, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.UserSub, entry.UserID = new("Researcher"), nil, new(alice)
	})
	e.file(300, func(entry *store.SpendLedgerEntry) { entry.AgentName = new("Writer") })
	e.file(0, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.ModelName, entry.Cost = new("Writer"), new("unpriced-model"), nil
	})
	e.file(410, func(entry *store.SpendLedgerEntry) { entry.AgentID = new(salesHelper) })
	return alice, salesHelper
}

func TestReportUsage_AnAdminReadsTheDashboardsFigures(t *testing.T) {
	e := newSerialUsageEnv(t)
	logs := captureDefaultLogsSafe(t)
	_, salesHelper := seedUsageToolSpend(e)
	month := map[string]any{"period": "this_month"}

	run := e.reportUsage(usageAdmin, month)
	want, err := e.svc.Summary(t.Context(), usage.WindowRequest{Period: "this_month"})
	if err != nil {
		t.Fatalf("service summary: %v", err)
	}
	wantJSON, _ := json.Marshal(toUsageSummaryResponse(want))
	if run.result.Status != tool.StatusSuccess || compactJSON(t, run.data["summary"]) != string(wantJSON) {
		t.Fatalf("summary data = %s, want the service's %s (message %q)", run.data["summary"], wantJSON, run.result.Message)
	}
	for _, line := range []string{
		"**Cost for this month** (Oct 1 – Oct 15, 2026, UTC)",
		"- **Cost:** $19.60",
		"- **LLM calls:** 4 across",
		"1 out of 4 calls in the selected period used a model with no price set. Its cost is not included.",
		"_Costs use the prices set on each model.",
	} {
		if !strings.Contains(run.Message(), line) {
			t.Errorf("summary is missing %q:\n%s", line, run.Message())
		}
	}

	byModel := e.reportUsage(usageAdmin, map[string]any{"period": "this_month", "breakdown": "models"})
	for _, line := range []string{
		"**Cost by model for this month**",
		"| `m` | $19.60 | 100.0% | 3 | 3 |",
		"| `unpriced-model` | no price set | — | 1 | 1 |",
		"Showing all 2 models, highest cost first.",
	} {
		if !strings.Contains(byModel.Message(), line) {
			t.Errorf("breakdown by model is missing %q:\n%s", line, byModel.Message())
		}
	}

	for _, tc := range []struct {
		args map[string]any
		want []string
		path string
	}{
		{map[string]any{"model": "unpriced-model"}, []string{"Cost of model `unpriced-model`", "- **Cost:** no price set"}, "usage/models/byName"},
		{map[string]any{"agent": "writer"}, []string{"Cost of agent `Writer`", "- **Cost:** $3.00", "1 out of 2 calls"}, "usage/agents/byName"},
		{map[string]any{"agent": "sales helper"}, []string{"Cost of agent `Sales Helper`", "- **Cost:** $4.10"}, "usage/agents/" + salesHelper},
		{map[string]any{"agent": salesHelper}, []string{"Cost of agent `Sales Helper`", "- **Cost:** $4.10"}, "usage/agents/" + salesHelper},
	} {
		got := e.reportUsage(usageAdmin, tc.args)
		for _, line := range tc.want {
			if !strings.Contains(got.Message(), line) {
				t.Errorf("%v is missing %q:\n%s", tc.args, line, got.Message())
			}
		}
		if paths := got.querier.paths; paths[len(paths)-1] != tc.path {
			t.Errorf("%v read %v, want it to end at %s", tc.args, paths, tc.path)
		}
	}

	for _, run := range []usageToolRun{run, byModel} {
		if strings.Contains(run.Message(), "$0.00") {
			t.Errorf("an unpriced call reads as $0:\n%s", run.Message())
		}
	}
	if leaked := leakedNames(t, logs.String()+e.logs.String(), "Researcher", "Writer", "Sales Helper", "unpriced-model", "19.60"); leaked != "" {
		t.Errorf("logs carry %q", leaked)
	}
}

func TestReportUsage_ACallerWithoutTheScopeReadsOnlyTheirOwn(t *testing.T) {
	e := newSerialUsageEnv(t)
	logs := captureDefaultLogsSafe(t)
	alice, salesHelper := seedUsageToolSpend(e)
	bob := e.addUser("bob")
	e.file(700, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.UserSub, entry.UserID = new("Researcher"), nil, new(bob)
	})
	identity := &auth.Identity{UserID: "bob", PlatformUserID: bob, Scopes: []string{rbac.ScopeAgentBuilderRead}}

	own := e.reportUsage(identity, map[string]any{"period": "this_month"})
	if !strings.HasPrefix(own.Message(), "**Your own usage for this month**") || !strings.Contains(own.Message(), "- **Cost:** $7.00") {
		t.Errorf("own summary =\n%s", own.Message())
	}
	self := e.reportUsage(identity, map[string]any{"user": bob, "period": "this_month"})
	if self.Message() != own.Message() {
		t.Errorf("their own user report =\n%s\nwant the own summary", self.Message())
	}
	breakdown := e.reportUsage(identity, map[string]any{"breakdown": "agents"})
	if !strings.HasPrefix(breakdown.Message(), "A breakdown by agent needs permission to read all usage. Here is your own usage instead.") ||
		!strings.Contains(breakdown.Message(), "$7.00") {
		t.Errorf("breakdown =\n%s", breakdown.Message())
	}

	stranger := idgen.New()
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"user": alice}, "No usage found for user `" + alice + "` in this month."},
		{map[string]any{"user": stranger}, "No usage found for user `" + stranger + "` in this month."},
		{map[string]any{"agent": "Researcher"}, "No usage found for agent `Researcher` in this month."},
		{map[string]any{"agent": "Sales Helper"}, "No usage found for agent `Sales Helper` in this month."},
		{map[string]any{"agent": salesHelper}, "No usage found for agent `" + salesHelper + "` in this month."},
		{map[string]any{"model": "unpriced-model"}, "No usage found for model `unpriced-model` in this month."},
	} {
		got := e.reportUsage(identity, tc.args)
		if got.result.Status != tool.StatusError || got.Message() != tc.want {
			t.Errorf("%v = %s %q, want %q", tc.args, got.result.Status, got.Message(), tc.want)
		}
	}

	for _, run := range []usageToolRun{own, self, breakdown} {
		for _, other := range []string{"$12.50", "$19.60", "$26.60", "Writer", "alice"} {
			if strings.Contains(run.Message(), other) {
				t.Errorf("own usage carries %q, which is someone else's:\n%s", other, run.Message())
			}
		}
	}
	if leaked := leakedNames(t, logs.String(), "Researcher", "Sales Helper", "unpriced-model", "7.00"); leaked != "" {
		t.Errorf("logs carry %q", leaked)
	}
}

func TestReportUsage_TellsEveryPlatformErrorApart(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errUsageNotFound, "No usage found for agent `Writer` in the last 7 days."},
		{fmt.Errorf(errUnknownResourceFmt, usageControlResource), "Cost figures aren't available yet: the platform is being upgraded. Try again shortly."},
		{errUsageBusy, "Usage figures took too long to read. Try a shorter date range."},
		{errUsageUnavailable, "Usage reporting isn't available on this platform."},
		{errUsageIdentityRequired, "Cost figures need a signed-in user."},
		{errUsageReadFailed, "Usage figures couldn't be read. Try again later."},
		{usage.ValidationErrors{{Field: "endDate", Message: "the window is longer than 366 days"}}, "The platform could not answer this usage request: endDate: the window is longer than 366 days"},
	} {
		code := control.ErrOperationFailed
		if errors.Is(tc.err, control.ErrResourceNotFound) {
			code = control.ErrNotFound
		}
		q := failingUsageQuerier{err: &control.ClientError{Code: code, Message: tc.err.Error()}}
		got, err := tools.NewReportUsageTool().Execute(t.Context(), map[string]any{"agent": idgen.New(), "period": "last_7_days"}, &tool.Context{ControlQuerier: q})
		if tc.err == errUsageNotFound {
			got, err = tools.NewReportUsageTool().Execute(t.Context(), map[string]any{"agent": "Writer", "period": "last_7_days"}, &tool.Context{ControlQuerier: notFoundAfterLookup{}})
		}
		if err != nil || got.Status != tool.StatusError || got.Message != tc.want {
			t.Errorf("%v = %+v, %v; want %q", tc.err, got, err, tc.want)
		}
	}

	q := failingUsageQuerier{err: &control.ClientError{Code: control.ErrOperationFailed, Message: errUsageBreakdownRefused.Error()}}
	got, _ := tools.NewReportUsageTool().Execute(t.Context(), map[string]any{"breakdown": "models"}, &tool.Context{ControlQuerier: q})
	if got.Message != "A breakdown by model needs permission to read all usage." {
		t.Errorf("refused breakdown = %q", got.Message)
	}
}

func TestReportUsage_EveryPeriodItOffersIsOneThePlatformTakes(t *testing.T) {
	e := newUsageEnv(t)
	seedUsageToolSpend(e)
	period, _ := tools.NewReportUsageTool().Parameters().Properties["period"].(map[string]any)
	offered, _ := period["enum"].([]string)
	if len(offered) == 0 {
		t.Fatalf("report_usage's period schema = %v, want an enum", period)
	}
	for _, p := range offered {
		if p == "today" {
			continue
		}
		run := e.reportUsage(usageAdmin, map[string]any{"period": p})
		if run.result.Status != tool.StatusSuccess || !strings.Contains(run.report, "**Cost for ") {
			t.Errorf("period %s = %s %q, want a summary", p, run.result.Status, run.Message())
		}
	}
	var platformPeriods []string
	for _, p := range []usage.Period{usage.PeriodThisMonth, usage.PeriodLastMonth, usage.PeriodLast7Days, usage.PeriodLast30Days, usage.PeriodLast90Days} {
		platformPeriods = append(platformPeriods, string(p))
	}
	for _, p := range platformPeriods {
		if !slices.Contains(offered, p) {
			t.Errorf("report_usage does not offer the platform's period %s", p)
		}
	}
}

type failingUsageQuerier struct{ err error }

func (q failingUsageQuerier) Custom(context.Context, string, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, q.err
}

type notFoundAfterLookup struct{}

func (notFoundAfterLookup) Custom(_ context.Context, _, _, path string, _ json.RawMessage) (json.RawMessage, error) {
	if path == "usage/agents" {
		return json.RawMessage(`{"data":[{"id":null,"name":"Writer","bookedName":"Writer","cost":"0.0000000000"}],"meta":{"pagination":{"count":1}}}`), nil
	}
	return nil, &control.ClientError{Code: control.ErrNotFound, Message: errUsageNotFound.Error()}
}

func (r usageToolRun) Message() string {
	if r.report != "" {
		return r.report
	}
	return r.result.Message
}

func leakedNames(t *testing.T, logs string, names ...string) string {
	t.Helper()
	var texts []string
	for line := range strings.Lines(logs) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		delete(record, slog.TimeKey)
		texts = appendStringValues(texts, record)
	}
	for _, name := range names {
		for _, text := range texts {
			if strings.Contains(text, name) {
				return name
			}
		}
	}
	return ""
}

func appendStringValues(texts []string, value any) []string {
	switch v := value.(type) {
	case string:
		return append(texts, v)
	case map[string]any:
		for key, field := range v {
			texts = appendStringValues(append(texts, key), field)
		}
	case []any:
		for _, field := range v {
			texts = appendStringValues(texts, field)
		}
	}
	return texts
}

func compactJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("compact %s: %v", raw, err)
	}
	return buf.String()
}
