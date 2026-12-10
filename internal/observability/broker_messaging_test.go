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
	"time"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const receiveDeadline = 5 * time.Second

type devBrokerTap struct {
	broker broker.Broker
	inner  *broker.DevBroker
	queue  broker.Queue
}

func newDevBrokerTap(t *testing.T, pattern string) *devBrokerTap {
	t.Helper()
	inner := broker.NewDevBroker()
	if err := inner.Connect(t.Context()); err != nil {
		t.Fatalf("connect dev broker: %v", err)
	}
	q, err := inner.CreateDirectSubscription()
	if err != nil {
		t.Fatalf("create subscription: %v", err)
	}
	if err := inner.Subscribe(q, pattern); err != nil {
		t.Fatalf("subscribe %s: %v", pattern, err)
	}
	return &devBrokerTap{broker: NewInstrumentedBroker(inner), inner: inner, queue: q}
}

func (d *devBrokerTap) receive(t *testing.T) *broker.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), receiveDeadline)
	defer cancel()
	msg, err := d.inner.Receive(ctx, d.queue)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	return msg
}

func producerSpans(exp *tracetest.InMemoryExporter) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindProducer {
			out = append(out, s)
		}
	}
	return out
}

func onlyProducerSpan(t *testing.T, exp *tracetest.InMemoryExporter) tracetest.SpanStub {
	t.Helper()
	spans := producerSpans(exp)
	if len(spans) != 1 {
		t.Fatalf("got %d PRODUCER spans, want 1", len(spans))
	}
	return spans[0]
}

func messagingSpanAttrs(s tracetest.SpanStub) map[string]any {
	out := make(map[string]any, len(s.Attributes))
	for _, kv := range s.Attributes {
		out[string(kv.Key)] = kv.Value.AsInterface()
	}
	return out
}

func spanIDInTraceParent(tp string) string {
	parts := strings.Split(tp, "-")
	if len(parts) != 4 {
		return ""
	}
	return parts[2]
}

func TestInstrumentedBroker_PublishRecordsAProducerSpanNamedForTheTopicTemplate(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)
	topic := a2a.GatewayResponseTopic("acme", "gw-7", "task-5d1e2f0a")
	tap := newDevBrokerTap(t, topic)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

	payload := []byte(`{"jsonrpc":"2.0"}`)
	if err := tap.broker.PublishGuaranteed(ctx, topic, &broker.Message{Payload: payload}); err != nil {
		t.Fatalf("PublishGuaranteed: %v", err)
	}
	delivered := tap.receive(t)
	parent.End()

	span := onlyProducerSpan(t, exp)
	if want := "publish {namespace}/a2a/v1/gateway/response/{gateway_id}/{task_id}"; span.Name != want {
		t.Errorf("span name = %q, want %q", span.Name, want)
	}
	if span.Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("PRODUCER span parent = %s, want the publishing span %s", span.Parent.SpanID(), parent.SpanContext().SpanID())
	}
	want := map[string]any{
		"messaging.system":               "sam_devbroker",
		"messaging.operation.type":       "send",
		"messaging.operation.name":       "publish",
		"messaging.destination.template": "{namespace}/a2a/v1/gateway/response/{gateway_id}/{task_id}",
		"messaging.destination.name":     topic,
		"messaging.message.body.size":    int64(len(payload)),
		"sam.messaging.guaranteed":       true,
	}
	got := messagingSpanAttrs(span)
	delete(got, tracing.AttrLSSpanKind)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("PRODUCER span attributes (-want +got):\n%s", diff)
	}
	if id := spanIDInTraceParent(delivered.UserProperties[tracing.PropTraceParent]); id != span.SpanContext.SpanID().String() {
		t.Errorf("delivered traceparent names span %q, want the PRODUCER span %s", id, span.SpanContext.SpanID())
	}
}

func TestInstrumentedBroker_DirectPublishIsNotMarkedGuaranteed(t *testing.T) {
	exp := tracingtest.Install(t)
	topic := a2a.AgentRequestTopic("acme", "planner")
	tap := newDevBrokerTap(t, topic)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

	if err := tap.broker.Publish(ctx, topic, &broker.Message{}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	tap.receive(t)
	parent.End()

	if got := messagingSpanAttrs(onlyProducerSpan(t, exp))["sam.messaging.guaranteed"]; got != false {
		t.Errorf("sam.messaging.guaranteed = %v, want false for a direct publish", got)
	}
}

func TestInstrumentedBroker_PublishWithoutAParentSpanRecordsNothing(t *testing.T) {
	exp := tracingtest.Install(t)
	topic := a2a.AgentRequestTopic("acme", "planner")
	tap := newDevBrokerTap(t, topic)

	if err := tap.broker.PublishGuaranteed(t.Context(), topic, &broker.Message{}); err != nil {
		t.Fatalf("PublishGuaranteed: %v", err)
	}
	got := tap.receive(t)

	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("recorded %d spans, want none without a parent span", n)
	}
	if tp := got.UserProperties[tracing.PropTraceParent]; tp != "" {
		t.Errorf("traceparent = %q, want none without a parent span", tp)
	}
}

func TestInstrumentedBroker_StatusUpdateCarriesTheContextWithoutAProducerSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	topic := a2a.GatewayStatusTopic("acme", "gw-7", "task-5d1e2f0a")
	tap := newDevBrokerTap(t, topic)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

	if err := tap.broker.PublishGuaranteed(ctx, topic, &broker.Message{}); err != nil {
		t.Fatalf("PublishGuaranteed: %v", err)
	}
	got := tap.receive(t)
	parent.End()

	if spans := producerSpans(exp); len(spans) != 0 {
		t.Errorf("recorded %d PRODUCER spans for a status update, want none", len(spans))
	}
	if id := spanIDInTraceParent(got.UserProperties[tracing.PropTraceParent]); id != parent.SpanContext().SpanID().String() {
		t.Errorf("status update traceparent names span %q, want the publishing span %s", id, parent.SpanContext().SpanID())
	}
}

func TestInstrumentedBroker_UnknownTopicIsRecordedOnlyWhenContentIsCaptured(t *testing.T) {
	const topic = "orders/created/customer-8c41"
	for _, capture := range []bool{false, true} {
		t.Run(map[bool]string{false: "capture off", true: "capture on"}[capture], func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(capture, 0)
			tap := newDevBrokerTap(t, topic)
			ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

			if err := tap.broker.PublishGuaranteed(ctx, topic, &broker.Message{}); err != nil {
				t.Fatalf("PublishGuaranteed: %v", err)
			}
			tap.receive(t)
			parent.End()

			span := onlyProducerSpan(t, exp)
			if span.Name != "publish" {
				t.Errorf("span name = %q, want %q for a topic with no SAM template", span.Name, "publish")
			}
			attrs := messagingSpanAttrs(span)
			if _, ok := attrs["messaging.destination.template"]; ok {
				t.Errorf("messaging.destination.template set for a topic with no SAM template: %v", attrs)
			}
			name, ok := attrs["messaging.destination.name"]
			if ok != capture {
				t.Errorf("messaging.destination.name present = %v (%v), want %v", ok, name, capture)
			}
		})
	}
}

func TestInstrumentedBroker_TopicCarryingUserDataRecordsItsNameOnlyWithCaptureAndRawUserIDs(t *testing.T) {
	topic := a2a.NotifyRequestTopic("acme", "ada.lovelace@example.com")
	tests := []struct {
		name    string
		capture bool
		mode    tracing.UserIDMode
		want    bool
	}{
		{"capture off, raw", false, tracing.UserIDModeRaw, false},
		{"capture on, raw", true, tracing.UserIDModeRaw, true},
		{"capture on, hashed", true, tracing.UserIDModeHashed, false},
		{"capture on, omit", true, tracing.UserIDModeOmit, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(tt.capture, 0)
			tracing.SetUserIDMode(tt.mode, []byte("0123456789abcdef"))
			t.Cleanup(func() { tracing.SetUserIDMode(tracing.UserIDModeRaw, nil) })
			tap := newDevBrokerTap(t, topic)
			ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

			if err := tap.broker.PublishGuaranteed(ctx, topic, &broker.Message{}); err != nil {
				t.Fatalf("PublishGuaranteed: %v", err)
			}
			tap.receive(t)
			parent.End()

			span := onlyProducerSpan(t, exp)
			attrs := messagingSpanAttrs(span)
			name, ok := attrs["messaging.destination.name"]
			if ok != tt.want {
				t.Errorf("messaging.destination.name present = %v (%v), want %v for a topic carrying a user id", ok, name, tt.want)
			}
			if strings.Contains(span.Name, "ada.lovelace") {
				t.Errorf("span name %q carries the user id", span.Name)
			}
			if attrs["messaging.destination.template"] == nil {
				t.Errorf("messaging.destination.template missing: %v", attrs)
			}
		})
	}
}

func TestInstrumentedBroker_SampledOutParentPropagatesWithoutExportingASpan(t *testing.T) {
	exp := tracingtest.Install(t, sdktrace.WithSampler(sdktrace.NeverSample()))
	topic := a2a.AgentRequestTopic("acme", "planner")
	tap := newDevBrokerTap(t, topic)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

	if err := tap.broker.PublishGuaranteed(ctx, topic, &broker.Message{}); err != nil {
		t.Fatalf("PublishGuaranteed: %v", err)
	}
	got := tap.receive(t)
	parent.End()

	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("exported %d spans, want none from a sampled-out trace", n)
	}
	if tp := got.UserProperties[tracing.PropTraceParent]; !strings.HasSuffix(tp, "-00") {
		t.Errorf("traceparent = %q, want one with flags 00", tp)
	}
}

func TestInstrumentedBroker_FailedPublishMarksTheProducerSpan(t *testing.T) {
	failure := errors.New("publish timeout waiting for acknowledgement")
	fail := func(context.Context, string, *broker.Message) error { return failure }
	b := NewInstrumentedBroker(&stubBroker{
		publishFn:           fail,
		publishGuaranteedFn: fail,
		requestFn: func(context.Context, string, *broker.Message, time.Duration) (*broker.Message, error) {
			return nil, failure
		},
	})
	calls := map[string]func(ctx context.Context, topic string) error{
		"Publish": func(ctx context.Context, topic string) error {
			return b.Publish(ctx, topic, &broker.Message{})
		},
		"PublishGuaranteed": func(ctx context.Context, topic string) error {
			return b.PublishGuaranteed(ctx, topic, &broker.Message{})
		},
		"Request": func(ctx context.Context, topic string) error {
			_, err := b.Request(ctx, topic, &broker.Message{}, time.Second)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(false, 0)
			ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

			err := call(ctx, a2a.AgentRequestTopic("acme", "planner"))
			parent.End()

			if !errors.Is(err, failure) {
				t.Fatalf("%s error = %v, want the broker's error unchanged", name, err)
			}
			span := onlyProducerSpan(t, exp)
			if span.Status.Code != codes.Error {
				t.Errorf("span status = %v, want Error", span.Status.Code)
			}
			if got := messagingSpanAttrs(span)[tracing.AttrErrorType]; got != "timeout" {
				t.Errorf("error.type = %v, want timeout", got)
			}
			if strings.Contains(span.Status.Description, "acknowledgement") {
				t.Errorf("status description %q carries the error text with capture off", span.Status.Description)
			}
		})
	}
}

func TestInstrumentedBroker_RequestRecordsAProducerSpanAndInjectsItsContext(t *testing.T) {
	exp := tracingtest.Install(t)
	topic := a2a.AuthzLookupTopic("acme", "gw-7")
	tap := newDevBrokerTap(t, topic)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")

	responded := make(chan string, 1)
	go func() {
		req := tap.receive(t)
		responded <- req.UserProperties[tracing.PropTraceParent]
		_ = tap.inner.Publish(context.Background(), req.ReplyTo, &broker.Message{CorrelationID: req.CorrelationID})
	}()
	_, err := tap.broker.Request(ctx, topic, &broker.Message{ReplyTo: "acme/reply/authz-3b9e"}, receiveDeadline)
	parent.End()
	if err != nil {
		t.Fatalf("Request: %v", err)
	}

	span := onlyProducerSpan(t, exp)
	if id := spanIDInTraceParent(<-responded); id != span.SpanContext.SpanID().String() {
		t.Errorf("request traceparent names span %q, want the PRODUCER span %s", id, span.SpanContext.SpanID())
	}
}

func TestMessagingSystemOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		b    broker.Broker
		want string
	}{
		{"instrumented dev broker", NewInstrumentedBroker(broker.NewDevBroker()), tracing.MessagingSystemDevBroker},
		{"bare dev broker", broker.NewDevBroker(), tracing.MessagingSystemDevBroker},
		{"instrumented solace broker", NewInstrumentedBroker(broker.NewSolaceBroker(broker.SolaceBrokerConfig{}, nil)), tracing.MessagingSystemSolace},
		{"bare solace broker", broker.NewSolaceBroker(broker.SolaceBrokerConfig{}, nil), tracing.MessagingSystemSolace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := MessagingSystemOf(tt.b); got != tt.want {
				t.Errorf("MessagingSystemOf = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProcessAttributes_DescribeAnAgentRequest(t *testing.T) {
	t.Parallel()
	topic := a2a.AgentRequestTopic("acme", "planner")
	got := map[string]any{}
	for _, kv := range ProcessAttributes(broker.NewDevBroker(), topic) {
		got[string(kv.Key)] = kv.Value.AsInterface()
	}
	want := map[string]any{
		"messaging.system":               tracing.MessagingSystemDevBroker,
		"messaging.operation.type":       "process",
		"messaging.operation.name":       "process",
		"messaging.destination.template": "{namespace}/a2a/v1/agent/request/{agent_name}",
		"messaging.destination.name":     topic,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ProcessAttributes (-want +got):\n%s", diff)
	}
}

func TestProcessAttributes_LeaveOutATopicCarryingUserData(t *testing.T) {
	t.Parallel()
	topic := a2a.NotifyRequestTopic("acme", "ada.lovelace@example.com")
	got := map[string]any{}
	for _, kv := range ProcessAttributes(broker.NewDevBroker(), topic) {
		got[string(kv.Key)] = kv.Value.AsInterface()
	}
	if name, ok := got["messaging.destination.name"]; ok {
		t.Errorf("ProcessAttributes recorded the topic carrying a user id: %v", name)
	}
	if got["messaging.destination.template"] == nil {
		t.Errorf("messaging.destination.template missing: %v", got)
	}
}

func TestProcessAttributes_LeaveOutAnUnknownTopic(t *testing.T) {
	t.Parallel()
	for _, kv := range ProcessAttributes(broker.NewDevBroker(), "orders/created/customer-8c41") {
		if kv.Key == attribute.Key(tracing.AttrMessagingDestinationName) {
			t.Errorf("ProcessAttributes recorded the unknown topic %q", kv.Value.AsString())
		}
	}
}
