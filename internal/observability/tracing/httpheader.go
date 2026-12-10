// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"
	"net/http"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func InjectHTTPHeaders(ctx context.Context, h http.Header) {
	if h == nil || !PropagatesTraceContext() {
		return
	}
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return
	}
	carrier := propagation.MapCarrier{}
	propagator().Inject(ctx, carrier)
	traceParent, ok := carrier[PropTraceParent]
	if !ok {
		return
	}
	h.Del(PropTraceState)
	h.Set(PropTraceParent, traceParent)
}
