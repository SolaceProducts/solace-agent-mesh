// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	callerTraceIDHex = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpanIDHex  = "00f067aa0ba902b7"
	callerSampled    = "00-" + callerTraceIDHex + "-" + callerSpanIDHex + "-01"
	callerNotSampled = "00-" + callerTraceIDHex + "-" + callerSpanIDHex + "-00"
)

func installInbound(t *testing.T, mode tracing.InboundMode, opts ...sdktrace.TracerProviderOption) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	base := []sdktrace.TracerProviderOption{
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp)),
	}
	tp := sdktrace.NewTracerProvider(append(base, opts...)...)
	t.Cleanup(tracing.Install(tp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	tracing.SetInboundMode(mode)
	t.Cleanup(func() { tracing.SetInboundMode(tracing.DefaultInboundMode) })
	return exp
}

func startRequestSpan(in tracing.Inbound, samTraceID string) trace.Span {
	ctx, opts := tracing.ContinueInbound(context.Background(), in)
	ctx = tracing.WithSAMTraceID(ctx, samTraceID)
	_, span := tracing.Tracer().Start(ctx, "sam.request", opts...)
	span.End()
	return span
}

func mustTraceID(t *testing.T, s string) trace.TraceID {
	t.Helper()
	id, err := trace.TraceIDFromHex(s)
	if err != nil {
		t.Fatalf("trace id %q: %v", s, err)
	}
	return id
}

func mustSpanID(t *testing.T, s string) trace.SpanID {
	t.Helper()
	id, err := trace.SpanIDFromHex(s)
	if err != nil {
		t.Fatalf("span id %q: %v", s, err)
	}
	return id
}

func TestContinueInbound_ParentModeMakesTheCallersSpanTheParentOverTheSAMTraceID(t *testing.T) {
	exp := installInbound(t, tracing.InboundModeParent)
	in := tracing.Inbound{TraceParent: callerSampled, TraceState: "vendor=x"}

	span := startRequestSpan(in, uuid.Must(uuid.NewV7()).String())

	stub := spanByName(t, exp, "sam.request")
	if got, want := stub.SpanContext.TraceID(), mustTraceID(t, callerTraceIDHex); got != want {
		t.Errorf("trace id = %s, want the caller's %s", got, want)
	}
	if got, want := stub.Parent.SpanID(), mustSpanID(t, callerSpanIDHex); got != want {
		t.Errorf("parent span id = %s, want the caller's %s", got, want)
	}
	if !stub.Parent.IsRemote() {
		t.Error("parent should be the remote caller span")
	}
	if len(stub.Links) != 0 {
		t.Errorf("links = %v, want none when the caller is the parent", stub.Links)
	}
	if got := span.SpanContext().TraceState().String(); got != "vendor=x" {
		t.Errorf("trace state = %q, want the caller's vendor=x", got)
	}
}

func TestContinueInbound_LinkModeStartsANewTraceLinkedToTheCaller(t *testing.T) {
	exp := installInbound(t, tracing.InboundModeLink)
	in := tracing.Inbound{TraceParent: callerSampled}
	samTraceID := uuid.Must(uuid.NewV7())

	startRequestSpan(in, samTraceID.String())

	stub := spanByName(t, exp, "sam.request")
	if got := stub.SpanContext.TraceID(); got != trace.TraceID(samTraceID) {
		t.Errorf("trace id = %s, want the SAM trace id %s", got, hexNoDash(samTraceID))
	}
	if stub.Parent.IsValid() {
		t.Errorf("parent = %s, want a new root", stub.Parent.SpanID())
	}
	if len(stub.Links) != 1 {
		t.Fatalf("links = %d, want 1", len(stub.Links))
	}
	link := stub.Links[0].SpanContext
	if link.TraceID() != mustTraceID(t, callerTraceIDHex) || link.SpanID() != mustSpanID(t, callerSpanIDHex) {
		t.Errorf("link = %s/%s, want the caller's span", link.TraceID(), link.SpanID())
	}
}

func TestContinueInbound_IgnoresAMissingOrMalformedTraceParent(t *testing.T) {
	for _, mode := range []tracing.InboundMode{tracing.InboundModeParent, tracing.InboundModeLink} {
		for _, tp := range []string{"", "garbage", "00-00000000000000000000000000000000-" + callerSpanIDHex + "-01"} {
			t.Run(string(mode)+"/"+tp, func(t *testing.T) {
				exp := installInbound(t, mode)
				in := tracing.Inbound{TraceParent: tp}
				samTraceID := uuid.Must(uuid.NewV7())

				startRequestSpan(in, samTraceID.String())

				stub := spanByName(t, exp, "sam.request")
				if stub.Parent.IsValid() || len(stub.Links) != 0 {
					t.Errorf("parent valid = %v, links = %d; want a plain root", stub.Parent.IsValid(), len(stub.Links))
				}
				if got := stub.SpanContext.TraceID(); got != trace.TraceID(samTraceID) {
					t.Errorf("trace id = %s, want the SAM trace id", got)
				}
			})
		}
	}
}

func TestContinueInbound_DoesNothingWhileTracingIsOff(t *testing.T) {
	in := tracing.Inbound{TraceParent: callerSampled}

	ctx, opts := tracing.ContinueInbound(context.Background(), in)

	if trace.SpanContextFromContext(ctx).IsValid() || len(opts) != 0 {
		t.Error("with no tracer provider installed the caller's context must be ignored")
	}
}

func TestContinueInbound_ParentModeFollowsTheCallersSampledFlag(t *testing.T) {
	tests := []struct {
		name        string
		traceParent string
		ratio       float64
		want        bool
	}{
		{"sampled caller beats a zero ratio", callerSampled, 0, true},
		{"unsampled caller beats a full ratio", callerNotSampled, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installInbound(t, tracing.InboundModeParent,
				sdktrace.WithSampler(sdktrace.ParentBased(tracing.RatioSampler(tt.ratio))))
			in := tracing.Inbound{TraceParent: tt.traceParent}

			span := startRequestSpan(in, uuid.Must(uuid.NewV7()).String())

			if got := span.SpanContext().IsSampled(); got != tt.want {
				t.Errorf("sampled = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestContinueInbound_LinkModeAppliesTheSAMRatio(t *testing.T) {
	installInbound(t, tracing.InboundModeLink,
		sdktrace.WithSampler(sdktrace.ParentBased(tracing.RatioSampler(0))))

	span := startRequestSpan(tracing.Inbound{TraceParent: callerSampled}, uuid.Must(uuid.NewV7()).String())

	if span.SpanContext().IsSampled() {
		t.Error("a linked caller's sampled flag must not override sample_ratio 0")
	}
}

func traceStateOfLength(n int) string {
	first := n - len("a=,b=,c=") - 2*168
	return "a=" + strings.Repeat("x", first) + ",b=" + strings.Repeat("x", 168) + ",c=" + strings.Repeat("x", 168)
}

func TestContinueInbound_DropsATraceStateLongerThan512Bytes(t *testing.T) {
	tests := []struct {
		name   string
		length int
		kept   bool
	}{
		{"512 bytes kept", 512, true},
		{"513 bytes dropped", 513, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := installInbound(t, tracing.InboundModeParent)
			traceState := traceStateOfLength(tt.length)
			if len(traceState) != tt.length {
				t.Fatalf("fixture length = %d, want %d", len(traceState), tt.length)
			}
			want := ""
			if tt.kept {
				want = traceState
			}

			span := startRequestSpan(tracing.Inbound{TraceParent: callerSampled, TraceState: traceState}, uuid.Must(uuid.NewV7()).String())

			if got := span.SpanContext().TraceState().String(); got != want {
				t.Errorf("trace state length = %d, want %d", len(got), len(want))
			}
			if got, want := spanByName(t, exp, "sam.request").Parent.SpanID(), mustSpanID(t, callerSpanIDHex); got != want {
				t.Errorf("parent span id = %s, want the caller's %s even when its tracestate is dropped", got, want)
			}
		})
	}
}

func TestContinueInbound_LinkModeStartsANewRootUnderAnActiveSpan(t *testing.T) {
	exp := installInbound(t, tracing.InboundModeLink)
	outer, outerSpan := tracing.Tracer().Start(context.Background(), "outer")
	defer outerSpan.End()
	samTraceID := uuid.Must(uuid.NewV7())

	ctx, opts := tracing.ContinueInbound(outer, tracing.Inbound{TraceParent: callerSampled})
	ctx = tracing.WithSAMTraceID(ctx, samTraceID.String())
	_, span := tracing.Tracer().Start(ctx, "sam.request", opts...)
	span.End()

	stub := spanByName(t, exp, "sam.request")
	if stub.Parent.IsValid() {
		t.Errorf("parent = %s, want a new root rather than the active span", stub.Parent.SpanID())
	}
	if got := stub.SpanContext.TraceID(); got != trace.TraceID(samTraceID) {
		t.Errorf("trace id = %s, want the SAM trace id %s", got, hexNoDash(samTraceID))
	}
}
