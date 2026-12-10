// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func TestInputMessagesJSON(t *testing.T) {
	tests := []struct {
		name string
		msgs []llm.ChatMessage
		want string
	}{
		{
			name: "plain user text",
			msgs: []llm.ChatMessage{{Role: "user", Content: "hi"}},
			want: `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`,
		},
		{
			name: "assistant text plus tool call keeps arguments as JSON",
			msgs: []llm.ChatMessage{{
				Role: "assistant", Content: "checking",
				ToolCalls: []llm.ToolCall{{ID: "c1", Name: "search", Arguments: `{"q":"go"}`}},
			}},
			want: `[{"role":"assistant","parts":[` +
				`{"type":"text","content":"checking"},` +
				`{"type":"tool_call","id":"c1","name":"search","arguments":{"q":"go"}}]}]`,
		},
		{
			name: "tool call with non-JSON arguments falls back to a string",
			msgs: []llm.ChatMessage{{
				Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "x", Arguments: `not json`}},
			}},
			want: `[{"role":"assistant","parts":[{"type":"tool_call","id":"c1","name":"x","arguments":"not json"}]}]`,
		},
		{
			name: "tool result",
			msgs: []llm.ChatMessage{{Role: "tool", ToolCallID: "c1", ToolName: "search", Content: "result"}},
			want: `[{"role":"tool","parts":[{"type":"tool_call_response","id":"c1","response":"result"}]}]`,
		},
		{
			name: "OmitFromTrace messages are skipped",
			msgs: []llm.ChatMessage{
				{Role: "user", Content: "keep"},
				{Role: "user", Content: "secret context", OmitFromTrace: true},
			},
			want: `[{"role":"user","parts":[{"type":"text","content":"keep"}]}]`,
		},
		{
			name: "content blocks: text kept, binary blocks replaced",
			msgs: []llm.ChatMessage{{Role: "user", ContentBlocks: []llm.ContentBlock{
				{Type: "text", Text: "look"},
				{Type: "image_url", ImageURL: "data:image/png;base64,AAAA"},
				{Type: "input_audio", AudioData: "AAAA"},
				{Type: "file", FileData: "AAAA", FileName: "a.pdf"},
			}}},
			want: `[{"role":"user","parts":[` +
				`{"type":"text","content":"look"},` +
				`{"type":"text","content":"[image_url omitted]"},` +
				`{"type":"text","content":"[input_audio omitted]"},` +
				`{"type":"text","content":"[file omitted]"}]}]`,
		},
		{
			name: "content blocks supersede Content",
			msgs: []llm.ChatMessage{{Role: "user", Content: "ignored", ContentBlocks: []llm.ContentBlock{{Type: "text", Text: "used"}}}},
			want: `[{"role":"user","parts":[{"type":"text","content":"used"}]}]`,
		},
		{
			name: "no messages",
			msgs: nil,
			want: `[]`,
		},
		{
			name: "an empty message has an empty parts array",
			msgs: []llm.ChatMessage{{Role: "assistant"}},
			want: `[{"role":"assistant","parts":[]}]`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.JSONEq(t, tc.want, inputMessagesJSON(tc.msgs))
		})
	}
}

func TestInputMessagesJSON_TruncatesEachPart(t *testing.T) {
	tracing.SetContentCapture(true, 10)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	got := inputMessagesJSON([]llm.ChatMessage{{Role: "user", Content: strings.Repeat("a", 50)}})

	var msgs []struct {
		Parts []struct{ Content string } `json:"parts"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &msgs))
	require.Equal(t, strings.Repeat("a", 10)+"…[truncated]", msgs[0].Parts[0].Content)
}

func TestInputMessagesJSON_OversizedToolArgumentsStayValidJSON(t *testing.T) {
	tracing.SetContentCapture(true, 10)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	got := inputMessagesJSON([]llm.ChatMessage{{Role: "assistant",
		ToolCalls: []llm.ToolCall{{ID: "c", Name: "n", Arguments: `{"q":"` + strings.Repeat("a", 50) + `"}`}}}})

	require.True(t, json.Valid([]byte(got)), got)
	require.Contains(t, got, "…[truncated]")
}

func TestInputMessagesJSON_CapsTotalSize(t *testing.T) {
	tracing.SetContentCapture(true, 0)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	msgs := []llm.ChatMessage{{Role: "system", Content: "be brief"}}
	for i := range 40 {
		msgs = append(msgs, llm.ChatMessage{Role: "user", Content: strconv.Itoa(i) + "-" + strings.Repeat("a", 40000)})
	}
	msgs = append(msgs, llm.ChatMessage{Role: "user", Content: "the last one"})

	got := inputMessagesJSON(msgs)

	require.LessOrEqual(t, len(got), inputMessagesBudget())
	require.True(t, json.Valid([]byte(got)), got)
	require.Contains(t, got, "be brief")
	require.Contains(t, got, "the last one")
	require.Regexp(t, `\[\d+ earlier messages omitted\]`, got)
	require.NotContains(t, got, `"0-a`, "the oldest message should have been dropped")
}

func TestInputMessagesJSON_BudgetGrowsWithTheConfiguredContentLimit(t *testing.T) {
	tracing.SetContentCapture(true, 512*1024)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	msgs := []llm.ChatMessage{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "older"},
		{Role: "user", Content: strings.Repeat("n", 300*1024)},
	}

	got := inputMessagesJSON(msgs)

	require.Contains(t, got, strings.Repeat("n", 300*1024), "the newest message must survive in full")
	require.Contains(t, got, "older")
}

func TestInputMessagesJSON_AlwaysKeepsTheNewestMessageEvenWhenItAloneExceedsTheBudget(t *testing.T) {
	tracing.SetContentCapture(true, 64*1024)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	blocks := make([]llm.ContentBlock, 0, 8)
	for range 8 {
		blocks = append(blocks, llm.ContentBlock{Type: "text", Text: strings.Repeat("p", 64*1024)})
	}
	msgs := []llm.ChatMessage{
		{Role: "system", Content: "be brief"},
		{Role: "user", Content: "older"},
		{Role: "user", ContentBlocks: blocks},
	}

	got := inputMessagesJSON(msgs)

	require.LessOrEqual(t, len(got), inputMessagesBudget()+1024)
	require.Contains(t, got, strings.Repeat("p", 64*1024))
	require.Contains(t, got, "more parts omitted]")
	require.Contains(t, got, "be brief")
	require.Regexp(t, `\[1 earlier messages omitted\]`, got)
	require.NotContains(t, got, "older")
}

func TestInputMessagesJSON_ANewestMessageWithManyPartsStaysWithinTheBudget(t *testing.T) {
	tracing.SetContentCapture(true, 0)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	blocks := make([]llm.ContentBlock, 0, 100)
	for range 100 {
		blocks = append(blocks, llm.ContentBlock{Type: "text", Text: strings.Repeat("q", tracing.DefaultContentMaxBytes)})
	}

	got := inputMessagesJSON([]llm.ChatMessage{{Role: "user", ContentBlocks: blocks}})

	require.LessOrEqual(t, len(got), inputMessagesBudget()+1024)
	require.Contains(t, got, strings.Repeat("q", tracing.DefaultContentMaxBytes))
	require.Contains(t, got, "more parts omitted]")
	require.NotContains(t, got, "earlier messages omitted")
}

type countingSpan struct {
	trace.Span
	recording bool
	sets      int
}

func (s *countingSpan) IsRecording() bool                   { return s.recording }
func (s *countingSpan) SetAttributes(...attribute.KeyValue) { s.sets++ }

func TestSetMessageAttributes_SkippedWhenTheSpanIsNotRecording(t *testing.T) {
	tracing.SetContentCapture(true, 0)
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	span := &countingSpan{Span: trace.SpanFromContext(t.Context())}

	setInputMessageAttributes(span, []llm.ChatMessage{{Role: "user", Content: "hi"}})
	setOutputMessageAttributes(span, &llm.ChatResponse{Content: "yo"})

	require.Zero(t, span.sets)

	span.recording = true
	setInputMessageAttributes(span, []llm.ChatMessage{{Role: "user", Content: "hi"}})
	setOutputMessageAttributes(span, &llm.ChatResponse{Content: "yo"})
	require.Equal(t, 2, span.sets)
}

func TestOutputMessagesJSON(t *testing.T) {
	tests := []struct {
		name string
		resp *llm.ChatResponse
		want string
	}{
		{
			name: "text with finish reason",
			resp: &llm.ChatResponse{Content: "hello", FinishReason: "stop"},
			want: `[{"role":"assistant","parts":[{"type":"text","content":"hello"}],"finish_reason":"stop"}]`,
		},
		{
			name: "tool calls only",
			resp: &llm.ChatResponse{
				ToolCalls:    []llm.ToolCall{{ID: "c1", Name: "search", Arguments: `{"q":"go"}`}},
				FinishReason: "tool_calls",
			},
			want: `[{"role":"assistant","parts":[` +
				`{"type":"tool_call","id":"c1","name":"search","arguments":{"q":"go"}}],"finish_reason":"tool_calls"}]`,
		},
		{
			name: "nil response",
			resp: nil,
			want: `[]`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.JSONEq(t, tc.want, outputMessagesJSON(tc.resp))
		})
	}
}

func TestSetMessageAttributes_OnlyWhenContentCaptureEnabled(t *testing.T) {
	req := &llm.ChatRequest{Messages: []llm.ChatMessage{
		{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"},
	}}
	resp := &llm.ChatResponse{Content: "yo", FinishReason: "stop"}

	t.Run("off", func(t *testing.T) {
		exp := installTestTracer(t)
		_, span := tracing.Tracer().Start(t.Context(), "x")
		setInputMessageAttributes(span, req.Messages)
		setOutputMessageAttributes(span, resp)
		span.End()
		a := spanAttrs(onlySpan(t, exp))
		for _, k := range []string{"gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions"} {
			require.NotContains(t, a, k)
		}
	})

	t.Run("on", func(t *testing.T) {
		exp := installTestTracer(t)
		tracing.SetContentCapture(true, 0)
		_, span := tracing.Tracer().Start(t.Context(), "x")
		setInputMessageAttributes(span, req.Messages)
		setOutputMessageAttributes(span, resp)
		span.End()
		a := spanAttrs(onlySpan(t, exp))
		require.Contains(t, a["gen_ai.input.messages"].AsString(), `"hi"`)
		require.Contains(t, a["gen_ai.output.messages"].AsString(), `"yo"`)
		require.Contains(t, a["gen_ai.input.messages"].AsString(), `"sys"`)
		require.NotContains(t, a, "gen_ai.system_instructions")
	})
}

func TestChatCompletion_CapturesMessagesWhenEnabled(t *testing.T) {
	exp := installTestTracer(t)
	tracing.SetContentCapture(true, 0)
	wrapped := NewInstrumentedLLMClient(&stubClient{resp: &llm.ChatResponse{Content: "hello"}}, "m")

	_, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil))
	require.NoError(t, err)

	a := spanAttrs(onlySpan(t, exp))
	require.JSONEq(t, `[{"role":"user","parts":[{"type":"text","content":"hi"}]}]`, a["gen_ai.input.messages"].AsString())
	require.JSONEq(t, `[{"role":"assistant","parts":[{"type":"text","content":"hello"}]}]`, a["gen_ai.output.messages"].AsString())
}
