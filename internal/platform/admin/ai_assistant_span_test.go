// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/testing/mockllm"
)

type chatSpanClient struct {
	llm.Client
}

func (c chatSpanClient) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (*llm.ChatResponse, error) {
	_, span := tracing.Tracer().Start(ctx, tracing.OperationChat)
	defer span.End()
	return c.Client.ChatCompletion(ctx, req)
}

func aiAssistantSpansByName(spans tracetest.SpanStubs) map[string]tracetest.SpanStub {
	out := make(map[string]tracetest.SpanStub, len(spans))
	for _, s := range spans {
		out[s.Name] = s
	}
	return out
}

func TestGenerateAgent_StartsRootSpanThatParentsTheChatSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	mockLLM := mockllm.NewFIFOClient([]*llm.ChatResponse{
		{Content: `{"name": "Sales Agent", "description": "Helps with sales questions", "systemPrompt": "You are a sales agent."}`, FinishReason: "stop"},
	})
	svc := newAIAssistantWithEmptyRepos(t, fifoResolver(chatSpanClient{Client: mockLLM}))

	if _, err := svc.GenerateAgent(context.Background(),
		GenerateAgentRequest{Description: "a test agent that does things"}, "tester", ""); err != nil {
		t.Fatalf("GenerateAgent: %v", err)
	}

	spans := aiAssistantSpansByName(exp.GetSpans())
	root, ok := spans["sam.platform.ai_assistant"]
	if !ok {
		t.Fatalf("spans = %v, want sam.platform.ai_assistant", exp.GetSpans().Snapshots())
	}
	chat, ok := spans[tracing.OperationChat]
	if !ok {
		t.Fatal("no chat span recorded")
	}
	if root.Parent.IsValid() {
		t.Errorf("root span has parent %v, want none", root.Parent)
	}
	if root.SpanKind != trace.SpanKindInternal {
		t.Errorf("root span kind = %v, want internal", root.SpanKind)
	}
	if root.Status.Code == codes.Error {
		t.Errorf("root status = Error for a successful request")
	}
	if chat.Parent.SpanID() != root.SpanContext.SpanID() {
		t.Errorf("chat parent = %s, want root %s", chat.Parent.SpanID(), root.SpanContext.SpanID())
	}
}

func TestGenerateAgent_ProviderFailureMarksRootSpanError(t *testing.T) {
	exp := tracingtest.Install(t)
	mockLLM := mockllm.NewFIFOClientWithEntries([]mockllm.FIFOEntry{
		{Err: &llm.Error{Message: "boom", StatusCode: 502}},
	})
	svc := newAIAssistantWithEmptyRepos(t, fifoResolver(chatSpanClient{Client: mockLLM}))

	if _, err := svc.GenerateAgent(context.Background(),
		GenerateAgentRequest{Description: "a test agent that does things"}, "tester", ""); err == nil {
		t.Fatal("expected an error")
	}

	root, ok := aiAssistantSpansByName(exp.GetSpans())["sam.platform.ai_assistant"]
	if !ok {
		t.Fatal("no root span recorded")
	}
	if root.Status.Code != codes.Error {
		t.Errorf("root status = %v, want Error", root.Status.Code)
	}
}

func TestGenerateAgent_RequestOverMaxLengthStartsNoSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	svc := newAIAssistantWithEmptyRepos(t, fifoResolver(chatSpanClient{Client: mockllm.NewFIFOClient(nil)}))

	if _, err := svc.GenerateAgent(context.Background(), GenerateAgentRequest{Description: "short"}, "tester", ""); err == nil {
		t.Fatal("expected a validation error")
	}

	if got := exp.GetSpans(); len(got) != 0 {
		t.Errorf("recorded %d spans for a rejected request, want 0", len(got))
	}
}

type panickingChatClient struct {
	llm.Client
}

func (panickingChatClient) ChatCompletion(context.Context, *llm.ChatRequest) (*llm.ChatResponse, error) {
	panic("provider client panicked")
}

func TestGenerateAgent_PanicStillEndsTheRootSpanAsAnError(t *testing.T) {
	exp := tracingtest.Install(t)
	svc := newAIAssistantWithEmptyRepos(t, fifoResolver(panickingChatClient{}))

	func() {
		defer func() {
			if recover() == nil {
				t.Error("GenerateAgent did not re-panic")
			}
		}()
		_, _ = svc.GenerateAgent(context.Background(),
			GenerateAgentRequest{Description: "a test agent that does things"}, "tester", "")
	}()

	root, ok := aiAssistantSpansByName(exp.GetSpans())["sam.platform.ai_assistant"]
	if !ok {
		t.Fatal("no root span recorded after a panic")
	}
	if root.Status.Code != codes.Error {
		t.Errorf("root status = %v, want Error", root.Status.Code)
	}
	if got := attrString(root, tracing.AttrErrorType); got != errorTypeAssistantInternal {
		t.Errorf("error.type = %q, want %q", got, errorTypeAssistantInternal)
	}
}

func attrString(s tracetest.SpanStub, key string) string {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value.AsString()
		}
	}
	return ""
}
