// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracingtest

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel/trace"
)

type Provider struct {
	trace.TracerProvider
	mu   sync.Mutex
	ends map[trace.SpanID]int
}

func CountEnds(inner trace.TracerProvider) *Provider {
	return &Provider{TracerProvider: inner, ends: map[trace.SpanID]int{}}
}

func (p *Provider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return countingTracer{Tracer: p.TracerProvider.Tracer(name, opts...), provider: p}
}

func (p *Provider) EndCalls() map[trace.SpanID]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[trace.SpanID]int, len(p.ends))
	for id, n := range p.ends {
		out[id] = n
	}
	return out
}

func (p *Provider) SpansEndedMoreThanOnce() int {
	repeated := 0
	for _, n := range p.EndCalls() {
		if n > 1 {
			repeated++
		}
	}
	return repeated
}

func (p *Provider) recordEnd(id trace.SpanID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ends[id]++
}

type countingTracer struct {
	trace.Tracer
	provider *Provider
}

func (t countingTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	ctx, span := t.Tracer.Start(ctx, name, opts...)
	wrapped := &countingSpan{Span: span, provider: t.provider}
	return trace.ContextWithSpan(ctx, wrapped), wrapped
}

type countingSpan struct {
	trace.Span
	provider *Provider
}

func (s *countingSpan) End(opts ...trace.SpanEndOption) {
	s.provider.recordEnd(s.SpanContext().SpanID())
	s.Span.End(opts...)
}
