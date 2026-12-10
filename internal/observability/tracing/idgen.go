// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"
	crand "crypto/rand"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type samTraceIDKey struct{}

func WithSAMTraceID(ctx context.Context, samTraceID string) context.Context {
	id, err := uuid.Parse(samTraceID)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, samTraceIDKey{}, trace.TraceID(id))
}

func NewIDGenerator() sdktrace.IDGenerator {
	return &idGenerator{}
}

type idGenerator struct{}

func (g *idGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	if tid, ok := ctx.Value(samTraceIDKey{}).(trace.TraceID); ok && tid.IsValid() {
		return tid, g.randomSpanID()
	}
	var tid trace.TraceID
	for !tid.IsValid() {
		_, _ = crand.Read(tid[:])
	}
	return tid, g.randomSpanID()
}

func (g *idGenerator) NewSpanID(_ context.Context, _ trace.TraceID) trace.SpanID {
	return g.randomSpanID()
}

func (g *idGenerator) randomSpanID() trace.SpanID {
	var sid trace.SpanID
	for !sid.IsValid() {
		_, _ = crand.Read(sid[:])
	}
	return sid
}
