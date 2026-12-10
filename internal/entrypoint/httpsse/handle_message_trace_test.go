// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	callerTraceHex    = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerTraceParent = "00-" + callerTraceHex + "-00f067aa0ba902b7-01"
	callerTraceUUID   = "4bf92f35-77b3-4da6-a3ce-929d0e0e4736"
)

const traceTestBody = `{"jsonrpc":"2.0","id":"req1","params":{"message":{"kind":"message","role":"user",` +
	`"parts":[{"kind":"text","text":"hello"}],"metadata":{"agent_name":"test-agent"}}}}`

func postTracedMessage(t *testing.T, path string, handler func(*messageHandler) http.HandlerFunc, headers map[string]string) (string, map[string]string) {
	t.Helper()
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)
	core, sessRepo, projectRepo, _ := setupProjectCopyHarnessWithBroker(t, observability.NewInstrumentedBroker, testTemplate.Clone(t))
	core.AgentRegistry().AddOrUpdate(a2a.AgentCard{Name: "test-agent"})
	brk := core.Services().Broker()
	sub, err := brk.CreateDirectSubscription()
	if err != nil {
		t.Fatalf("create subscription: %v", err)
	}
	if err = brk.Subscribe(sub, a2a.AgentRequestTopic("test-ns", "test-agent")); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+path, handler(newProjectMessageHandler(core, sessRepo, projectRepo)))
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(traceTestBody))
	req = req.WithContext(auth.ContextWithSubject(t.Context(), auth.NewTestSubject(auth.SubjectFields{Authenticated: true})))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: status %d, body %s", path, rec.Code, rec.Body.String())
	}
	var resp struct {
		Result TaskResult `json:"result"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v, body %s", err, rec.Body.String())
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	msg, err := brk.Receive(ctx, sub)
	if err != nil {
		t.Fatalf("nothing published to the agent: %v", err)
	}
	return resp.Result.TraceID, publishedProps(msg)
}

func publishedProps(msg *broker.Message) map[string]string { return msg.UserProperties }

func TestHandleMessage_ContinuesTheCallersTraceUnderItsOwnSAMTraceID(t *testing.T) {
	routes := map[string]func(*messageHandler) http.HandlerFunc{
		"/api/v1/message:send":  func(h *messageHandler) http.HandlerFunc { return h.handleMessage },
		"/api/v2/chat/messages": func(h *messageHandler) http.HandlerFunc { return h.sendChatMessage },
	}
	for path, handler := range routes {
		t.Run(path, func(t *testing.T) {
			respTrace, props := postTracedMessage(t, path, handler, map[string]string{
				tracing.PropTraceParent: callerTraceParent,
				tracing.PropTraceState:  "vendor=x",
			})
			if respTrace == callerTraceUUID || !idgen.IsCanonical(respTrace) {
				t.Errorf("response trace id = %q, want a new canonical id SAM minted, never the caller's", respTrace)
			}
			if got := props[a2a.PropTraceID]; got != respTrace {
				t.Errorf("published trace id = %q, want the one returned to the client %q", got, respTrace)
			}
			if got := props[tracing.PropTraceParent]; !strings.HasPrefix(got, "00-"+callerTraceHex+"-") {
				t.Errorf("published traceparent = %q, want the caller's trace id %s", got, callerTraceHex)
			}
			if got := props[tracing.PropTraceState]; got != "vendor=x" {
				t.Errorf("published tracestate = %q, want the caller's vendor=x", got)
			}
		})
	}
}

func TestHandleMessage_WithoutTraceparentMintsAFreshTrace(t *testing.T) {
	respTrace, props := postTracedMessage(t, "/api/v1/message:send", func(h *messageHandler) http.HandlerFunc { return h.handleMessage }, nil)
	if !idgen.IsCanonical(respTrace) {
		t.Errorf("response trace id = %q, want a canonical id", respTrace)
	}
	if got := props[a2a.PropTraceID]; got != respTrace {
		t.Errorf("published trace id = %q, want the one returned to the client %q", got, respTrace)
	}
}
