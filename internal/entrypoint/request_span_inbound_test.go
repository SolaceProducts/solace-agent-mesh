// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	callerTraceHex     = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpanHex      = "00f067aa0ba902b7"
	callerTraceParent  = "00-" + callerTraceHex + "-" + callerSpanHex + "-01"
	callerSAMTraceUUID = "4bf92f35-77b3-4da6-a3ce-929d0e0e4736"
)

func submitFromCaller(t *testing.T, taskID string) submittedRequest {
	t.Helper()
	brk := newConnectedDevBroker(t)
	return submitThrough(t, brk, observability.NewInstrumentedBroker(brk), taskID,
		WithInboundTraceContext(callerTraceParent, "vendor=x"))
}

func TestSubmitTaskContinuesTheCallersTraceUnderItsOwnSAMTraceID(t *testing.T) {
	exp := installRequestSpanTracing(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	req := submitFromCaller(t, "task-inbound-parent")

	samTraceID := req.sent.UserProperties[a2a.PropTraceID]
	if samTraceID == callerSAMTraceUUID || !idgen.IsCanonical(samTraceID) {
		t.Fatalf("published SAM trace id = %q, want a new one SAM minted, never the caller's", samTraceID)
	}
	if got := req.sent.UserProperties[tracing.PropTraceParent]; !strings.HasPrefix(got, "00-"+callerTraceHex+"-") {
		t.Errorf("published traceparent = %q, want the caller's trace id %s", got, callerTraceHex)
	}
	if got := req.sent.UserProperties[tracing.PropTraceState]; got != "vendor=x" {
		t.Errorf("published tracestate = %q, want the caller's vendor=x", got)
	}

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	span := requestSpan(t, exp, req.taskID)
	if got := span.SpanContext.TraceID().String(); got != callerTraceHex {
		t.Errorf("request span trace id = %s, want the caller's %s", got, callerTraceHex)
	}
	if got := span.Parent.SpanID().String(); got != callerSpanHex {
		t.Errorf("request span parent = %s, want the caller's span %s", got, callerSpanHex)
	}
	if got := spanAttr(span, tracing.AttrSAMTraceID); got != samTraceID {
		t.Errorf("sam.trace_id = %q, want the SAM trace id %q", got, samTraceID)
	}
}

func TestSubmitTaskLinksTheCallersTraceByDefault(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitFromCaller(t, "task-inbound-link")

	samTraceID := req.sent.UserProperties[a2a.PropTraceID]
	if samTraceID == callerSAMTraceUUID || !idgen.IsCanonical(samTraceID) {
		t.Fatalf("published SAM trace id = %q, want a new one SAM minted", samTraceID)
	}

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	span := requestSpan(t, exp, req.taskID)
	if got, want := span.SpanContext.TraceID().String(), strings.ReplaceAll(samTraceID, "-", ""); got != want {
		t.Errorf("request span trace id = %s, want the SAM trace id %s", got, want)
	}
	if span.Parent.IsValid() {
		t.Errorf("request span parent = %s, want a new root", span.Parent.SpanID())
	}
	if len(span.Links) != 1 {
		t.Fatalf("request span links = %d, want 1", len(span.Links))
	}
	if got := span.Links[0].SpanContext; got.TraceID().String() != callerTraceHex || got.SpanID().String() != callerSpanHex {
		t.Errorf("link = %s/%s, want the caller's span", got.TraceID(), got.SpanID())
	}
}

func TestSubmitTaskIgnoresTheCallersTraceWhileTracingIsOff(t *testing.T) {
	req := submitFromCaller(t, "task-inbound-off")

	if got := req.sent.UserProperties[a2a.PropTraceID]; got == callerSAMTraceUUID || !idgen.IsCanonical(got) {
		t.Errorf("published SAM trace id = %q, want a new one SAM minted", got)
	}
	if got := req.sent.UserProperties[tracing.PropTraceParent]; got != "" {
		t.Errorf("traceparent = %q with tracing off, want none", got)
	}
}
