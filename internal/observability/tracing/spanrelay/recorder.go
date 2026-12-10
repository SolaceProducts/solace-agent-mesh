// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spanrelay

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type collector struct {
	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

func (c *collector) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spans = append(c.spans, spans...)
	return nil
}

func (c *collector) Shutdown(context.Context) error { return nil }

func (c *collector) take() []sdktrace.ReadOnlySpan {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.spans)
}

type Recorder struct {
	tp          *sdktrace.TracerProvider
	collected   *collector
	restoreTP   func()
	prevCapture bool
	prevMax     int
	prevPropag  bool
	once        sync.Once
}

func StartRecording(ctx context.Context, cfg *Config) (context.Context, *Recorder) {
	if cfg == nil {
		return ctx, nil
	}
	c := &collector{}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
		sdktrace.WithSyncer(c),
	)
	r := &Recorder{
		tp:          tp,
		collected:   c,
		prevCapture: tracing.CaptureContent(),
		prevMax:     tracing.ContentMaxBytes(),
		prevPropag:  tracing.PropagatesTraceContext(),
	}
	r.restoreTP = tracing.Install(tp)
	remote := tracing.ExtractTraceParent(ctx, cfg.TraceParent, "")
	if !trace.SpanContextFromContext(remote).IsValid() {
		r.restoreTP()
		_ = tp.Shutdown(ctx)
		return ctx, nil
	}
	tracing.SetContentCapture(cfg.CaptureContent, cfg.ContentMaxBytes)
	tracing.SetTraceContextPropagation(cfg.PropagateTraceContext)
	return remote, r
}

func (r *Recorder) Finish(ctx context.Context) (spans []Span, dropped int) {
	if r == nil {
		return nil, 0
	}
	r.once.Do(func() {
		_ = r.tp.Shutdown(ctx)
		r.restoreTP()
		tracing.SetContentCapture(r.prevCapture, r.prevMax)
		tracing.SetTraceContextPropagation(r.prevPropag)
	})
	ended := r.collected.take()
	slices.SortStableFunc(ended, func(a, b sdktrace.ReadOnlySpan) int { return a.StartTime().Compare(b.StartTime()) })
	return capSpans(ended)
}

func capSpans(ended []sdktrace.ReadOnlySpan) ([]Span, int) {
	var kept []Span
	size := 2
	for _, s := range ended {
		if len(kept) == MaxSpans {
			break
		}
		encoded := encodeSpan(s)
		data, err := json.Marshal(encoded)
		if err != nil || size+len(data)+1 > MaxBytes {
			break
		}
		size += len(data) + 1
		kept = append(kept, encoded)
	}
	return kept, len(ended) - len(kept)
}
