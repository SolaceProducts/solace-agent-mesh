// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth/toolauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func installToolTestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp)))
	counting := tracingtest.CountEnds(tp)
	t.Cleanup(tracing.Install(counting))
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		_ = tp.Shutdown(context.Background())
		require.Zero(t, counting.SpansEndedMoreThanOnce(), "a span was ended more than once")
	})
	return exp
}

func toolSpanAttrs(s tracetest.SpanStub) map[string]attribute.Value {
	m := map[string]attribute.Value{}
	for _, kv := range s.Attributes {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func TestStartToolSpan_SetsAttributesAndPassesSpanContext(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)

	ctx, end := startToolSpan(t.Context(), "web_search", &testBuiltinTool{}, "", "call-1", `{"q":"go"}`)
	require.True(t, oteltrace.SpanContextFromContext(ctx).IsValid(), "Dispatch must receive a ctx carrying the tool span")
	end(&tool.Result{Status: tool.StatusSuccess, Data: map[string]any{"hits": 3}}, nil)

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "execute_tool web_search", spans[0].Name)
	a := toolSpanAttrs(spans[0])
	require.Equal(t, "execute_tool", a["gen_ai.operation.name"].AsString())
	require.Equal(t, "web_search", a["gen_ai.tool.name"].AsString())
	require.Equal(t, "call-1", a["gen_ai.tool.call.id"].AsString())
	require.Equal(t, "function", a["gen_ai.tool.type"].AsString())
	require.Equal(t, "builtin", a["sam.tool.kind"].AsString())
	require.NotContains(t, a, tracing.AttrLSSpanKind, "the LangSmith span kind comes from the LangSmith processor, not the call site")
	require.Equal(t, `{"q":"go"}`, a[tracing.AttrInputValue].AsString())
	require.JSONEq(t, `{"hits":3}`, a[tracing.AttrOutputValue].AsString())
	require.NotEqual(t, codes.Error, spans[0].Status.Code)
}

type kindedTestTool struct {
	testBuiltinTool
	kind tool.Kind
}

func (k *kindedTestTool) ToolKind() tool.Kind { return k.kind }

func TestStartToolSpan_ToolTypeFollowsTheSemconvValuesAndKindKeepsSAMsDetail(t *testing.T) {
	cases := []struct {
		registered tool.Tool
		wantType   string
		wantKind   string
	}{
		{&testBuiltinTool{}, "function", "builtin"},
		{&kindedTestTool{kind: tool.KindFunction}, "function", "function"},
		{&kindedTestTool{kind: tool.KindMCP}, "extension", "mcp"},
		{&kindedTestTool{kind: tool.KindOpenAPI}, "extension", "openapi"},
		{&peerAgentTool{peerName: "helper"}, "extension", "peer_agent"},
		{&workflowAgentTool{peerName: "flow"}, "extension", "workflow"},
	}
	for _, tc := range cases {
		t.Run(tc.wantKind, func(t *testing.T) {
			exp := installToolTestTracer(t)
			_, end := startToolSpan(t.Context(), "t", tc.registered, "", "c", "{}")
			end(tool.OK("done"), nil)

			a := toolSpanAttrs(exp.GetSpans()[0])
			require.Equal(t, tc.wantType, a[tracing.AttrGenAIToolType].AsString())
			require.Equal(t, tc.wantKind, a[tracing.AttrSAMToolKind].AsString())
		})
	}
}

func TestStartToolSpan_UnknownKindAddsNoToolType(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &kindedTestTool{kind: "something_new"}, "", "c", "{}")
	end(tool.OK("done"), nil)

	a := toolSpanAttrs(exp.GetSpans()[0])
	require.NotContains(t, a, tracing.AttrGenAIToolType)
	require.NotContains(t, a, tracing.AttrSAMToolKind)
}

func TestStartToolSpan_CategoryRecordsWhereTheToolCameFrom(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "pdf_ops", &kindedTestTool{kind: tool.KindFunction}, taxonomy.ToolCategoryBuiltin, "c", "{}")
	end(tool.OK("done"), nil)

	a := toolSpanAttrs(exp.GetSpans()[0])
	require.Equal(t, "function", a[tracing.AttrSAMToolKind].AsString())
	require.Equal(t, "builtin", a[tracing.AttrSAMToolCategory].AsString())
}

func TestStartToolSpan_UnclassifiedToolHasNoCategory(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.OK("done"), nil)

	require.NotContains(t, toolSpanAttrs(exp.GetSpans()[0]), tracing.AttrSAMToolCategory)
}

func TestStartToolSpan_UnregisteredToolHasNoCategory(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", nil, taxonomy.ToolCategoryCustom, "c", "{}")
	end(tool.OK("done"), nil)

	require.NotContains(t, toolSpanAttrs(exp.GetSpans()[0]), tracing.AttrSAMToolCategory)
}

func TestStartToolSpan_OmitsContentWhenCaptureOff(t *testing.T) {
	exp := installToolTestTracer(t)

	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", `{"secret":1}`)
	end(&tool.Result{Status: tool.StatusSuccess, Message: "done"}, nil)

	a := toolSpanAttrs(exp.GetSpans()[0])
	require.NotContains(t, a, tracing.AttrInputValue)
	require.NotContains(t, a, tracing.AttrOutputValue)
}

func TestStartToolSpan_ErrorStatuses(t *testing.T) {
	tests := []struct {
		name    string
		result  *tool.Result
		err     error
		wantMsg string
	}{
		{"dispatch error", nil, errors.New("boom"), "boom"},
		{"error result", tool.Error("bad input"), nil, "bad input"},
		{"failed result", &tool.Result{Status: tool.StatusFailed, Message: "crashed"}, nil, "crashed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			tracing.SetContentCapture(true, 0)
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			end(tc.result, tc.err)

			s := exp.GetSpans()[0]
			require.Equal(t, codes.Error, s.Status.Code)
			require.Equal(t, tc.wantMsg, s.Status.Description)
		})
	}
}

func TestStartToolSpan_ErrorTypeIsLowCardinality(t *testing.T) {
	tests := []struct {
		name        string
		result      *tool.Result
		err         error
		wantType    string
		wantMessage string
	}{
		{"dispatch error", nil, errors.New("boom"), "internal", "boom"},
		{"cancelled dispatch", nil, context.Canceled, "canceled", "context canceled"},
		{"timed out dispatch", nil, context.DeadlineExceeded, "timeout", "context deadline exceeded"},
		{"error result", tool.Error("bad input"), nil, "tool_error", "bad input"},
		{"error result with a code", tool.Error("denied", tool.WithErrorCode("AUTH_REQUIRED")), nil, "AUTH_REQUIRED", "denied"},
		{"code without a message", &tool.Result{Status: tool.StatusError, ErrorCode: "AUTH_REQUIRED"}, nil, "AUTH_REQUIRED", "AUTH_REQUIRED"},
		{"an author-controlled code with spaces", &tool.Result{Status: tool.StatusError, ErrorCode: "user 42 not found"}, nil, "tool_error", "tool_error"},
		{"an over-long code", &tool.Result{Status: tool.StatusError, ErrorCode: strings.Repeat("A", 65)}, nil, "tool_error", "tool_error"},
		{"a code at the length limit", &tool.Result{Status: tool.StatusError, ErrorCode: strings.Repeat("A", 64)}, nil, strings.Repeat("A", 64), strings.Repeat("A", 64)},
		{"validation failure", tool.ValidationErr("missing required argument secret-arg-hint"), nil, "validation_error", "validation_error"},
		{"failed result", &tool.Result{Status: tool.StatusFailed}, nil, "tool_error", "tool_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			tracing.SetContentCapture(true, 0)
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			end(tc.result, tc.err)

			s := exp.GetSpans()[0]
			require.Equal(t, codes.Error, s.Status.Code)
			require.Equal(t, tc.wantMessage, s.Status.Description)
			require.Equal(t, tc.wantType, toolSpanAttrs(s)[tracing.AttrErrorType].AsString())
			require.NotContains(t, s.Status.Description, "secret-arg-hint")
		})
	}
}

func TestStartToolSpan_ErrorTypeFallsBackToTheFailedDetailCode(t *testing.T) {
	withDetail := func(errorCode, detailCode string) *tool.Result {
		r := tool.Error("remote tool refused", tool.WithErrorCode(errorCode))
		r.FailedDetail = &tool.ToolFailedDetail{Code: detailCode, Message: "detail"}
		return r
	}
	tests := []struct {
		name           string
		captureContent bool
		result         *tool.Result
		wantType       string
		wantMessage    string
	}{
		{"known code with capture off", false, withDetail("", "SANDBOX_TIMEOUT"), "SANDBOX_TIMEOUT", "SANDBOX_TIMEOUT"},
		{"known code with capture on", true, withDetail("", "VOLUME_LOCKED"), "VOLUME_LOCKED", "remote tool refused"},
		{"unknown code with capture off", false, withDetail("", errorCodeCanary), wantToolError, wantToolError},
		{"unknown code with capture on", true, withDetail("", errorCodeCanary), errorCodeCanary, "remote tool refused"},
		{"invalid code with capture on", true, withDetail("", "user 42 not found"), wantToolError, "remote tool refused"},
		{"error code wins over the detail code", false, withDetail("TOOL_NOT_FOUND", "SANDBOX_TIMEOUT"), "TOOL_NOT_FOUND", "TOOL_NOT_FOUND"},
		{"unknown error code still wins with capture on", true, withDetail(errorCodeCanary, "SANDBOX_TIMEOUT"), errorCodeCanary, "remote tool refused"},
		{"unknown error code hides a known detail code with capture off", false, withDetail(errorCodeCanary, "SANDBOX_TIMEOUT"), wantToolError, wantToolError},
		{"empty detail code", false, withDetail("", ""), wantToolError, wantToolError},
		{"process failure keeps TOOL_FAILED with capture off", false, tool.Failed("remote tool refused", &tool.ToolFailedDetail{Code: "TOOL_TIMEOUT"}), tool.ErrorCodeToolFailed, tool.ErrorCodeToolFailed},
		{"process failure keeps TOOL_FAILED with capture on", true, tool.Failed("remote tool refused", &tool.ToolFailedDetail{Code: "TOOL_TIMEOUT"}), tool.ErrorCodeToolFailed, "remote tool refused"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			tracing.SetContentCapture(tc.captureContent, 0)
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			end(tc.result, nil)

			s := exp.GetSpans()[0]
			require.Equal(t, codes.Error, s.Status.Code)
			require.Equal(t, tc.wantType, toolSpanAttrs(s)[tracing.AttrErrorType].AsString())
			require.Equal(t, tc.wantMessage, s.Status.Description)
			if !tc.captureContent {
				require.Empty(t, spanLeaks(s, errorCodeCanary), "a code outside the taxonomy leaked with capture off")
			}
		})
	}
}

func TestStartToolSpan_SuccessCarriesNoErrorType(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.OK("fine"), nil)

	require.NotContains(t, toolSpanAttrs(exp.GetSpans()[0]), tracing.AttrErrorType)
}

func TestStartToolSpan_MarksAPendingAuthResult(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(toolauth.NewPendingAuthResult("c", map[string]any{"q": "x"}, "key"), nil)

	s := exp.GetSpans()[0]
	require.True(t, toolSpanAttrs(s)[tracing.AttrSAMToolPendingAuth].AsBool())
	require.Equal(t, codes.Unset, s.Status.Code)
}

func TestStartToolSpan_OtherPendingResultsAreNotMarkedPendingAuth(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.Pending("waiting for approval"), nil)

	require.NotContains(t, toolSpanAttrs(exp.GetSpans()[0]), tracing.AttrSAMToolPendingAuth)
}

func TestStartToolSpan_EndIsIdempotent(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(tool.Error("first"), nil)
	end(&tool.Result{Status: tool.StatusSuccess}, nil)

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "first", spans[0].Status.Description)
}

func TestWrapPendingDelivery_EndsSpanOnlyWhenDelivered(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)

	var delivered *tool.Result
	pending := tool.Pending("waiting for peer")
	pending.OnDelivery = func(deliver func(*tool.Result)) {
		deliver(&tool.Result{Status: tool.StatusSuccess, Message: "peer says hi"})
	}
	_, end := startToolSpan(t.Context(), "peer_agent", &testBuiltinTool{}, "", "call-9", `{"task":"x"}`)

	require.True(t, wrapPendingDelivery(pending, end))
	require.Empty(t, exp.GetSpans(), "the span must stay open while the result is pending")

	pending.OnDelivery(func(r *tool.Result) {
		require.Len(t, exp.GetSpans(), 1, "the span must already be ended when the original deliver (which resumes the turn) runs")
		delivered = r
	})

	require.Equal(t, "peer says hi", delivered.Message, "the original deliver must receive the final result")
	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "peer says hi", toolSpanAttrs(spans[0])[tracing.AttrOutputValue].AsString())
}

func TestWrapPendingDelivery_DeliveredErrorMarksSpan(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)
	pending := tool.Pending("waiting")
	pending.OnDelivery = func(deliver func(*tool.Result)) { deliver(tool.Error("peer timed out")) }
	_, end := startToolSpan(t.Context(), "peer_agent", &testBuiltinTool{}, "", "c", "{}")
	require.True(t, wrapPendingDelivery(pending, end))

	pending.OnDelivery(func(*tool.Result) {})

	s := exp.GetSpans()[0]
	require.Equal(t, codes.Error, s.Status.Code)
	require.Equal(t, "peer timed out", s.Status.Description)
}

func TestWrapPendingDelivery_NoOnDeliveryLeavesResultAlone(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")

	require.False(t, wrapPendingDelivery(tool.Pending("hil approval"), end))
	require.False(t, wrapPendingDelivery(nil, end))
	require.Empty(t, exp.GetSpans())
}

func TestFinishToolSpan_TruncatesErrorText(t *testing.T) {
	want := strings.Repeat("x", 10) + "…[truncated]"

	for name, run := range map[string]func(end func(*tool.Result, error)){
		"dispatch error": func(end func(*tool.Result, error)) { end(nil, errors.New(strings.Repeat("x", 100))) },
		"error result":   func(end func(*tool.Result, error)) { end(tool.Error(strings.Repeat("x", 100)), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			tracing.SetContentCapture(true, 10)
			t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			run(end)

			s := exp.GetSpans()[0]
			require.Equal(t, want, s.Status.Description)
			for _, ev := range s.Events {
				for _, kv := range ev.Attributes {
					if kv.Key == "exception.message" {
						require.Equal(t, want, kv.Value.AsString())
					}
				}
			}
		})
	}
}

func TestArtifactSaveSpan_RecordsTheSavedArtifact(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)

	_, end := startArtifactSaveSpan(t.Context(), "sales.csv", "text/csv", "Monthly sales")
	end(&artifactCreationRecord{Filename: "sales.csv", Version: 2, Status: "success"})

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, "execute_tool save_artifact", spans[0].Name)
	a := toolSpanAttrs(spans[0])
	require.Equal(t, "save_artifact", a["gen_ai.tool.name"].AsString())
	require.Equal(t, "function", a["gen_ai.tool.type"].AsString())
	require.Equal(t, "builtin", a["sam.tool.kind"].AsString())
	require.Equal(t, "builtin", a["sam.tool.category"].AsString())
	require.Equal(t, "sales.csv", a["sam.artifact.filename"].AsString())
	require.JSONEq(t, `{"filename":"sales.csv","mime_type":"text/csv","description":"Monthly sales"}`, a[tracing.AttrInputValue].AsString())
	require.JSONEq(t, `{"status":"success","filename":"sales.csv","version":2}`, a[tracing.AttrOutputValue].AsString())
	require.Equal(t, codes.Unset, spans[0].Status.Code)
}

func TestArtifactSaveSpan_MarksAFailedSaveAsAnError(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)

	_, end := startArtifactSaveSpan(t.Context(), "report.bin", "application/octet-stream", "")
	end(&artifactCreationRecord{Filename: "report.bin", Status: "error", ErrorMsg: "Cannot save_artifact for non-text MIME type"})

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, codes.Error, spans[0].Status.Code)
	require.Equal(t, "Cannot save_artifact for non-text MIME type", spans[0].Status.Description)
	require.JSONEq(t, `{"status":"error","filename":"report.bin","version":0,"error":"Cannot save_artifact for non-text MIME type"}`,
		toolSpanAttrs(spans[0])[tracing.AttrOutputValue].AsString())
}

func TestArtifactSaveSpan_OmitsContentWhenCaptureOff(t *testing.T) {
	exp := installToolTestTracer(t)

	_, end := startArtifactSaveSpan(t.Context(), "sales.csv", "text/csv", "Monthly sales")
	end(&artifactCreationRecord{Filename: "sales.csv", Version: 2, Status: "success"})

	a := toolSpanAttrs(exp.GetSpans()[0])
	require.NotContains(t, a, tracing.AttrInputValue)
	require.NotContains(t, a, tracing.AttrOutputValue)
	require.NotContains(t, a, "sam.artifact.filename")
}

func TestArtifactSaveSpan_EndsWhenNothingWasSaved(t *testing.T) {
	exp := installToolTestTracer(t)

	_, end := startArtifactSaveSpan(t.Context(), "notes.md", "text/markdown", "")
	end(nil)
	end(nil)

	spans := exp.GetSpans()
	require.Len(t, spans, 1)
	require.Equal(t, codes.Unset, spans[0].Status.Code)
	_, hasInput := toolSpanAttrs(spans[0])[tracing.AttrInputValue]
	require.False(t, hasInput, "content must not be captured when capture is off")
}

func TestPanickingToolEndsItsSpanWithAnErrorAndStillSurfacesThePanic(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		panic("tool blew up")
	})
	state := newTestTaskState(agent)
	pca := defaultPauseCallArgs(agent, state)

	results, paused := agent.dispatchToolCallsMayPause(t.Context(), state, singleCall("stubtool", "call-boom", "{}"),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger)

	require.False(t, paused)
	require.Len(t, results, 1)
	require.Contains(t, results[0].Message, "panic: tool blew up")
	var toolSpans []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.Name == "execute_tool stubtool" {
			toolSpans = append(toolSpans, s)
		}
	}
	require.Len(t, toolSpans, 1, "the panicking tool's span must be ended")
	require.Equal(t, codes.Error, toolSpans[0].Status.Code)
	require.Contains(t, toolSpans[0].Status.Description, "tool blew up")
}
