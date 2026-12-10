// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"context"
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func withTraceContext(ctx context.Context, headers http.Header) http.Header {
	if !trace.SpanContextFromContext(ctx).IsValid() || !tracing.PropagatesTraceContext() {
		return headers
	}
	out := headers.Clone()
	if out == nil {
		out = make(http.Header)
	}
	tracing.InjectHTTPHeaders(ctx, out)
	return out
}

func withClientSpans(base http.RoundTripper) http.RoundTripper {
	return tracing.Transport(base, tracing.TransportOptions{})
}

func detachedFromSpan(ctx context.Context) context.Context {
	return trace.ContextWithSpanContext(ctx, trace.SpanContext{})
}
