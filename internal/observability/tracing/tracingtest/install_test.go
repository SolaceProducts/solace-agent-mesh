// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracingtest_test

import (
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func TestInstall_RelayedSpansReachTheExporter(t *testing.T) {
	exp := tracingtest.Install(t)

	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{tracetest.SpanStub{
		Name: "relayed",
		SpanContext: trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    trace.TraceID{1},
			SpanID:     trace.SpanID{2},
			TraceFlags: trace.FlagsSampled,
		}),
	}.Snapshot()})

	spans := exp.GetSpans()
	if len(spans) != 1 || spans[0].Name != "relayed" {
		t.Fatalf("exported spans = %v, want one span named relayed", spans)
	}
}
