// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eventmesh

import (
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	producerTraceHex     = "4bf92f3577b34da6a3ce929d0e0e4736"
	producerTraceParent  = "00-" + producerTraceHex + "-00f067aa0ba902b7-01"
	producerAsSAMTraceID = "4bf92f35-77b3-4da6-a3ce-929d0e0e4736"
)

func newTracedGWEs(t *testing.T, n int, ackPolicy map[string]any) ([]gweOfEntrypoint, *store.DB, broker.Broker) {
	t.Helper()
	db, err := store.Open(store.TestDBURL(t), slog.Default())
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return newEntrypointGWEsPublishingVia(t, db, n, ackPolicy, observability.NewInstrumentedBroker)
}

func singleAgentRequest(t *testing.T, brk broker.Broker, q broker.Queue) *broker.Message {
	t.Helper()
	got := receiveAll(t, brk, q)
	if len(got) != 1 {
		t.Fatalf("agent requests = %d, want 1", len(got))
	}
	return got[0]
}

func requireCallersTraceUnderOwnSAMID(t *testing.T, props map[string]string, wantTraceState string) {
	t.Helper()
	got := props[a2a.PropTraceID]
	if got == producerAsSAMTraceID || !idgen.IsCanonical(got) {
		t.Errorf("published SAM trace id = %q, want a new canonical id SAM minted, never the producer's", got)
	}
	if tp := props[tracing.PropTraceParent]; !strings.HasPrefix(tp, "00-"+producerTraceHex+"-") {
		t.Errorf("published traceparent = %q, want the producer's trace id %s", tp, producerTraceHex)
	}
	if ts := props[tracing.PropTraceState]; ts != wantTraceState {
		t.Errorf("published tracestate = %q, want %q", ts, wantTraceState)
	}
}

func TestInboundTraceparentContinuesTheProducersTraceUnderItsOwnSAMTraceID(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	gwes, _, brk := newTracedGWEs(t, 1, map[string]any{"mode": "on_receive"})
	a := gwes[0].adapter
	requests := tapTopic(t, brk, "agent-requests", a2a.AgentRequestTopic("test", "TestAgent"))
	var acked, nacked atomic.Bool
	msg := inputEvent("evt-1", &acked, &nacked)
	msg.UserProperties = map[string]string{tracing.PropTraceParent: producerTraceParent, tracing.PropTraceState: "vendor=x"}

	if reason := a.transformMessage(t.Context(), a.cfg.EventHandlers[0], msg); reason != "" {
		t.Fatalf("refusal reason = %q", reason)
	}
	a.submitPass(t.Context())

	req := singleAgentRequest(t, brk, requests)
	requireCallersTraceUnderOwnSAMID(t, req.UserProperties, "vendor=x")
}

func TestStoredEventKeepsTheTraceContextForALaterSubmitUnderItsOwnSAMTraceID(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	gwes, _, brk := newTracedGWEs(t, 2, map[string]any{"mode": "on_receive"})
	a, b := gwes[0].adapter, gwes[1].adapter
	requests := tapTopic(t, brk, "agent-requests", a2a.AgentRequestTopic("test", "TestAgent"))
	var acked, nacked atomic.Bool
	msg := inputEvent("evt-1", &acked, &nacked)
	msg.UserProperties = map[string]string{tracing.PropTraceParent: producerTraceParent, tracing.PropTraceState: "vendor=x"}

	a.transformMessage(t.Context(), a.cfg.EventHandlers[0], msg)
	if got := receiveAll(t, brk, requests); len(got) != 0 {
		t.Fatalf("receiving pod submitted %d requests; only the leader submits", len(got))
	}
	rows, err := a.ingress.stored(t.Context(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored = %v (err %v)", rows, err)
	}
	if !strings.Contains(rows[0].Payload, producerTraceParent) {
		t.Fatalf("stored payload %q lacks the traceparent", rows[0].Payload)
	}
	if !strings.Contains(rows[0].Payload, `"traceState":"vendor=x"`) {
		t.Fatalf("stored payload %q lacks the tracestate", rows[0].Payload)
	}
	if reason := b.submitStored(t.Context(), rows[0]); reason != "" {
		t.Fatalf("submit refused: %q", reason)
	}

	req := singleAgentRequest(t, brk, requests)
	requireCallersTraceUnderOwnSAMID(t, req.UserProperties, "vendor=x")
}

func TestStoredEventWithoutTraceFieldsGetsAFreshTrace(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	gwes, _, brk := newTracedGWEs(t, 1, map[string]any{"mode": "on_receive"})
	a := gwes[0].adapter
	requests := tapTopic(t, brk, "agent-requests", a2a.AgentRequestTopic("test", "TestAgent"))
	var acked, nacked atomic.Bool

	a.transformMessage(t.Context(), a.cfg.EventHandlers[0], inputEvent("evt-1", &acked, &nacked))
	rows, err := a.ingress.stored(t.Context(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored = %v (err %v)", rows, err)
	}
	if strings.Contains(rows[0].Payload, "traceParent") {
		t.Fatalf("payload %q carries trace fields for a message without them", rows[0].Payload)
	}
	if reason := a.submitStored(t.Context(), rows[0]); reason != "" {
		t.Fatalf("submit refused: %q", reason)
	}

	req := singleAgentRequest(t, brk, requests)
	got := req.UserProperties[a2a.PropTraceID]
	if !idgen.IsCanonical(got) || got == producerAsSAMTraceID {
		t.Errorf("published SAM trace id = %q, want a fresh canonical id", got)
	}
	if tp := req.UserProperties[tracing.PropTraceParent]; strings.Contains(tp, producerTraceHex) {
		t.Errorf("published traceparent = %q, want no producer trace", tp)
	}
}

func previousReleaseRow(t *testing.T) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"handler":    "h1",
		"target":     "TestAgent",
		"targetType": "agent",
		"message":    a2a.Message{Role: "user", Parts: []a2a.Part{a2a.NewTextPart("approve order 42?")}},
	})
	if err != nil {
		t.Fatalf("encode row: %v", err)
	}
	return string(payload)
}

func TestStoredRowFromThePreviousReleaseIsSubmittedUnderAFreshTrace(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	gwes, _, brk := newTracedGWEs(t, 1, map[string]any{"mode": "on_receive"})
	a := gwes[0].adapter
	requests := tapTopic(t, brk, "agent-requests", a2a.AgentRequestTopic("test", "TestAgent"))

	if _, err := a.ingress.store(t.Context(), "h1/evt-old", idgen.New(), previousReleaseRow(t)); err != nil {
		t.Fatalf("store previous-release row: %v", err)
	}
	a.submitPass(t.Context())

	req := singleAgentRequest(t, brk, requests)
	if got := req.UserProperties[a2a.PropTraceID]; !idgen.IsCanonical(got) {
		t.Errorf("published SAM trace id = %q, want a fresh canonical id", got)
	}
	tp := req.UserProperties[tracing.PropTraceParent]
	if tp == "" || strings.Contains(tp, producerTraceHex) {
		t.Errorf("published traceparent = %q, want SAM's own fresh trace", tp)
	}
}

func TestDeferredEventKeepsTheTraceContextForALaterSubmitUnderItsOwnSAMTraceID(t *testing.T) {
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	gwes, _, brk := newTracedGWEs(t, 2, onCompletion("nack"))
	a, b := gwes[0].adapter, gwes[1].adapter
	requests := tapTopic(t, brk, "agent-requests", a2a.AgentRequestTopic("test", "TestAgent"))
	var acked, nacked atomic.Bool
	msg := inputEvent("evt-1", &acked, &nacked)
	msg.UserProperties = map[string]string{tracing.PropTraceParent: producerTraceParent, tracing.PropTraceState: "vendor=x"}

	a.transformMessage(t.Context(), a.cfg.EventHandlers[0], msg)
	rows, err := a.ingress.stored(t.Context(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stored = %v (err %v)", rows, err)
	}
	if !strings.Contains(rows[0].Payload, `"deferred":true`) {
		t.Fatalf("stored payload %q is not a deferred event", rows[0].Payload)
	}
	if acked.Load() || nacked.Load() {
		t.Fatalf("deferred event settled before its task finished: acked=%v nacked=%v", acked.Load(), nacked.Load())
	}
	b.submitPass(t.Context())

	req := singleAgentRequest(t, brk, requests)
	requireCallersTraceUnderOwnSAMID(t, req.UserProperties, "vendor=x")
}
