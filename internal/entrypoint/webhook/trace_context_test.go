// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package webhook

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	callerTraceHex    = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerTraceParent = "00-" + callerTraceHex + "-00f067aa0ba902b7-01"
	callerTraceUUID   = "4bf92f35-77b3-4da6-a3ce-929d0e0e4736"
)

func TestWebhookContinuesTheCallersTraceUnderItsOwnSAMTraceID(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	rig := newWebhookRig(t, map[string]any{"routes": []any{tokenRoute("/token", "Orchestrator")}})
	ch := make(chan agentRequest, 1)
	rig.startAgent("Orchestrator", ch)

	headers := bearer("dev-webhook-token")
	headers[tracing.PropTraceParent] = callerTraceParent
	headers[tracing.PropTraceState] = "vendor=x"
	resp := rig.post("/token", `{"message":"hello"}`, headers)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", resp.StatusCode)
	}
	_ = resp.Body.Close()

	select {
	case got := <-ch:
		if got.props.TraceID == callerTraceUUID || !idgen.IsCanonical(got.props.TraceID) {
			t.Errorf("published trace id = %q, want a new canonical id SAM minted, never the caller's", got.props.TraceID)
		}
		if !strings.HasPrefix(got.props.TraceParent, "00-"+callerTraceHex+"-") {
			t.Errorf("published traceparent = %q, want the caller's trace id %s", got.props.TraceParent, callerTraceHex)
		}
		if got.props.TraceState != "vendor=x" {
			t.Errorf("published tracestate = %q, want the caller's vendor=x", got.props.TraceState)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent never received the webhook task")
	}
}
