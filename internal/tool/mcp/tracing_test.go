// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

type seenRequest struct {
	method      string
	rpcMethod   string
	traceparent string
}

type requestRecorder struct {
	mu   sync.Mutex
	seen []seenRequest
}

func (r *requestRecorder) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rec := seenRequest{method: req.Method, traceparent: req.Header.Get("traceparent")}
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(body))
			var rpc struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(body, &rpc)
			rec.rpcMethod = rpc.Method
		}
		r.mu.Lock()
		r.seen = append(r.seen, rec)
		r.mu.Unlock()
		next.ServeHTTP(w, req)
	})
}

func (r *requestRecorder) snapshot() []seenRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]seenRequest(nil), r.seen...)
}

func newRecordedMCPServer(t *testing.T, useTLS bool) (*httptest.Server, *requestRecorder) {
	t.Helper()
	srv := server.NewMCPServer("traced", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(mcpgo.NewTool("ping", mcpgo.WithDescription("ping")),
		func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return mcpgo.NewToolResultText("pong"), nil
		})
	rec := &requestRecorder{}
	handler := rec.wrap(server.NewStreamableHTTPServer(srv))
	ts := httptest.NewUnstartedServer(handler)
	if useTLS {
		ts.StartTLS()
	} else {
		ts.Start()
	}
	t.Cleanup(ts.Close)
	return ts, rec
}

func newRecordedSSEServer(t *testing.T) (*httptest.Server, *requestRecorder) {
	t.Helper()
	srv := server.NewMCPServer("traced", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(mcpgo.NewTool("ping", mcpgo.WithDescription("ping")),
		func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return mcpgo.NewToolResultText("pong"), nil
		})
	rec := &requestRecorder{}
	ts := httptest.NewUnstartedServer(nil)
	ts.Config.Handler = rec.wrap(server.NewSSEServer(srv, server.WithBaseURL("http://"+ts.Listener.Addr().String())))
	ts.Start()
	t.Cleanup(ts.Close)
	return ts, rec
}

func withSSEConnection() entryOption {
	return func(_, conn map[string]any) { conn["type"] = connTypeSSE }
}

func callPingUnderSpan(t *testing.T, mgr *Manager, cfg *ToolsetConfig) trace.SpanContext {
	t.Helper()
	ctx, toolSpan := tracing.Tracer().Start(t.Context(), "tool")
	defer toolSpan.End()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := mgr.ExecuteToolRaw(ctx, cfg.ClientID+"-ping", map[string]any{}); err != nil {
		t.Fatalf("ExecuteToolRaw: %v", err)
	}
	return toolSpan.SpanContext()
}

func toolsCallRequests(seen []seenRequest) []seenRequest {
	var out []seenRequest
	for _, s := range seen {
		if s.rpcMethod == "tools/call" {
			out = append(out, s)
		}
	}
	return out
}

func clientSpansOf(exp *tracetest.InMemoryExporter) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			out = append(out, s)
		}
	}
	return out
}

func TestDirectPath_ToolCallPostCarriesTraceparentOfAClientSpanUnderTheMCPSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newRecordedMCPServer(t, true)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{}, withSSLVerifyOff())
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	registerEntries(t, mgr, []*ToolsetConfig{cfg})

	toolSC := callPingUnderSpan(t, mgr, cfg)

	calls := toolsCallRequests(rec.snapshot())
	if len(calls) != 1 {
		t.Fatalf("server saw %d tools/call POSTs, want 1", len(calls))
	}
	var spanID trace.SpanID
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range clientSpansOf(exp) {
			if strings.Contains(calls[0].traceparent, s.SpanContext.SpanID().String()) {
				spanID = s.SpanContext.SpanID()
				mcpSpans := spansNamed(exp, "tools/call ping")
				if len(mcpSpans) != 1 || s.Parent.SpanID() != mcpSpans[0].SpanContext.SpanID() {
					t.Fatalf("CLIENT span parent = %s, want the tools/call span %v", s.Parent.SpanID(), mcpSpans)
				}
				if mcpSpans[0].Parent.SpanID() != toolSC.SpanID() {
					t.Fatalf("tools/call span parent = %s, want tool span %s", mcpSpans[0].Parent.SpanID(), toolSC.SpanID())
				}
			}
		}
		if spanID.IsValid() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !spanID.IsValid() {
		t.Fatalf("no CLIENT span matches the tools/call traceparent %q; spans = %v", calls[0].traceparent, clientSpansOf(exp))
	}
}

func TestDirectPath_LongLivedSSEStreamHasNoTraceparentAndNoSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newRecordedSSEServer(t)
	cfg := sharedEntryConfig(t, ts.URL+"/sse", entryFilter{}, withSSEConnection(), withSSLVerifyOff(), withManifest(ManifestTool{Name: "ping", Description: "ping"}))
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	registerEntries(t, mgr, []*ToolsetConfig{cfg})

	callPingUnderSpan(t, mgr, cfg)

	seen := rec.snapshot()
	streams := 0
	for _, s := range seen {
		if s.method != http.MethodGet {
			continue
		}
		streams++
		if s.traceparent != "" {
			t.Errorf("GET stream carried traceparent %q, want none", s.traceparent)
		}
	}
	if streams == 0 {
		t.Fatalf("server saw no GET: the SSE stream was never opened; requests = %+v", seen)
	}
	calls := toolsCallRequests(seen)
	if len(calls) != 1 || calls[0].traceparent == "" {
		t.Fatalf("tools/call POSTs = %+v, want exactly one carrying a traceparent", calls)
	}
	for _, s := range clientSpansOf(exp) {
		for _, a := range s.Attributes {
			if string(a.Key) == tracing.AttrHTTPRequestMethod && a.Value.AsString() == http.MethodGet {
				t.Errorf("CLIENT span %q recorded for a GET request", s.Name)
			}
		}
	}
	if len(clientSpansOf(exp)) == 0 {
		t.Errorf("no CLIENT span exported for the tools/call POST")
	}
}

func TestBifrostPath_ToolCallCarriesTraceparentFromTheMCPSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newRecordedMCPServer(t, false)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	registerEntries(t, mgr, []*ToolsetConfig{cfg})

	callPingUnderSpan(t, mgr, cfg)

	calls := toolsCallRequests(rec.snapshot())
	if len(calls) != 1 {
		t.Fatalf("server saw %d tools/call POSTs, want 1", len(calls))
	}
	want := traceparentOf(onlySpan(t, exp, "tools/call ping").SpanContext)
	if calls[0].traceparent != want {
		t.Errorf("tools/call traceparent = %q, want %q", calls[0].traceparent, want)
	}
}

func TestWithTraceContext_DoesNotMutateCallerHeader(t *testing.T) {
	tracingtest.Install(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "tool")
	defer span.End()
	in := http.Header{"X-Custom": {"1"}}

	out := withTraceContext(ctx, in)

	if in.Get("traceparent") != "" {
		t.Errorf("caller header mutated: %v", in)
	}
	if out.Get("traceparent") == "" || out.Get("X-Custom") != "1" {
		t.Errorf("returned header = %v, want traceparent and X-Custom", out)
	}
}

func TestDetachedFromSpan_DropsTheSpanButKeepsCancellationDetached(t *testing.T) {
	tracingtest.Install(t)
	ctx, span := tracing.Tracer().Start(t.Context(), "tool")
	defer span.End()

	got := detachedFromSpan(context.WithoutCancel(ctx))

	if trace.SpanContextFromContext(got).IsValid() {
		t.Errorf("span context survived: %v", trace.SpanContextFromContext(got))
	}
	if _, child := tracing.StartHTTPClientSpan(got, "GET", nil, tracing.HTTPClientOptions{}); child != nil {
		t.Errorf("StartHTTPClientSpan under a detached ctx returned a span, want nil")
	}
}

func TestDirectHTTPClient_CloseIdleConnectionsReachesTheConnectionPool(t *testing.T) {
	t.Parallel()
	closed := make(chan struct{}, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	client, err := mgr.directHTTPClient(sharedEntryConfig(t, srv.URL, entryFilter{}))
	if err != nil {
		t.Fatalf("directHTTPClient: %v", err)
	}

	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	client.CloseIdleConnections()

	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the idle connection stayed open after CloseIdleConnections")
	}
}
