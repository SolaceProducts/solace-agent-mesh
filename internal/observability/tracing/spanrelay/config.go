// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spanrelay

import (
	"context"

	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type Config struct {
	TraceParent           string `json:"traceparent"`
	CaptureContent        bool   `json:"capture_content"`
	ContentMaxBytes       int    `json:"content_max_bytes"`
	PropagateTraceContext bool   `json:"propagate_trace_context"`
}

func ConfigFor(ctx context.Context) *Config {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() || !span.SpanContext().IsSampled() {
		return nil
	}
	props := map[string]string{}
	tracing.Inject(ctx, props)
	traceParent := props[tracing.PropTraceParent]
	if traceParent == "" {
		return nil
	}
	return &Config{
		TraceParent:           traceParent,
		CaptureContent:        tracing.CaptureContent(),
		ContentMaxBytes:       tracing.ContentMaxBytes(),
		PropagateTraceContext: tracing.PropagatesTraceContext(),
	}
}
