// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters_test

import (
	"slices"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func sampledSnapshot(name string) sdktrace.ReadOnlySpan {
	return tracetest.SpanStub{
		Name: name,
		SpanContext: oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
			TraceID:    oteltrace.TraceID{1},
			SpanID:     oteltrace.SpanID{2},
			TraceFlags: oteltrace.FlagsSampled,
		}),
	}.Snapshot()
}

func TestTraceProvider_RelayedSpansReachTheDestinationWithTheProviderResource(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	res := resource.NewSchemaless(attribute.String("service.name", "sam-relay-test"))
	tp := newStartedTraceProvider(t, httpTraceConfig(rec), res)

	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{sampledSnapshot("tool.work")})
	stopWithTimeout(t, tp)

	_, reqs, _ := rec.snapshot()
	if got := spanNames(reqs); !slices.Equal(got, []string{"tool.work"}) {
		t.Fatalf("exported spans = %v, want [tool.work]", got)
	}
	var service string
	for _, rs := range reqs[0].GetResourceSpans() {
		service, _ = stringAttr(rs.GetResource().GetAttributes(), "service.name")
	}
	if service != "sam-relay-test" {
		t.Errorf("service.name on the relayed span's resource = %q, want sam-relay-test", service)
	}
}

func TestTraceProvider_StopRestoresThePreviousRelaySink(t *testing.T) {
	var mu sync.Mutex
	var got []string
	t.Cleanup(tracing.InstallRelaySink(func(spans []sdktrace.ReadOnlySpan) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range spans {
			got = append(got, s.Name())
		}
	}))
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	tp := newStartedTraceProvider(t, httpTraceConfig(rec), nil)
	stopWithTimeout(t, tp)

	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{sampledSnapshot("late")})

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, []string{"late"}) {
		t.Fatalf("previous sink received %v after Stop, want [late]", got)
	}
	_, reqs, _ := rec.snapshot()
	if names := spanNames(reqs); len(names) != 0 {
		t.Errorf("spans exported to the stopped provider = %v, want none", names)
	}
}
