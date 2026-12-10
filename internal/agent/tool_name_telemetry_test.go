// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	toolNameCanary  = "CANARY_TOOL_5b1e9a"
	errorCodeCanary = "CANARY_CODE_91AF"
	wantUnknownTool = "unknown_tool"
	wantToolError   = "tool_error"
)

type toolTelemetryRun struct {
	spans   tracetest.SpanStubs
	metrics *recordingToolMetrics
}

func dispatchForToolTelemetry(t *testing.T, captureContent bool, call llm.ToolCall, register func(*toolStatusHarness)) toolTelemetryRun {
	t.Helper()
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(captureContent, 0)
	h := newToolStatusHarness(t, "task-tool-telemetry")
	rec := &recordingToolMetrics{}
	h.agent.svc.(*mockServices).metrics = rec
	if register != nil {
		register(h)
	}
	h.dispatch(t.Context(), []llm.ToolCall{call}, "")
	return toolTelemetryRun{spans: exp.GetSpans(), metrics: rec}
}

func (r toolTelemetryRun) toolSpan(t *testing.T) tracetest.SpanStub {
	t.Helper()
	var found []tracetest.SpanStub
	for _, s := range r.spans {
		if strings.HasPrefix(s.Name, "execute_tool ") {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		t.Fatalf("got %d execute_tool spans, want 1: %v", len(found), r.spans.Snapshots())
	}
	return found[0]
}

func (r toolTelemetryRun) toolMetricLabels(t *testing.T) []string {
	t.Helper()
	got := r.metrics.find("operation.duration")
	if got == nil {
		t.Fatalf("operation.duration not recorded; histograms=%+v", r.metrics.histograms)
	}
	return got.labels
}

func TestUnregisteredToolCallExportsUnknownToolWhenCaptureIsOff(t *testing.T) {
	run := dispatchForToolTelemetry(t, false, llm.ToolCall{ID: "call-u", Name: toolNameCanary, Arguments: `{}`}, nil)

	s := run.toolSpan(t)
	if s.Name != "execute_tool unknown_tool" {
		t.Errorf("span name = %q, want %q", s.Name, "execute_tool unknown_tool")
	}
	if got := toolSpanAttrs(s)["gen_ai.tool.name"].AsString(); got != wantUnknownTool {
		t.Errorf("gen_ai.tool.name = %q, want %q", got, wantUnknownTool)
	}
	for _, key := range []string{tracing.AttrGenAIToolType, tracing.AttrSAMToolKind, tracing.AttrSAMToolCategory} {
		if v, ok := toolSpanAttrs(s)[key]; ok {
			t.Errorf("%s = %q on a call to a tool the agent does not have, want it absent", key, v.AsString())
		}
	}
	if s.Status.Code != codes.Error || s.Status.Description != wantToolError {
		t.Errorf("status = %v %q, want %v %q", s.Status.Code, s.Status.Description, codes.Error, wantToolError)
	}
	for _, span := range run.spans {
		if where := spanLeaks(span, toolNameCanary); len(where) > 0 {
			t.Errorf("requested tool name leaked into span %q at %v with capture off", span.Name, where)
		}
	}
	labels := run.toolMetricLabels(t)
	assertToolLabel(t, labels, "component.name", wantUnknownTool)
	for _, l := range labels {
		if strings.Contains(l, toolNameCanary) {
			t.Errorf("requested tool name leaked into metric labels %v with capture off", labels)
		}
	}
}

func TestUnregisteredToolCallKeepsTheRequestedNameOnTheSpanWhenCaptureIsOn(t *testing.T) {
	run := dispatchForToolTelemetry(t, true, llm.ToolCall{ID: "call-u", Name: toolNameCanary, Arguments: `{}`}, nil)

	s := run.toolSpan(t)
	if want := "execute_tool " + toolNameCanary; s.Name != want {
		t.Errorf("span name = %q, want %q", s.Name, want)
	}
	if got := toolSpanAttrs(s)["gen_ai.tool.name"].AsString(); got != toolNameCanary {
		t.Errorf("gen_ai.tool.name = %q, want %q", got, toolNameCanary)
	}
	assertToolLabel(t, run.toolMetricLabels(t), "component.name", wantUnknownTool)
}

func TestRegisteredToolCallKeepsItsNameWhenCaptureIsOff(t *testing.T) {
	run := dispatchForToolTelemetry(t, false, llm.ToolCall{ID: "call-r", Name: "echo", Arguments: `{}`}, func(h *toolStatusHarness) {
		h.registerTool(t, "echo", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
			return tool.OK("done"), nil
		})
	})

	s := run.toolSpan(t)
	if s.Name != "execute_tool echo" {
		t.Errorf("span name = %q, want %q", s.Name, "execute_tool echo")
	}
	if got := toolSpanAttrs(s)["gen_ai.tool.name"].AsString(); got != "echo" {
		t.Errorf("gen_ai.tool.name = %q, want %q", got, "echo")
	}
	if got := toolSpanAttrs(s)[tracing.AttrSAMToolKind].AsString(); got != string(tool.KindBuiltin) {
		t.Errorf("sam.tool.kind = %q, want %q", got, tool.KindBuiltin)
	}
	assertToolLabel(t, run.toolMetricLabels(t), "component.name", "echo")
}

func TestRegisteredToolCallCarriesItsRecordedCategory(t *testing.T) {
	run := dispatchForToolTelemetry(t, false, llm.ToolCall{ID: "call-c", Name: "send_email", Arguments: `{}`}, func(h *toolStatusHarness) {
		h.registerTool(t, "send_email", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
			return tool.OK("sent"), nil
		})
		h.agent.RecordToolProvenance("send_email", ToolProvenance{Category: taxonomy.ToolCategoryConnector})
	})

	if got := toolSpanAttrs(run.toolSpan(t))[tracing.AttrSAMToolCategory].AsString(); got != taxonomy.ToolCategoryConnector {
		t.Errorf("sam.tool.category = %q, want %q", got, taxonomy.ToolCategoryConnector)
	}
}

func TestReplayToolSpanNamesAnUnregisteredToolByCaptureSetting(t *testing.T) {
	cases := []struct {
		name           string
		captureContent bool
		wantSpan       string
	}{
		{"capture off", false, "execute_tool unknown_tool"},
		{"capture on", true, "execute_tool " + toolNameCanary},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			tracing.SetContentCapture(tc.captureContent, 0)
			agent, _, _ := newTestAgent()
			state := newTestTaskState(agent)
			_, end := agent.startReplayToolSpan(t.Context(), state, &PendingToolCall{ToolName: toolNameCanary, ToolCallID: "call-r"})
			end(tool.OK("done"), nil)

			spans := exp.GetSpans()
			if len(spans) != 1 || spans[0].Name != tc.wantSpan {
				t.Fatalf("spans = %v, want one named %q", spans.Snapshots(), tc.wantSpan)
			}
			if !tc.captureContent {
				if where := spanLeaks(spans[0], toolNameCanary); len(where) > 0 {
					t.Errorf("requested tool name leaked at %v with capture off", where)
				}
			}
		})
	}
}

func TestToolErrorCodeOutsideTheTaxonomyBecomesToolErrorWhenCaptureIsOff(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.Error("refused", tool.WithErrorCode(errorCodeCanary)), nil)

	spans := exp.GetSpans()
	checkNoErrorTextLeak(t, spans)
	if where := spanLeaks(spans[0], errorCodeCanary); len(where) > 0 {
		t.Errorf("tool-defined error code leaked at %v with capture off", where)
	}
	if got := toolSpanAttrs(spans[0])[tracing.AttrErrorType].AsString(); got != wantToolError {
		t.Errorf("error.type = %q, want %q", got, wantToolError)
	}
	if spans[0].Status.Description != wantToolError {
		t.Errorf("status description = %q, want %q", spans[0].Status.Description, wantToolError)
	}
}

func TestToolErrorCodeFromTheTaxonomyIsKeptWhenCaptureIsOff(t *testing.T) {
	for _, code := range []string{
		"AUTH_REQUIRED",
		"DISPATCH_TIMEOUT",
		"HIL_DENIED",
		"TOOL_TIMEOUT",
		"RATE_LIMITED",
	} {
		t.Run(code, func(t *testing.T) {
			exp := installToolTestTracer(t)
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			end(tool.Error("refused", tool.WithErrorCode(code)), nil)

			s := exp.GetSpans()[0]
			if got := toolSpanAttrs(s)[tracing.AttrErrorType].AsString(); got != code {
				t.Errorf("error.type = %q, want %q", got, code)
			}
			if s.Status.Description != code {
				t.Errorf("status description = %q, want %q", s.Status.Description, code)
			}
		})
	}
}

func TestToolErrorCodeOutsideTheTaxonomyIsKeptWhenCaptureIsOn(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.Error("refused", tool.WithErrorCode(errorCodeCanary)), nil)

	s := exp.GetSpans()[0]
	if got := toolSpanAttrs(s)[tracing.AttrErrorType].AsString(); got != errorCodeCanary {
		t.Errorf("error.type = %q, want %q", got, errorCodeCanary)
	}
	if s.Status.Description != "refused" {
		t.Errorf("status description = %q, want %q", s.Status.Description, "refused")
	}
}

func TestReplayToolSpanCarriesTheRecordedCategory(t *testing.T) {
	exp := installToolTestTracer(t)
	agent, _, _ := newTestAgent()
	if err := agent.Tools().Register(&testBuiltinTool{name: "pdf_ops", description: "stub"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	agent.RecordToolProvenance("pdf_ops", ToolProvenance{Category: taxonomy.ToolCategoryBuiltin})
	_, end := agent.startReplayToolSpan(t.Context(), newTestTaskState(agent), &PendingToolCall{ToolName: "pdf_ops", ToolCallID: "call-r"})
	end(tool.OK("done"), nil)

	if got := toolSpanAttrs(exp.GetSpans()[0])[tracing.AttrSAMToolCategory].AsString(); got != taxonomy.ToolCategoryBuiltin {
		t.Errorf("sam.tool.category = %q, want %q", got, taxonomy.ToolCategoryBuiltin)
	}
}
