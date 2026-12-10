// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type spanRecordingBroker struct {
	*mockBroker

	mu    sync.Mutex
	spans map[string]trace.SpanContext
}

func (b *spanRecordingBroker) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	b.mu.Lock()
	b.spans[topic] = trace.SpanContextFromContext(ctx)
	b.mu.Unlock()
	return b.mockBroker.PublishGuaranteed(ctx, topic, msg)
}

func (b *spanRecordingBroker) spanFor(topic string) trace.SpanContext {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spans[topic]
}

func onlyTurnSpan(t *testing.T, exp *tracetest.InMemoryExporter, taskID string) tracetest.SpanStub {
	t.Helper()
	spans := turnSpansFor(exp, taskID)
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans for %s, want 1", len(spans), taskID)
	}
	return spans[0]
}

func TestProcessMessageTurnSpanCarriesTheMessagingAttributesOfItsRequest(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	topic := a2a.AgentRequestTopic("test-ns", "test-agent")
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", TraceID: idgen.New()})
	req, payload := turnRequest(t, "task-turn-messaging", "Hi")

	agent.processMessage(t.Context(), &broker.Message{Topic: topic, Payload: payload, UserProperties: props}, req)

	turn := onlyTurnSpan(t, exp, "task-turn-messaging")
	want := map[string]string{
		tracing.AttrMessagingSystem:              tracing.MessagingSystemDevBroker,
		tracing.AttrMessagingOperationType:       tracing.MessagingOperationTypeProcess,
		tracing.AttrMessagingOperationName:       tracing.MessagingOperationProcess,
		tracing.AttrMessagingDestinationTemplate: "{namespace}/a2a/v1/agent/request/{agent_name}",
		tracing.AttrMessagingDestinationName:     topic,
	}
	for key, val := range want {
		if got, ok := turnAttr(turn, key); !ok || got.AsString() != val {
			t.Errorf("attribute %s = %q (present=%v), want %q", key, got.AsString(), ok, val)
		}
	}
	if turn.SpanKind != trace.SpanKindInternal {
		t.Errorf("turn span kind = %v, want it left INTERNAL", turn.SpanKind)
	}
}

func TestResumedTurnCarriesNoMessagingAttributes(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()

	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t-resumed", contextID: "c1", samTraceID: idgen.New(), resumed: true})
	turn.end()

	if _, ok := turnAttr(onlyTurnSpan(t, exp, "t-resumed"), tracing.AttrMessagingSystem); ok {
		t.Errorf("a resumed turn carries %s, want messaging attributes only on a turn the broker delivered", tracing.AttrMessagingSystem)
	}
}

func TestTaskResponseIsPublishedUnderTheTurnSpan(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	recorder := &spanRecordingBroker{mockBroker: newMockBroker(), spans: map[string]trace.SpanContext{}}
	agent.svc.(*mockServices).brk = recorder
	replyTo := a2a.GatewayResponseTopic("test-ns", "gw-1", "task-turn-reply")
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", TraceID: idgen.New(), ReplyTo: replyTo})
	req, payload := turnRequest(t, "task-turn-reply", "Hi")

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props}, req)

	turn := onlyTurnSpan(t, exp, "task-turn-reply")
	got := recorder.spanFor(replyTo)
	if !got.IsValid() {
		t.Fatalf("the task response was published with no span in its context, want the turn span %s", turn.SpanContext.SpanID())
	}
	if got.SpanID() != turn.SpanContext.SpanID() {
		t.Errorf("task response published under span %s, want the turn span %s", got.SpanID(), turn.SpanContext.SpanID())
	}
}
