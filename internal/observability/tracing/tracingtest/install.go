// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracingtest

import (
	"context"
	"sync"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func Install(t *testing.T, opts ...sdktrace.TracerProviderOption) *tracetest.InMemoryExporter {
	t.Helper()
	t.Setenv("SAM_TRACINGTEST_SERIAL", "1")
	exp := tracetest.NewInMemoryExporter()
	proc := tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(exp), true)
	base := []sdktrace.TracerProviderOption{
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(proc),
	}
	tp := sdktrace.NewTracerProvider(append(base, opts...)...)
	counting := CountEnds(tp)
	t.Cleanup(tracing.Install(counting))
	t.Cleanup(tracing.InstallRelaySink(func(spans []sdktrace.ReadOnlySpan) {
		for _, s := range spans {
			proc.OnEnd(s)
		}
	}))
	tracing.SetContentCapture(true, 0)
	tracing.SetUserIDMode(tracing.UserIDModeRaw, nil)
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		tracing.SetUserIDMode(tracing.UserIDModeRaw, nil)
		_ = tp.Shutdown(context.Background())
		if n := counting.SpansEndedMoreThanOnce(); n != 0 {
			t.Errorf("%d spans were ended more than once", n)
		}
	})
	return exp
}

func SetInboundMode(t *testing.T, mode tracing.InboundMode) {
	t.Helper()
	tracing.SetInboundMode(mode)
	t.Cleanup(func() { tracing.SetInboundMode(tracing.DefaultInboundMode) })
}

type EndNotifier struct {
	mu    sync.Mutex
	names []string

	signal chan struct{}
}

func NewEndNotifier() *EndNotifier {
	return &EndNotifier{signal: make(chan struct{}, 1)}
}

func (n *EndNotifier) Signal() <-chan struct{} { return n.signal }

func (n *EndNotifier) Take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	names := n.names
	n.names = nil
	return names
}

func (n *EndNotifier) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	n.mu.Lock()
	for _, s := range spans {
		n.names = append(n.names, s.Name())
	}
	n.mu.Unlock()
	select {
	case n.signal <- struct{}{}:
	default:
	}
	return nil
}

func (n *EndNotifier) Shutdown(context.Context) error { return nil }
