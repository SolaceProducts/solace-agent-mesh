// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const (
	callerTraceHex    = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerTraceParent = "00-" + callerTraceHex + "-00f067aa0ba902b7-01"
	callerTraceUUID   = "4bf92f35-77b3-4da6-a3ce-929d0e0e4736"
	otherTraceHex     = "0af7651916cd43dd8448eb211c80319c"
	otherTraceParent  = "00-" + otherTraceHex + "-b7ad6b7169203331-01"
)

func publishTracedToolCall(t *testing.T, callParams string, headers map[string]string) a2a.UserProperties {
	t.Helper()
	tracingtest.Install(t)
	tracingtest.SetInboundMode(t, tracing.InboundModeParent)

	devBrk := broker.NewDevBroker()
	if err := devBrk.Connect(t.Context()); err != nil {
		t.Fatalf("broker connect: %v", err)
	}
	t.Cleanup(func() { _ = devBrk.Disconnect(context.Background()) })
	brk := observability.NewInstrumentedBroker(devBrk)

	core := entrypoint.NewGatewayCore(stubGatewayAdapter{}, map[string]any{"namespace": "test-ns", "gateway_id": "test-mcp-gw"})
	core.SetServices(runtime.NewRuntime(brk, nil).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatalf("core init: %v", err)
	}
	if err := core.Start(t.Context()); err != nil {
		t.Fatalf("core start: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(context.Background()) })

	a := &Adapter{core: core, cfg: mustParseConfig(t, nil), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	a.toolMap = map[string]toolMapping{"target_greet": {agentName: "target-agent"}}
	a.agentTools = map[string][]string{}
	a.tasks = map[string]*taskState{}

	q, err := brk.CreateQueue("trace-context", broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("create queue: %v", err)
	}
	if err = brk.Subscribe(q, a2a.AgentRequestTopic("test-ns", "target-agent")); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	mcpServer := server.NewMCPServer("trace-test", "1.0")
	mcpServer.AddTool(
		mcplib.NewTool("target_greet", mcplib.WithString("message", mcplib.Required())),
		func(ctx context.Context, request mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
			return a.handleToolCall(ctx, "target_greet", request)
		},
	)
	srv := httptest.NewServer(newStreamableHTTPServer(mcpServer, 1<<20))
	t.Cleanup(srv.Close)

	post := func(ctx context.Context, body, session string, extra map[string]string) *http.Response {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(body))
		if reqErr != nil {
			t.Fatalf("new request: %v", reqErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if session != "" {
			req.Header.Set(server.HeaderKeySessionID, session)
		}
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			if ctx.Err() == nil {
				t.Errorf("POST: %v", doErr)
			}
			return nil
		}
		return resp
	}

	initResp := post(t.Context(),
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		"", nil)
	if initResp == nil {
		t.FailNow()
	}
	session := initResp.Header.Get(server.HeaderKeySessionID)
	_ = initResp.Body.Close()

	callCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp := post(callCtx,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":`+callParams+`}`,
			session,
			headers)
		if resp != nil {
			_ = resp.Body.Close()
		}
	}()

	recvCtx, recvCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer recvCancel()
	received, err := brk.Receive(recvCtx, q)
	cancel()
	<-done
	if err != nil || received == nil {
		t.Fatalf("no task published: %v", err)
	}

	return a2a.DecodeUserProperties(received.UserProperties)
}

func requireCallersTraceUnderOwnSAMTraceID(t *testing.T, props a2a.UserProperties, traceHex, tracestate string) {
	t.Helper()
	if props.TraceID == callerTraceUUID || !idgen.IsCanonical(props.TraceID) {
		t.Errorf("published trace id = %q, want a new canonical id SAM minted, never the caller's", props.TraceID)
	}
	if !strings.HasPrefix(props.TraceParent, "00-"+traceHex+"-") {
		t.Errorf("published traceparent = %q, want the caller's trace id %s", props.TraceParent, traceHex)
	}
	if props.TraceState != tracestate {
		t.Errorf("published tracestate = %q, want the caller's %q", props.TraceState, tracestate)
	}
}

func TestToolCallOverHTTPContinuesTheCallersTraceUnderItsOwnSAMTraceID(t *testing.T) {
	props := publishTracedToolCall(t,
		`{"name":"target_greet","arguments":{"message":"hello"}}`,
		map[string]string{tracing.PropTraceParent: callerTraceParent, tracing.PropTraceState: "vendor=x"})

	requireCallersTraceUnderOwnSAMTraceID(t, props, callerTraceHex, "vendor=x")
}

func TestToolCallContinuesTheTraceInParamsMeta(t *testing.T) {
	props := publishTracedToolCall(t,
		`{"name":"target_greet","arguments":{"message":"hello"},"_meta":{"traceparent":"`+callerTraceParent+`","tracestate":"vendor=m"}}`,
		nil)

	requireCallersTraceUnderOwnSAMTraceID(t, props, callerTraceHex, "vendor=m")
}

func TestToolCallPrefersParamsMetaOverTheHTTPHeaders(t *testing.T) {
	props := publishTracedToolCall(t,
		`{"name":"target_greet","arguments":{"message":"hello"},"_meta":{"traceparent":"`+callerTraceParent+`","tracestate":"vendor=m"}}`,
		map[string]string{tracing.PropTraceParent: otherTraceParent, tracing.PropTraceState: "vendor=h"})

	requireCallersTraceUnderOwnSAMTraceID(t, props, callerTraceHex, "vendor=m")
}
