// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func TestInjectHTTPHeaders(t *testing.T) {
	tracingtest.Install(t)
	ctx, parent := startParent(t)
	defer parent.End()
	want := traceparentFor(trace.SpanContextFromContext(ctx), "01")

	tests := []struct {
		name       string
		ctx        context.Context
		propagate  bool
		in         http.Header
		wantHeader http.Header
	}{
		{
			name:       "valid span sets traceparent",
			ctx:        ctx,
			propagate:  true,
			in:         http.Header{},
			wantHeader: http.Header{"Traceparent": {want}},
		},
		{
			name:       "no span leaves headers untouched",
			ctx:        context.Background(),
			propagate:  true,
			in:         http.Header{"Traceparent": {"keep"}},
			wantHeader: http.Header{"Traceparent": {"keep"}},
		},
		{
			name:       "switch off leaves headers untouched",
			ctx:        ctx,
			propagate:  false,
			in:         http.Header{"Tracestate": {"vendor=1"}},
			wantHeader: http.Header{"Tracestate": {"vendor=1"}},
		},
		{
			name:       "tracestate is removed",
			ctx:        ctx,
			propagate:  true,
			in:         http.Header{"Tracestate": {"vendor=1"}, "X-Other": {"1"}},
			wantHeader: http.Header{"Traceparent": {want}, "X-Other": {"1"}},
		},
		{
			name:       "existing traceparent is overwritten",
			ctx:        ctx,
			propagate:  true,
			in:         http.Header{"Traceparent": {"00-stale"}},
			wantHeader: http.Header{"Traceparent": {want}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracing.SetTraceContextPropagation(tt.propagate)
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
			tracing.InjectHTTPHeaders(tt.ctx, tt.in)
			if diff := cmp.Diff(tt.wantHeader, tt.in); diff != "" {
				t.Errorf("headers mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInjectHTTPHeaders_NilHeaderIsIgnored(t *testing.T) {
	tracingtest.Install(t)
	ctx, parent := startParent(t)
	defer parent.End()
	tracing.InjectHTTPHeaders(ctx, nil)
}
