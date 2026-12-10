// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tooltrace_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tooltrace"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type kindedTool struct {
	tool.Tool
	kind tool.Kind
}

func (k kindedTool) ToolKind() tool.Kind { return k.kind }

func attrs(s tracetest.SpanStub) map[string]attribute.Value {
	m := map[string]attribute.Value{}
	for _, kv := range s.Attributes {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func requireStrAttr(t *testing.T, a map[string]attribute.Value, key, want string) {
	t.Helper()
	if got := a[key].AsString(); got != want {
		t.Fatalf("attribute %q = %q, want %q", key, got, want)
	}
}

func requireSpanCount(t *testing.T, spans tracetest.SpanStubs, want int) {
	t.Helper()
	if len(spans) != want {
		t.Fatalf("len(spans) = %d, want %d: %+v", len(spans), want, spans)
	}
}

func requireNoAttr(t *testing.T, a map[string]attribute.Value, key string) {
	t.Helper()
	if v, ok := a[key]; ok {
		t.Fatalf("attribute %q = %v, want it absent", key, v)
	}
}

func TestStartEnd_SetsAttributesAndContent(t *testing.T) {
	exp := tracingtest.Install(t)

	ctx, end := tooltrace.Start(context.Background(), "web_search", kindedTool{kind: tool.KindMCP}, "", "call-1", func() string { return `{"q":"go"}` })
	if !oteltrace.SpanContextFromContext(ctx).IsValid() {
		t.Fatalf("Start returned a context without a valid span context")
	}
	end(&tool.Result{Status: tool.StatusSuccess, Data: map[string]any{"hits": 3}}, nil)

	spans := exp.GetSpans()
	requireSpanCount(t, spans, 1)
	if got, want := spans[0].Name, "execute_tool web_search"; got != want {
		t.Fatalf("span name = %q, want %q", got, want)
	}
	a := attrs(spans[0])
	requireStrAttr(t, a, "gen_ai.operation.name", "execute_tool")
	requireStrAttr(t, a, "gen_ai.tool.name", "web_search")
	requireStrAttr(t, a, "gen_ai.tool.call.id", "call-1")
	requireStrAttr(t, a, "gen_ai.tool.type", "extension")
	requireStrAttr(t, a, "sam.tool.kind", string(tool.KindMCP))
	requireStrAttr(t, a, "input.value", `{"q":"go"}`)
	var gotOutput any
	if err := json.Unmarshal([]byte(a["output.value"].AsString()), &gotOutput); err != nil {
		t.Fatalf("output.value %q is not valid JSON: %v", a["output.value"].AsString(), err)
	}
	if diff := cmp.Diff(map[string]any{"hits": float64(3)}, gotOutput); diff != "" {
		t.Fatalf("output.value mismatch (-want +got):\n%s", diff)
	}
}

func TestStart_CaptureOffRecordsNoContentAndHidesUnregisteredName(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)
	called := false

	_, end := tooltrace.Start(context.Background(), "secret_tool", nil, "", "c", func() string { called = true; return "x" })
	end(&tool.Result{Status: tool.StatusSuccess, Data: map[string]any{"o": 1}}, nil)

	if called {
		t.Fatalf("args were evaluated with capture off, want them not evaluated")
	}
	spans := exp.GetSpans()
	requireSpanCount(t, spans, 1)
	if got, want := spans[0].Name, "execute_tool unknown_tool"; got != want {
		t.Fatalf("span name = %q, want %q", got, want)
	}
	a := attrs(spans[0])
	requireNoAttr(t, a, "input.value")
	requireNoAttr(t, a, "output.value")
	requireNoAttr(t, a, "gen_ai.tool.type")
}

func TestEnd_IsIdempotent(t *testing.T) {
	exp := tracingtest.Install(t)

	_, end := tooltrace.Start(context.Background(), "t", nil, "", "c", func() string { return "" })
	end(&tool.Result{Status: tool.StatusSuccess}, nil)
	end(nil, errors.New("late"))

	spans := exp.GetSpans()
	requireSpanCount(t, spans, 1)
	if got, want := spans[0].Status.Code, codes.Unset; got != want {
		t.Fatalf("status code = %v, want %v", got, want)
	}
}

func TestEnd_ErrorPaths(t *testing.T) {
	tests := []struct {
		name     string
		result   *tool.Result
		err      error
		wantType string
	}{
		{"dispatch error", nil, errors.New("boom"), tool.ClassifyDispatchError(errors.New("boom"))},
		{"error status", &tool.Result{Status: tool.StatusError, Message: "bad"}, nil, "tool_error"},
		{"failed with validation", &tool.Result{Status: tool.StatusFailed, ValidationError: "v"}, nil, "validation_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			_, end := tooltrace.Start(context.Background(), "t", nil, "", "c", func() string { return "" })
			end(tc.result, tc.err)

			spans := exp.GetSpans()
			requireSpanCount(t, spans, 1)
			if got, want := spans[0].Status.Code, codes.Error; got != want {
				t.Fatalf("status code = %v, want %v", got, want)
			}
			requireStrAttr(t, attrs(spans[0]), "error.type", tc.wantType)
		})
	}
}

func TestSpanName(t *testing.T) {
	tracingtest.Install(t)
	if got, want := tooltrace.SpanName("x", true), "x"; got != want {
		t.Fatalf("SpanName(x, true) = %q, want %q", got, want)
	}
	if got, want := tooltrace.SpanName("x", false), "x"; got != want {
		t.Fatalf("SpanName(x, false) = %q, want %q", got, want)
	}
	tracing.SetContentCapture(false, 0)
	if got, want := tooltrace.SpanName("x", true), "x"; got != want {
		t.Fatalf("SpanName(x, true) with capture off = %q, want %q", got, want)
	}
	if got, want := tooltrace.SpanName("x", false), tooltrace.UnknownToolName; got != want {
		t.Fatalf("SpanName(x, false) with capture off = %q, want %q", got, want)
	}
}

func TestKindAttributes(t *testing.T) {
	t.Parallel()
	if got := tooltrace.KindAttributes("something_new"); got != nil {
		t.Fatalf("KindAttributes(something_new) = %v, want nil", got)
	}
	if got := tooltrace.KindAttributes(tool.KindBuiltin); len(got) != 2 {
		t.Fatalf("len(KindAttributes(builtin)) = %d, want 2: %v", len(got), got)
	}
}

func TestErrorType(t *testing.T) {
	t.Parallel()
	withDetail := func(errorCode, detailCode string) *tool.Result {
		return &tool.Result{Status: tool.StatusError, ErrorCode: errorCode, FailedDetail: &tool.ToolFailedDetail{Code: detailCode}}
	}
	tests := []struct {
		name           string
		result         *tool.Result
		recordsContent bool
		want           string
	}{
		{"no code", &tool.Result{}, false, "tool_error"},
		{"validation failure", &tool.Result{ValidationError: "v"}, false, "validation_error"},
		{"known detail code", withDetail("", "SANDBOX_TIMEOUT"), false, "SANDBOX_TIMEOUT"},
		{"unknown detail code with capture off", withDetail("", "CUSTOM_REMOTE_CODE"), false, "tool_error"},
		{"unknown detail code with capture on", withDetail("", "CUSTOM_REMOTE_CODE"), true, "CUSTOM_REMOTE_CODE"},
		{"error code wins over the detail code", withDetail("TOOL_NOT_FOUND", "SANDBOX_TIMEOUT"), false, "TOOL_NOT_FOUND"},
		{"empty detail code", withDetail("", ""), false, "tool_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tooltrace.ErrorType(tc.result, tc.recordsContent); got != tc.want {
				t.Fatalf("ErrorType(%+v, %v) = %q, want %q", tc.result, tc.recordsContent, got, tc.want)
			}
		})
	}
}

func TestCategoryAttributes(t *testing.T) {
	t.Parallel()
	if got := tooltrace.CategoryAttributes(""); got != nil {
		t.Fatalf("CategoryAttributes() = %v, want nil", got)
	}
	want := []attribute.KeyValue{attribute.String(tracing.AttrSAMToolCategory, "builtin")}
	sameKeyValue := cmp.Comparer(func(x, y attribute.KeyValue) bool { return x == y })
	if diff := cmp.Diff(want, tooltrace.CategoryAttributes("builtin"), sameKeyValue); diff != "" {
		t.Fatalf("CategoryAttributes(builtin) mismatch (-want +got):\n%s", diff)
	}
}

func TestEndFinish_ForwardsToTheEndAndIgnoresANilEnd(t *testing.T) {
	t.Parallel()
	tooltrace.End(nil).Finish(nil, errors.New("refused"))

	result := &tool.Result{}
	dispatchErr := errors.New("dispatch failed")
	var gotResult *tool.Result
	var gotErr error
	tooltrace.End(func(r *tool.Result, err error) { gotResult, gotErr = r, err }).Finish(result, dispatchErr)
	if gotResult != result {
		t.Fatalf("Finish forwarded result %p, want the same pointer %p", gotResult, result)
	}
	if gotErr != dispatchErr {
		t.Fatalf("Finish forwarded error %v, want the same error %v", gotErr, dispatchErr)
	}
}

func TestStart_SetsTheCategoryOnlyForARegisteredTool(t *testing.T) {
	tests := []struct {
		name       string
		registered tool.Tool
		category   string
		want       string
	}{
		{"registered with a category", kindedTool{kind: tool.KindFunction}, "connector", "connector"},
		{"registered without a category", kindedTool{kind: tool.KindFunction}, "", ""},
		{"unregistered with a category", nil, "custom", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			_, end := tooltrace.Start(context.Background(), "t", tc.registered, tc.category, "c", func() string { return "" })
			end(&tool.Result{Status: tool.StatusSuccess}, nil)

			got, ok := attrs(exp.GetSpans()[0])[tracing.AttrSAMToolCategory]
			if wantOK := tc.want != ""; ok != wantOK {
				t.Fatalf("category attribute present = %v, want %v", ok, wantOK)
			}
			if got.AsString() != tc.want {
				t.Fatalf("category attribute = %q, want %q", got.AsString(), tc.want)
			}
		})
	}
}

func TestResultMessage(t *testing.T) {
	t.Parallel()
	if got := tooltrace.ResultMessage(nil); got != "" {
		t.Fatalf("ResultMessage(nil) = %q, want empty", got)
	}
	if got, want := tooltrace.ResultMessage(&tool.Result{Message: "m", Data: map[string]any{"k": "v"}}), "m"; got != want {
		t.Fatalf("ResultMessage with message = %q, want %q", got, want)
	}
	if got, want := tooltrace.ResultMessage(&tool.Result{Data: map[string]any{"k": "v"}}), "map[k:v]"; got != want {
		t.Fatalf("ResultMessage without message = %q, want %q", got, want)
	}
}
