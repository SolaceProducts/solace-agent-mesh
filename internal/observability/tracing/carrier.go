// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	PropTraceParent = "traceparent"
	PropTraceState  = "tracestate"
)

func Inject(ctx context.Context, props map[string]string) {
	if props == nil {
		return
	}
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return
	}
	delete(props, PropTraceState)
	propagator().Inject(ctx, propagation.MapCarrier(props))
}

func Extract(ctx context.Context, props map[string]string) context.Context {
	if len(props) == 0 {
		return ctx
	}
	return propagator().Extract(ctx, propagation.MapCarrier(props))
}

func ExtractTraceParent(ctx context.Context, traceparent, tracestate string) context.Context {
	if traceparent == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{PropTraceParent: traceparent}
	if tracestate != "" {
		carrier[PropTraceState] = tracestate
	}
	return propagator().Extract(ctx, carrier)
}
