// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func installTestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(exp), true)),
	)
	counting := tracingtest.CountEnds(tp)
	t.Cleanup(tracing.Install(counting))
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		_ = tp.Shutdown(context.Background())
		if n := counting.SpansEndedMoreThanOnce(); n != 0 {
			t.Errorf("%d spans were ended more than once", n)
		}
	})
	return exp
}

func parentCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, _ := tracing.Tracer().Start(t.Context(), "parent")
	return ctx
}

func spanAttrs(s tracetest.SpanStub) map[string]attribute.Value {
	m := make(map[string]attribute.Value, len(s.Attributes))
	for _, kv := range s.Attributes {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func onlySpan(t *testing.T, exp *tracetest.InMemoryExporter) tracetest.SpanStub {
	t.Helper()
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want exactly 1: %+v", len(spans), spans)
	}
	return spans[0]
}

func TestChatCompletion_StartsLLMSpanWithUsageAndModel(t *testing.T) {
	exp := installTestTracer(t)
	stub := &stubClient{resp: &llm.ChatResponse{
		Content:      "hello",
		Model:        "claude-sonnet-4-5-20250929",
		FinishReason: "stop",
		Usage: &llm.Usage{
			PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120,
			CachedTokens: 40, CacheWriteTokens: 10,
		},
	}}
	wrapped := NewInstrumentedLLMClient(stub, "claude-sonnet")

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatalf("ChatCompletion: %v", err)
	}

	s := onlySpan(t, exp)
	if s.Name != "chat claude-sonnet" {
		t.Errorf("span name = %q, want %q", s.Name, "chat claude-sonnet")
	}
	a := spanAttrs(s)
	wantStr := map[string]string{
		"gen_ai.operation.name": "chat",
		"gen_ai.request.model":  "claude-sonnet",
		"gen_ai.response.model": "claude-sonnet-4-5-20250929",
		tracing.AttrLSSpanKind:  tracing.KindLLM,
	}
	for k, want := range wantStr {
		if got := a[k].AsString(); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	wantInt := map[string]int64{
		"gen_ai.usage.input_tokens":                100,
		"gen_ai.usage.output_tokens":               20,
		"gen_ai.usage.total_tokens":                120,
		"gen_ai.usage.cache_read.input_tokens":     30,
		"gen_ai.usage.cache_creation.input_tokens": 10,
		"gen_ai.usage.cache_write.input_tokens":    10,
	}
	for k, want := range wantInt {
		if got := a[k].AsInt64(); got != want {
			t.Errorf("%s = %d, want %d", k, got, want)
		}
	}
	if got := a["gen_ai.response.finish_reasons"].AsStringSlice(); len(got) != 1 || got[0] != "stop" {
		t.Errorf("finish_reasons = %v, want [stop]", got)
	}
	if s.Status.Code == codes.Error {
		t.Errorf("status = error, want unset")
	}
}

func TestChatCompletion_RecordsErrorOnSpan(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 0)
	wrapped := NewInstrumentedLLMClient(&errClient{err: errors.New("boom")}, "m")

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err == nil {
		t.Fatal("want error")
	}

	s := onlySpan(t, exp)
	if s.Status.Code != codes.Error || s.Status.Description != "boom" {
		t.Errorf("status = %+v, want Error/boom", s.Status)
	}
	if len(s.Events) == 0 || s.Events[0].Name != "exception" {
		t.Errorf("want an exception event, got %+v", s.Events)
	}
}

func TestChatCompletion_TruncatesErrorText(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 10)
	long := strings.Repeat("x", 100)
	wrapped := NewInstrumentedLLMClient(&errClient{err: errors.New(long)}, "m")

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err == nil {
		t.Fatal("want error")
	}

	s := onlySpan(t, exp)
	want := strings.Repeat("x", 10) + "…[truncated]"
	if s.Status.Description != want {
		t.Errorf("status description = %q, want %q", s.Status.Description, want)
	}
	for _, kv := range s.Events[0].Attributes {
		if kv.Key == "exception.message" && kv.Value.AsString() != want {
			t.Errorf("exception.message = %q, want %q", kv.Value.AsString(), want)
		}
	}
}

func TestChatCompletion_SpendAttributionBecomesSAMAttributesAndMetadata(t *testing.T) {
	exp := installTestTracer(t)
	stub := &stubClient{resp: &llm.ChatResponse{Content: "ok"}}
	wrapped := NewInstrumentedLLMClient(stub, "m")
	req := newReq("", nil)
	req.Spend = &llm.SpendAttribution{
		UserID: "u1", AgentName: "Planner", TaskID: "task-1", TraceID: "trace-1", SessionID: "sess-1",
	}

	if _, err := wrapped.ChatCompletion(parentCtx(t), req); err != nil {
		t.Fatal(err)
	}

	a := spanAttrs(onlySpan(t, exp))
	for k, want := range map[string]string{
		tracing.AttrSAMTaskID:                  "task-1",
		tracing.AttrSAMAgent:                   "Planner",
		tracing.AttrSAMTraceID:                 "trace-1",
		tracing.AttrLSMetaPrefix + "thread_id": "sess-1",
	} {
		if got := a[k].AsString(); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestChatCompletion_ExistingThreadIDWinsOverSpendSession(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{}}, "m")
	req := newReq("", nil)
	req.Spend = &llm.SpendAttribution{SessionID: "sess-1"}
	ctx := tracing.WithMetadata(parentCtx(t), tracing.Metadata{ThreadID: "ctx-1"})

	if _, err := wrapped.ChatCompletion(ctx, req); err != nil {
		t.Fatal(err)
	}

	a := spanAttrs(onlySpan(t, exp))
	if got := a[tracing.AttrLSMetaPrefix+"thread_id"].AsString(); got != "ctx-1" {
		t.Errorf("thread_id = %q, want ctx-1", got)
	}
}

func TestChatCompletion_NilSpendIsFine(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{}}, "m")
	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatal(err)
	}
	onlySpan(t, exp)
}

type errClient struct{ err error }

func (e *errClient) ChatCompletion(context.Context, *llm.ChatRequest) (*llm.ChatResponse, error) {
	return nil, e.err
}

func (e *errClient) ChatCompletionStream(context.Context, *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	return nil, e.err
}

func TestChatCompletion_NoSpanWithoutAParentSpan(t *testing.T) {
	exp := installTestTracer(t)
	rec := installMetrics(t, NewRecordingMetrics())
	stub := &stubClient{resp: &llm.ChatResponse{Content: "ok", Usage: &llm.Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}}}
	wrapped := NewInstrumentedLLMClient(stub, "m")

	resp, err := wrapped.ChatCompletion(t.Context(), newReq("", nil))

	if err != nil || resp.Content != "ok" {
		t.Fatalf("resp = %+v, err = %v", resp, err)
	}
	if n := len(exp.GetSpans()); n != 0 {
		t.Fatalf("got %d spans outside an agent turn, want 0", n)
	}
	if rec.CounterSum("gen_ai.tokens.used") == 0 {
		t.Error("token metrics must still be recorded without a span")
	}
}

func TestChatCompletionStream_NoSpanWithoutAParentSpan(t *testing.T) {
	exp := installTestTracer(t)
	stub := &scriptedStreamClient{chunks: []llm.StreamChunk{{ContentDelta: "hi", FinishReason: "stop"}}}
	wrapped := NewInstrumentedLLMClient(stub, "m")

	ch, err := wrapped.ChatCompletionStream(t.Context(), newReq("", nil))
	if err != nil {
		t.Fatalf("ChatCompletionStream: %v", err)
	}
	for range ch {
	}

	if n := len(exp.GetSpans()); n != 0 {
		t.Fatalf("got %d spans outside an agent turn, want 0", n)
	}
}

func TestChatCompletion_RecordsOneChildSpanUnderAParent(t *testing.T) {
	exp := installTestTracer(t)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{Content: "ok"}}, "m")

	if _, err := wrapped.ChatCompletion(ctx, newReq("", nil)); err != nil {
		t.Fatalf("ChatCompletion: %v", err)
	}
	parent.End()

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want parent and chat", len(spans))
	}
	chat := spans[0]
	if chat.Name != "chat m" || chat.Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("chat span = %q parent %s, want a child of %s", chat.Name, chat.Parent.SpanID(), parent.SpanContext().SpanID())
	}
}

const llmErrorCanary = "CANARY-LLM-ERR-4e9d21"

func TestChatCompletion_ErrorTextStaysOutOfSpansWhenCaptureIsOff(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&errClient{err: errors.New(llmErrorCanary)}, "m")

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err == nil {
		t.Fatal("want error")
	}

	s := onlySpan(t, exp)
	if s.Status.Code != codes.Error || s.Status.Description != "_OTHER" {
		t.Errorf("status = %+v, want Error with the error.type as description", s.Status)
	}
	if got := spanAttrs(s)[tracing.AttrErrorType].AsString(); got != "_OTHER" {
		t.Errorf("error.type = %q, want _OTHER", got)
	}
	if where := spanTextLeaks(s, llmErrorCanary); len(where) > 0 {
		t.Errorf("error text leaked at %v with capture off", where)
	}
}

func spanTextLeaks(s tracetest.SpanStub, marker string) []string {
	var where []string
	for _, kv := range s.Attributes {
		if strings.Contains(kv.Value.String(), marker) {
			where = append(where, "attribute "+string(kv.Key))
		}
	}
	if strings.Contains(s.Status.Description, marker) {
		where = append(where, "status description")
	}
	for _, ev := range s.Events {
		for _, kv := range ev.Attributes {
			if strings.Contains(kv.Value.String(), marker) {
				where = append(where, "event "+ev.Name+" attribute "+string(kv.Key))
			}
		}
	}
	return where
}

func TestChatCompletion_CarriesTheSemconvProviderName(t *testing.T) {
	cases := []struct {
		provider string
		want     string
	}{
		{"openai", "openai"},
		{"anthropic", "anthropic"},
		{"Bedrock", "aws.bedrock"},
		{"bedrock_mantle", "aws.bedrock"},
		{"azure", "azure.ai.openai"},
		{"vertex", "gcp.vertex_ai"},
		{"gemini", "gcp.gemini"},
		{"mistral", "mistral_ai"},
		{"xai", "x_ai"},
		{"ollama", "ollama"},
		{"in-house-gateway", "_OTHER"},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			exp := installTestTracer(t)
			wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{Content: "ok"}}, "m").WithProvider(tc.provider)
			if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
				t.Fatalf("ChatCompletion: %v", err)
			}
			if got := spanAttrs(onlySpan(t, exp))[tracing.AttrGenAIProviderName].AsString(); got != tc.want {
				t.Errorf("%s = %q, want %q", tracing.AttrGenAIProviderName, got, tc.want)
			}
		})
	}
}

func TestChatCompletion_ModelOverrideProviderWinsOverTheBoundProvider(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{Content: "ok"}}, "m").WithProvider("openai")
	override := &llm.BifrostConfig{Provider: "anthropic", Model: "claude"}
	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", override)); err != nil {
		t.Fatalf("ChatCompletion: %v", err)
	}
	if got := spanAttrs(onlySpan(t, exp))[tracing.AttrGenAIProviderName].AsString(); got != "anthropic" {
		t.Errorf("%s = %q, want the override's provider anthropic", tracing.AttrGenAIProviderName, got)
	}
}

func TestChatCompletion_NoProviderNameWhenTheProviderIsUnknown(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{Content: "ok"}}, "m")
	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatalf("ChatCompletion: %v", err)
	}
	if v, ok := spanAttrs(onlySpan(t, exp))[tracing.AttrGenAIProviderName]; ok {
		t.Errorf("%s = %q, want it absent when no provider is bound", tracing.AttrGenAIProviderName, v.AsString())
	}
}
