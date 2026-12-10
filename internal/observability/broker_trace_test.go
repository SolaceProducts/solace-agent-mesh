// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func installBrokerTestTracing(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(tracing.Install(tp))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
	})
	return exp
}

func publishAndCapture(ctx context.Context, t *testing.T, msg *broker.Message, guaranteed bool) *broker.Message {
	t.Helper()
	var captured *broker.Message
	capture := func(_ context.Context, _ string, m *broker.Message) error {
		captured = m
		return nil
	}
	b := NewInstrumentedBroker(&stubBroker{publishFn: capture, publishGuaranteedFn: capture})
	var err error
	if guaranteed {
		err = b.PublishGuaranteed(ctx, "test/topic", msg)
	} else {
		err = b.Publish(ctx, "test/topic", msg)
	}
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	return captured
}

func TestInstrumentedBroker_InjectsTraceparentWhenASpanIsActive(t *testing.T) {
	installBrokerTestTracing(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "parent")
	defer span.End()
	wantTraceID := span.SpanContext().TraceID().String()

	for _, guaranteed := range []bool{false, true} {
		got := publishAndCapture(ctx, t, &broker.Message{Payload: []byte("hi")}, guaranteed)
		tp := got.UserProperties[tracing.PropTraceParent]
		if !strings.HasPrefix(tp, "00-"+wantTraceID+"-") {
			t.Errorf("guaranteed=%v: traceparent = %q, want it to carry trace id %s", guaranteed, tp, wantTraceID)
		}
	}
}

func TestInstrumentedBroker_KeepsAnExistingTraceparentWithoutASpan(t *testing.T) {
	installBrokerTestTracing(t)
	const inbound = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"

	for _, guaranteed := range []bool{false, true} {
		msg := &broker.Message{UserProperties: map[string]string{tracing.PropTraceParent: inbound}}
		got := publishAndCapture(context.Background(), t, msg, guaranteed)
		if tp := got.UserProperties[tracing.PropTraceParent]; tp != inbound {
			t.Errorf("guaranteed=%v: traceparent = %q, want the existing %q left alone", guaranteed, tp, inbound)
		}
	}
}

func TestInstrumentedBroker_NoSpanLeavesPropertiesUntouched(t *testing.T) {
	installBrokerTestTracing(t)
	got := publishAndCapture(context.Background(), t, &broker.Message{}, false)
	if got.UserProperties != nil {
		t.Errorf("UserProperties = %v, want nil when there is no span to inject", got.UserProperties)
	}
}

func TestInstrumentedBroker_AllocatesPropertiesForASpanOnANilMap(t *testing.T) {
	installBrokerTestTracing(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "parent")
	defer span.End()
	got := publishAndCapture(ctx, t, &broker.Message{}, false)
	if got.UserProperties[tracing.PropTraceParent] == "" {
		t.Errorf("traceparent not set on a message that had no user properties: %v", got.UserProperties)
	}
}

func TestInstrumentedBroker_NilMessageDoesNotPanic(t *testing.T) {
	installBrokerTestTracing(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "parent")
	defer span.End()
	b := NewInstrumentedBroker(&stubBroker{})
	if err := b.Publish(ctx, "test/topic", nil); err != nil {
		t.Fatalf("Publish(nil): %v", err)
	}
}

func TestInstrumentedBroker_DoesNotMutateTheCallersPropertiesMap(t *testing.T) {
	installBrokerTestTracing(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "parent")
	defer span.End()
	shared := map[string]string{"k": "v"}

	got := publishAndCapture(ctx, t, &broker.Message{UserProperties: shared}, false)

	if len(shared) != 1 {
		t.Errorf("caller's map mutated: %v", shared)
	}
	if got.UserProperties[tracing.PropTraceParent] == "" || got.UserProperties["k"] != "v" {
		t.Errorf("published props = %v, want traceparent plus the original entries", got.UserProperties)
	}
}
