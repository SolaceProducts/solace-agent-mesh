// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"context"
	"errors"
	"sync"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type fanOutProcessor []sdktrace.SpanProcessor

func (f fanOutProcessor) OnStart(parent context.Context, s sdktrace.ReadWriteSpan) {
	for _, p := range f {
		p.OnStart(parent, s)
	}
}

func (f fanOutProcessor) OnEnd(s sdktrace.ReadOnlySpan) {
	for _, p := range f {
		p.OnEnd(s)
	}
}

func (f fanOutProcessor) Shutdown(ctx context.Context) error {
	return f.callConcurrently(func(p sdktrace.SpanProcessor) error { return p.Shutdown(ctx) })
}

func (f fanOutProcessor) ForceFlush(ctx context.Context) error {
	return f.callConcurrently(func(p sdktrace.SpanProcessor) error { return p.ForceFlush(ctx) })
}

func (f fanOutProcessor) callConcurrently(call func(sdktrace.SpanProcessor) error) error {
	errs := make([]error, len(f))
	var wg sync.WaitGroup
	for i, p := range f {
		wg.Go(func() { errs[i] = call(p) })
	}
	wg.Wait()
	return errors.Join(errs...)
}
