// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"slices"
	"sync"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func relayedStub(name string) sdktrace.ReadOnlySpan {
	return tracetest.SpanStub{Name: name}.Snapshot()
}

func TestExportRelayed_ReachesTheInstalledSink(t *testing.T) {
	var mu sync.Mutex
	var got []string
	t.Cleanup(tracing.InstallRelaySink(func(spans []sdktrace.ReadOnlySpan) {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range spans {
			got = append(got, s.Name())
		}
	}))

	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{relayedStub("a"), relayedStub("b")})

	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("sink received %v, want [a b]", got)
	}
}

func TestExportRelayed_WithoutASinkIsANoOp(t *testing.T) {
	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{relayedStub("a")})
}

func TestInstallRelaySink_RestoreBringsBackThePreviousSink(t *testing.T) {
	var first, second int
	restoreFirst := tracing.InstallRelaySink(func([]sdktrace.ReadOnlySpan) { first++ })
	defer restoreFirst()
	restoreSecond := tracing.InstallRelaySink(func([]sdktrace.ReadOnlySpan) { second++ })

	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{relayedStub("a")})
	restoreSecond()
	tracing.ExportRelayed([]sdktrace.ReadOnlySpan{relayedStub("b")})

	if first != 1 || second != 1 {
		t.Fatalf("first sink calls = %d, second sink calls = %d, want 1 and 1", first, second)
	}
}
