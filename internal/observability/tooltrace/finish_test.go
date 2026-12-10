// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tooltrace

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type countingSpan struct {
	oteltrace.Span
	sets int
}

func (s *countingSpan) IsRecording() bool                   { return false }
func (s *countingSpan) SetAttributes(...attribute.KeyValue) { s.sets++ }

func TestOutputIsNotMarshalledWhenTheSpanIsNotRecording(t *testing.T) {
	tracingtest.Install(t)
	tracing.SetContentCapture(true, 0)
	span := &countingSpan{Span: oteltrace.SpanFromContext(t.Context())}

	finish(span, &tool.Result{Status: tool.StatusSuccess, Data: map[string]any{"a": 1}}, nil)

	if span.sets != 0 {
		t.Fatalf("SetAttributes calls on a non-recording span = %d, want 0", span.sets)
	}
}
