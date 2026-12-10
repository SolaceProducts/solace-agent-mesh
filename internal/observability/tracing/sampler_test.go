// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/google/uuid"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const sampleCount = 20000

func sampledShare(s sdktrace.Sampler, ids []uuid.UUID) float64 {
	n := 0
	for _, id := range ids {
		res := s.ShouldSample(sdktrace.SamplingParameters{
			ParentContext: context.Background(),
			TraceID:       trace.TraceID(id),
		})
		if res.Decision == sdktrace.RecordAndSample {
			n++
		}
	}
	return float64(n) / float64(len(ids))
}

func TestRatioSampler_SamplesTheConfiguredShareOfUUIDTraceIDsDespiteTheirFixedVariantBits(t *testing.T) {
	t.Parallel()
	idsByKind := map[string][]uuid.UUID{"uuid.New": nil, "uuid.NewV7": nil, "random 16 bytes": nil}
	for range sampleCount {
		idsByKind["uuid.New"] = append(idsByKind["uuid.New"], uuid.Must(uuid.NewRandom())) //nolint:forbidigo // UUIDv4 is the version under test
		idsByKind["uuid.NewV7"] = append(idsByKind["uuid.NewV7"], uuid.Must(uuid.NewV7()))
		var id uuid.UUID
		if _, err := rand.Read(id[:]); err != nil {
			t.Fatalf("crypto/rand: %v", err)
		}
		idsByKind["random 16 bytes"] = append(idsByKind["random 16 bytes"], id)
	}

	tests := []struct {
		kind  string
		ratio float64
	}{
		{"uuid.New", 0.1},
		{"uuid.New", 0.5},
		{"uuid.NewV7", 0.1},
		{"uuid.NewV7", 0.5},
		{"random 16 bytes", 0.1},
		{"random 16 bytes", 0.5},
	}
	for _, tt := range tests {
		got := sampledShare(tracing.RatioSampler(tt.ratio), idsByKind[tt.kind])
		if got < tt.ratio-0.02 || got > tt.ratio+0.02 {
			t.Errorf("share of %s IDs sampled at ratio %v = %v, want within 0.02 of %v", tt.kind, tt.ratio, got, tt.ratio)
		}
	}
}

func TestRatioSampler_BoundaryRatios(t *testing.T) {
	t.Parallel()
	ids := make([]uuid.UUID, 1000)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7())
	}
	tests := []struct {
		ratio float64
		want  float64
	}{
		{0, 0},
		{-1, 0},
		{1, 1},
		{2, 1},
	}
	for _, tt := range tests {
		if got := sampledShare(tracing.RatioSampler(tt.ratio), ids); got != tt.want {
			t.Errorf("share sampled at ratio %v = %v, want %v", tt.ratio, got, tt.want)
		}
	}
}

func TestRatioSampler_DecisionDependsOnlyOnTheTraceID(t *testing.T) {
	t.Parallel()
	a, b := tracing.RatioSampler(0.3), tracing.RatioSampler(0.3)
	for range 1000 {
		id := uuid.Must(uuid.NewV7())
		p := sdktrace.SamplingParameters{ParentContext: context.Background(), TraceID: trace.TraceID(id)}
		if got, want := a.ShouldSample(p).Decision, b.ShouldSample(p).Decision; got != want {
			t.Fatalf("trace %s: samplers disagree, got %v and %v", id, got, want)
		}
	}
}

func TestRatioSampler_Description(t *testing.T) {
	t.Parallel()
	if got, want := tracing.RatioSampler(0.25).Description(), "SAMTraceIDRatio{0.25}"; got != want {
		t.Errorf("Description() = %q, want %q", got, want)
	}
}

func recordingProvider(t *testing.T, ratio float64) (*sdktrace.TracerProvider, *tracetest.InMemoryExporter) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.ParentBased(tracing.RatioSampler(ratio))),
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return tp, exp
}

func TestRatioSampler_ExportsByRatio(t *testing.T) {
	t.Parallel()
	tests := []struct {
		ratio float64
		want  int
	}{
		{0, 0},
		{1, 1},
	}
	for _, tt := range tests {
		tp, exp := recordingProvider(t, tt.ratio)
		_, span := tp.Tracer("t").Start(context.Background(), "root")
		span.End()
		if got := len(exp.GetSpans()); got != tt.want {
			t.Errorf("spans exported at ratio %v = %d, want %d", tt.ratio, got, tt.want)
		}
	}
}

func TestSamplingDecisionCrossesProcessBoundaries(t *testing.T) {
	const (
		acceptedAtHalf = "018f0000-0000-7000-9fff-ffffffffffff"
		rejectedAtHalf = "018f0000-0000-7000-a000-000000000000"
	)
	tests := []struct {
		name          string
		ratio         float64
		childRatio    float64
		samTraceID    string
		wantSuffix    string
		wantChildSpan int
	}{
		{"ratio 0 drops", 0, 1, acceptedAtHalf, "-00", 0},
		{"ratio 0.5 drops a rejected ID", 0.5, 1, rejectedAtHalf, "-00", 0},
		{"ratio 0.5 keeps an accepted ID", 0.5, 0, acceptedAtHalf, "-01", 1},
		{"ratio 1 keeps everything", 1, 0, rejectedAtHalf, "-01", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rootProvider, _ := recordingProvider(t, tt.ratio)
			restore := tracing.Install(rootProvider)
			ctx := tracing.WithSAMTraceID(context.Background(), tt.samTraceID)
			ctx, root := tracing.Tracer().Start(ctx, "root")
			props := map[string]string{}
			tracing.Inject(ctx, props)
			root.End()
			restore()

			if got := props[tracing.PropTraceParent]; !strings.HasSuffix(got, tt.wantSuffix) {
				t.Errorf("traceparent = %q, want suffix %q", got, tt.wantSuffix)
			}

			childProvider, childExp := recordingProvider(t, tt.childRatio)
			t.Cleanup(tracing.Install(childProvider))
			parent := tracing.Extract(context.Background(), props)
			_, child := tracing.Tracer().Start(parent, "child")
			child.End()
			if got := len(childExp.GetSpans()); got != tt.wantChildSpan {
				t.Errorf("child spans exported by a ratio-%v process = %d, want %d", tt.childRatio, got, tt.wantChildSpan)
			}
		})
	}
}
