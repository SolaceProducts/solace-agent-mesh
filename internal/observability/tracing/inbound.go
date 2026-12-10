// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"
	"sync/atomic"

	"go.opentelemetry.io/otel/trace"
)

type InboundMode string

const (
	InboundModeParent InboundMode = "parent"
	InboundModeLink   InboundMode = "link"

	DefaultInboundMode = InboundModeLink

	maxInboundTraceState = 512
)

var inboundMode atomic.Value

func init() { SetInboundMode(DefaultInboundMode) }

func SetInboundMode(mode InboundMode) {
	if mode == "" {
		mode = DefaultInboundMode
	}
	inboundMode.Store(mode)
}

func currentInboundMode() InboundMode { return inboundMode.Load().(InboundMode) }

type Inbound struct {
	TraceParent string
	TraceState  string
}

func (in Inbound) spanContext() trace.SpanContext {
	if len(in.TraceState) > maxInboundTraceState {
		in.TraceState = ""
	}
	return trace.SpanContextFromContext(ExtractTraceParent(context.Background(), in.TraceParent, in.TraceState))
}

func ContinueInbound(ctx context.Context, in Inbound) (context.Context, []trace.SpanStartOption) {
	sc := in.spanContext()
	if !sc.IsValid() {
		return ctx, nil
	}
	if currentInboundMode() == InboundModeLink {
		return ctx, []trace.SpanStartOption{trace.WithNewRoot(), trace.WithLinks(trace.Link{SpanContext: sc})}
	}
	return trace.ContextWithRemoteSpanContext(ctx, sc), nil
}

var preferBrokerTraceContext atomic.Bool

func SetBrokerTraceContext(prefer bool) { preferBrokerTraceContext.Store(prefer) }

func PrefersBrokerTraceContext() bool { return preferBrokerTraceContext.Load() }
