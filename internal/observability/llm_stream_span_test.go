// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func TestStreamAccumulator_MergesDeltasByIndex(t *testing.T) {
	acc := newStreamAccumulator(true)
	for _, c := range []llm.StreamChunk{
		{ContentDelta: "Let me "},
		{ContentDelta: "check.", Model: "m-1"},
		{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ID: "call-a", Name: "search"}}},
		{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, Name: "search", ArgumentsDelta: `{"q":`}, {Index: 1, ID: "call-b", Name: "fetch", ArgumentsDelta: `{}`}}},
		{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ID: "ignored-later-id", ArgumentsDelta: `"go"}`}}},
		{FinishReason: "tool_calls", Usage: &llm.Usage{PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8}},
		{Usage: &llm.Usage{}},
	} {
		acc.add(c)
	}

	resp := acc.response()
	require.Equal(t, "Let me check.", resp.Content)
	require.Equal(t, "m-1", resp.Model)
	require.Equal(t, "tool_calls", resp.FinishReason)
	require.Equal(t, []llm.ToolCall{
		{ID: "call-a", Name: "search", Arguments: `{"q":"go"}`},
		{ID: "call-b", Name: "fetch", Arguments: `{}`},
	}, resp.ToolCalls)
	require.NotNil(t, resp.Usage)
	require.Equal(t, 8, resp.Usage.TotalTokens, "a later empty usage chunk must not replace real usage")
}

func TestStreamAccumulator_JoinsManyArgumentDeltasInOrder(t *testing.T) {
	acc := newStreamAccumulator(true)
	acc.add(llm.StreamChunk{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ID: "c1", Name: "fn"}}})
	var want strings.Builder
	for i := range 500 {
		piece := strconv.Itoa(i) + ","
		want.WriteString(piece)
		acc.add(llm.StreamChunk{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ArgumentsDelta: piece}}})
	}

	calls := acc.response().ToolCalls

	require.Len(t, calls, 1)
	require.Equal(t, llm.ToolCall{ID: "c1", Name: "fn", Arguments: want.String()}, calls[0])
}

func TestStreamAccumulator_SkipsContentWhenCaptureOff(t *testing.T) {
	acc := newStreamAccumulator(false)
	acc.add(llm.StreamChunk{ContentDelta: "secret", FinishReason: "stop"})
	resp := acc.response()
	require.Empty(t, resp.Content)
	require.Equal(t, "stop", resp.FinishReason)
}

func TestChatCompletionStream_SpanCarriesAccumulatedOutputAndUsage(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 0)
	stub := &scriptedStreamClient{chunks: []llm.StreamChunk{
		{ContentDelta: "hel", Model: "claude-x"},
		{ContentDelta: "lo"},
		{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ID: "c1", Name: "search", ArgumentsDelta: `{"q":`}}},
		{ToolCallDeltas: []llm.ToolCallDelta{{Index: 0, ArgumentsDelta: `"go"}`}}},
		{FinishReason: "tool_calls", Usage: &llm.Usage{PromptTokens: 3, CompletionTokens: 5, TotalTokens: 8}},
	}}
	wrapped := NewInstrumentedLLMClient(stub, "claude-sonnet").WithProvider("anthropic")

	ch, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
	require.NoError(t, err)
	require.Len(t, drainStream(t, ch), 5)

	s := onlySpan(t, exp)
	require.Equal(t, "chat claude-sonnet", s.Name)
	a := spanAttrs(s)
	require.JSONEq(t, `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`, a["gen_ai.input.messages"].AsString())
	require.JSONEq(t, `[{"role":"assistant","finish_reason":"tool_calls","parts":[`+
		`{"type":"text","content":"hello"},`+
		`{"type":"tool_call","id":"c1","name":"search","arguments":{"q":"go"}}]}]`,
		a["gen_ai.output.messages"].AsString())
	require.EqualValues(t, 3, a["gen_ai.usage.input_tokens"].AsInt64())
	require.EqualValues(t, 5, a["gen_ai.usage.output_tokens"].AsInt64())
	require.EqualValues(t, 8, a["gen_ai.usage.total_tokens"].AsInt64())
	require.Equal(t, "claude-x", a["gen_ai.response.model"].AsString())
	require.Equal(t, []string{"tool_calls"}, a["gen_ai.response.finish_reasons"].AsStringSlice())
	require.Equal(t, tracing.KindLLM, a[tracing.AttrLSSpanKind].AsString())
	require.Equal(t, "anthropic", a[tracing.AttrGenAIProviderName].AsString())
}

func TestChatCompletionStream_NoOutputAttributeWhenCaptureOff(t *testing.T) {
	exp := installTestTracer(t)
	stub := &scriptedStreamClient{chunks: []llm.StreamChunk{{ContentDelta: "hi", FinishReason: "stop"}}}
	wrapped := NewInstrumentedLLMClient(stub, "m")

	ch, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
	require.NoError(t, err)
	drainStream(t, ch)

	a := spanAttrs(onlySpan(t, exp))
	require.NotContains(t, a, "gen_ai.output.messages")
	require.NotContains(t, a, "gen_ai.input.messages")
}

func TestChatCompletionStream_SetupErrorEndsSpanWithError(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 0)
	wrapped := NewInstrumentedLLMClient(&scriptedStreamClient{setupErr: errors.New("upstream unavailable")}, "m")

	_, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
	require.Error(t, err)

	s := onlySpan(t, exp)
	require.Equal(t, codes.Error, s.Status.Code)
	require.Equal(t, "upstream unavailable", s.Status.Description)
}

func TestChatCompletionStream_ChunkErrorMarksSpanError(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 0)
	stub := &scriptedStreamClient{chunks: []llm.StreamChunk{{ContentDelta: "partial"}, {Err: errors.New("rate limit exceeded")}}}
	wrapped := NewInstrumentedLLMClient(stub, "m")

	ch, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
	require.NoError(t, err)
	drainStream(t, ch)

	s := onlySpan(t, exp)
	require.Equal(t, codes.Error, s.Status.Code)
	require.Equal(t, "rate limit exceeded", s.Status.Description)
	require.Equal(t, "_OTHER", spanAttrs(s)[tracing.AttrErrorType].AsString())
}

func TestChatCompletionStream_ErrorTextStaysOutOfSpansWhenCaptureIsOff(t *testing.T) {
	cases := []struct {
		name   string
		stream *scriptedStreamClient
	}{
		{"setup error from the inner client", &scriptedStreamClient{setupErr: errors.New(llmErrorCanary)}},
		{"error delivered in a stream chunk", &scriptedStreamClient{chunks: []llm.StreamChunk{{ContentDelta: "partial"}, {Err: errors.New(llmErrorCanary)}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTestTracer(t)
			wrapped := NewInstrumentedLLMClient(tc.stream, "m")

			ch, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
			if ch != nil {
				drainStream(t, ch)
			} else if err == nil {
				t.Fatal("want a setup error or a stream")
			}

			s := onlySpan(t, exp)
			if s.Status.Code != codes.Error || s.Status.Description != "_OTHER" {
				t.Errorf("status = %+v, want Error with description _OTHER", s.Status)
			}
			if got := spanAttrs(s)[tracing.AttrErrorType].AsString(); got != "_OTHER" {
				t.Errorf("error.type = %q, want _OTHER", got)
			}
			if where := spanTextLeaks(s, llmErrorCanary); len(where) > 0 {
				t.Errorf("error text leaked at %v with capture off", where)
			}
		})
	}
}

func TestChatCompletionStream_CancellationEndsSpan(t *testing.T) {
	exp := installTestTracer(t)
	chunks := make([]llm.StreamChunk, 20)
	for i := range chunks {
		chunks[i] = llm.StreamChunk{ContentDelta: "y"}
	}
	wrapped := NewInstrumentedLLMClient(&scriptedStreamClient{chunks: chunks}, "m")
	ctx, cancel := context.WithCancel(parentCtx(t))
	cancel()

	_, err := wrapped.ChatCompletionStream(ctx, newReq("", nil))
	require.NoError(t, err)

	require.Eventually(t, func() bool { return len(exp.GetSpans()) == 1 }, 2*time.Second, 2*time.Millisecond,
		"span must end when the consumer goes away (goroutine may be stuck)")
	s := exp.GetSpans()[0]
	require.Equal(t, codes.Error, s.Status.Code)
	require.Equal(t, "canceled", spanAttrs(s)[tracing.AttrErrorType].AsString())
	require.True(t, spanAttrs(s)[tracing.AttrSAMLLMCancelled].AsBool())
}

type blockUntilCancelClient struct{}

func (blockUntilCancelClient) ChatCompletion(context.Context, *llm.ChatRequest) (*llm.ChatResponse, error) {
	return nil, nil
}

func (blockUntilCancelClient) ChatCompletionStream(ctx context.Context, _ *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	ch := make(chan llm.StreamChunk)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}

func TestChatCompletionStream_AStreamThatClosesOnCancelWithoutAnErrorChunkIsMarkedCancelled(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(blockUntilCancelClient{}, "m")
	ctx, cancel := context.WithCancel(parentCtx(t))

	ch, err := wrapped.ChatCompletionStream(ctx, newReq("", nil))
	require.NoError(t, err)
	cancel()
	drainStream(t, ch)

	s := onlySpan(t, exp)
	require.True(t, spanAttrs(s)[tracing.AttrSAMLLMCancelled].AsBool(), "a cancelled call must not look like a clean completion")
}

func TestChatCompletionStream_ACompletedStreamIsNotMarkedCancelled(t *testing.T) {
	exp := installTestTracer(t)
	wrapped := NewInstrumentedLLMClient(&scriptedStreamClient{chunks: []llm.StreamChunk{{ContentDelta: "ok"}}}, "m")

	ch, err := wrapped.ChatCompletionStream(parentCtx(t), newReq("", nil))
	require.NoError(t, err)
	drainStream(t, ch)

	s := onlySpan(t, exp)
	_, marked := spanAttrs(s)[tracing.AttrSAMLLMCancelled]
	require.False(t, marked)
}

func TestChatErrorTypeIsALowCardinalityCategory(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"cancelled", context.Canceled, "canceled"},
		{"deadline", context.DeadlineExceeded, "timeout"},
		{"rate limited", &llm.Error{StatusCode: 429, Message: "slow down"}, "rate_limited"},
		{"provider status", &llm.Error{StatusCode: 503, Message: "down"}, "http_503"},
		{"provider error without a status", &llm.Error{Message: "odd"}, "_OTHER"},
		{"anything else", errors.New("user 42 broke it"), "_OTHER"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, chatErrorType(tc.err))
		})
	}
}
