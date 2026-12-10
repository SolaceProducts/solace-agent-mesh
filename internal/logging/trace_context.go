// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package logging

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

const (
	traceIDLogKey = "trace_id"
	spanIDLogKey  = "span_id"
)

type traceContextHandler struct{ inner slog.Handler }

func withTraceContext(h slog.Handler) slog.Handler {
	return traceContextHandler{inner: h}
}

func (h traceContextHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h traceContextHandler) Handle(ctx context.Context, r slog.Record) error {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return h.inner.Handle(ctx, r)
	}
	withIDs := r.Clone()
	withIDs.AddAttrs(
		slog.String(traceIDLogKey, sc.TraceID().String()),
		slog.String(spanIDLogKey, sc.SpanID().String()),
	)
	return h.inner.Handle(ctx, withIDs)
}

func (h traceContextHandler) JSONHandlerInside() bool {
	_, ok := h.inner.(*slog.JSONHandler)
	return ok
}

func (h traceContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return traceContextHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h traceContextHandler) WithGroup(name string) slog.Handler {
	return traceContextHandler{inner: h.inner.WithGroup(name)}
}
