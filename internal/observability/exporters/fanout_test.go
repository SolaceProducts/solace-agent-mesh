// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type blockingExporter struct{ release chan struct{} }

func (e blockingExporter) ExportSpans(ctx context.Context, _ []sdktrace.ReadOnlySpan) error {
	select {
	case <-ctx.Done():
	case <-e.release:
	}
	return nil
}

func (e blockingExporter) Shutdown(context.Context) error { return nil }

type shutdownProbe struct {
	mu          sync.Mutex
	spans       int
	shutdownErr error
	shutdown    chan struct{}
}

func (e *shutdownProbe) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	e.mu.Lock()
	e.spans += len(spans)
	e.mu.Unlock()
	return nil
}

func (e *shutdownProbe) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	e.shutdownErr = ctx.Err()
	e.mu.Unlock()
	close(e.shutdown)
	return nil
}

func TestFanOutProcessor_ShutdownReachesLaterProcessorsBeforeTheDeadlineWhenTheFirstIsStuck(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		stuck := blockingExporter{release: make(chan struct{})}
		defer close(stuck.release)
		probe := &shutdownProbe{shutdown: make(chan struct{})}
		fan := fanOutProcessor{sdktrace.NewBatchSpanProcessor(stuck), sdktrace.NewBatchSpanProcessor(probe)}
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(fan))

		_, span := tp.Tracer("t").Start(t.Context(), "pending")
		span.End()

		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if err := tp.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Shutdown error = %v, want the stuck first exporter's context.DeadlineExceeded", err)
		}

		select {
		case <-probe.shutdown:
		case <-time.After(10 * time.Second):
			t.Fatal("the second exporter was never shut down")
		}
		probe.mu.Lock()
		defer probe.mu.Unlock()
		if probe.spans != 1 {
			t.Errorf("spans exported by the second exporter = %d, want 1", probe.spans)
		}
		if probe.shutdownErr != nil {
			t.Errorf("the second exporter's Shutdown context error = %v, want nil: the stuck first exporter spent the whole deadline before it ran", probe.shutdownErr)
		}
	})
}
