// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const metaEchoStdioServerEnv = "SAM_MCP_TEST_META_ECHO_STDIO_SERVER"

func serveMetaEchoStdio() {
	s := server.NewMCPServer("meta-echo", "1.0.0")
	s.AddTool(mcpgo.NewTool("meta", mcpgo.WithDescription("reports the traceparent in the request meta")),
		func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			traceparent := ""
			if req.Params.Meta != nil {
				traceparent, _ = req.Params.Meta.AdditionalFields["traceparent"].(string)
			}
			return mcpgo.NewToolResultText(traceparent), nil
		})
	_ = server.ServeStdio(s)
}

type wireCall struct {
	rpcMethod       string
	tool            string
	traceparent     string
	metaTraceparent string
	metaKeys        []string
}

type wireRecorder struct {
	mu    sync.Mutex
	calls []wireCall
}

func (r *wireRecorder) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			body, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(body))
			var rpc struct {
				Method string `json:"method"`
				Params struct {
					Name string                     `json:"name"`
					Meta map[string]json.RawMessage `json:"_meta"`
				} `json:"params"`
			}
			_ = json.Unmarshal(body, &rpc)
			call := wireCall{rpcMethod: rpc.Method, tool: rpc.Params.Name, traceparent: req.Header.Get("traceparent")}
			for key, raw := range rpc.Params.Meta {
				call.metaKeys = append(call.metaKeys, key)
				if key == "traceparent" {
					_ = json.Unmarshal(raw, &call.metaTraceparent)
				}
			}
			r.mu.Lock()
			r.calls = append(r.calls, call)
			r.mu.Unlock()
		}
		next.ServeHTTP(w, req)
	})
}

func (r *wireRecorder) toolCalls() []wireCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []wireCall
	for _, c := range r.calls {
		if c.rpcMethod == "tools/call" {
			out = append(out, c)
		}
	}
	return out
}

func newSpanTestServer(t *testing.T, tls bool, opts ...server.StreamableHTTPOption) (*httptest.Server, *wireRecorder) {
	t.Helper()
	srv := server.NewMCPServer("spans", "1.0.0", server.WithToolCapabilities(true))
	srv.AddTool(mcpgo.NewTool("ping", mcpgo.WithDescription("ping")),
		func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return mcpgo.NewToolResultText("pong"), nil
		})
	srv.AddTool(mcpgo.NewTool("rpcfail", mcpgo.WithDescription("fails with a JSON-RPC error")),
		func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return nil, errors.New("secret rpc failure text")
		})
	srv.AddTool(mcpgo.NewTool("toolfail", mcpgo.WithDescription("returns isError")),
		func(context.Context, mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
			return mcpgo.NewToolResultError("secret tool failure text"), nil
		})
	rec := &wireRecorder{}
	ts := httptest.NewUnstartedServer(rec.wrap(server.NewStreamableHTTPServer(srv, opts...)))
	if tls {
		ts.StartTLS()
	} else {
		ts.Start()
	}
	t.Cleanup(ts.Close)
	return ts, rec
}

func newLegacySpanTestServer(t *testing.T) (*httptest.Server, *wireRecorder) {
	t.Helper()
	fake := &fakeMCPServer{advertisedTool: mcpgo.Tool{Name: "ping", InputSchema: mcpgo.ToolInputSchema{Type: "object"}}}
	rec := &wireRecorder{}
	ts := httptest.NewServer(rec.wrap(http.HandlerFunc(fake.handle)))
	t.Cleanup(ts.Close)
	return ts, rec
}

func newSpanTestManager(t *testing.T, cfg *ToolsetConfig) *Manager {
	t.Helper()
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	registerEntries(t, mgr, []*ToolsetConfig{cfg})
	return mgr
}

func callToolUnderSpan(t *testing.T, mgr *Manager, clientID, toolName string) (trace.SpanContext, error) {
	t.Helper()
	ctx, toolSpan := tracing.Tracer().Start(t.Context(), "tool")
	defer toolSpan.End()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := mgr.ExecuteToolRaw(ctx, clientID+"-"+toolName, map[string]any{})
	return toolSpan.SpanContext(), err
}

func spansNamed(exp *tracetest.InMemoryExporter, name string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func onlySpan(t *testing.T, exp *tracetest.InMemoryExporter, name string) tracetest.SpanStub {
	t.Helper()
	spans := spansNamed(exp, name)
	if len(spans) != 1 {
		t.Fatalf("got %d spans named %q, want 1; all spans: %v", len(spans), name, spanNames(exp))
	}
	return spans[0]
}

func spanNames(exp *tracetest.InMemoryExporter) []string {
	var names []string
	for _, s := range exp.GetSpans() {
		names = append(names, s.Name)
	}
	return names
}

func attrOf(s tracetest.SpanStub, key string) (string, bool) {
	for _, a := range s.Attributes {
		if string(a.Key) == key {
			return a.Value.String(), true
		}
	}
	return "", false
}

func wantAttrs(t *testing.T, s tracetest.SpanStub, want map[string]string) {
	t.Helper()
	for key, value := range want {
		got, ok := attrOf(s, key)
		if !ok {
			t.Errorf("span %q lacks attribute %s, want %q", s.Name, key, value)
			continue
		}
		if got != value {
			t.Errorf("span %q attribute %s = %q, want %q", s.Name, key, got, value)
		}
	}
}

func wantNoAttrs(t *testing.T, s tracetest.SpanStub, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if got, ok := attrOf(s, key); ok {
			t.Errorf("span %q has attribute %s = %q, want none", s.Name, key, got)
		}
	}
}

func traceparentOf(sc trace.SpanContext) string {
	return "00-" + sc.TraceID().String() + "-" + sc.SpanID().String() + "-01"
}

func hostAndPort(t *testing.T, rawURL string) (string, string) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return u.Hostname(), u.Port()
}

func TestBifrostToolCallRecordsAClientSpanUnderTheToolSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newSpanTestServer(t, false)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := newSpanTestManager(t, cfg)
	host, port := hostAndPort(t, ts.URL)

	toolSC, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping")
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	span := onlySpan(t, exp, "tools/call ping")
	if span.SpanKind != trace.SpanKindClient {
		t.Errorf("kind = %v, want CLIENT", span.SpanKind)
	}
	if span.Parent.SpanID() != toolSC.SpanID() {
		t.Errorf("parent = %s, want tool span %s", span.Parent.SpanID(), toolSC.SpanID())
	}
	if span.Status.Code == codes.Error {
		t.Errorf("status = %v, want not Error", span.Status)
	}
	wantAttrs(t, span, map[string]string{
		"mcp.method.name":       "tools/call",
		"gen_ai.tool.name":      "ping",
		"gen_ai.operation.name": "execute_tool",
		"mcp.protocol.version":  mgr.ProtocolVersion(cfg),
		"network.transport":     "tcp",
		"network.protocol.name": "http",
		"server.address":        host,
		"server.port":           port,
	})
	if got := mustAttr(t, span, "jsonrpc.request.id"); got == "" {
		t.Errorf("jsonrpc.request.id is empty")
	}
	calls := rec.toolCalls()
	if len(calls) != 1 {
		t.Fatalf("server saw %d tools/call, want 1", len(calls))
	}
	want := traceparentOf(span.SpanContext)
	if diff := cmp.Diff(want, calls[0].traceparent); diff != "" {
		t.Errorf("HTTP traceparent header (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, calls[0].metaTraceparent); diff != "" {
		t.Errorf("params._meta.traceparent (-want +got):\n%s", diff)
	}
}

func mustAttr(t *testing.T, s tracetest.SpanStub, key string) string {
	t.Helper()
	got, ok := attrOf(s, key)
	if !ok {
		t.Fatalf("span %q lacks attribute %s", s.Name, key)
	}
	return got
}

func TestDirectToolCallSpanIsTheParentOfThePostSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newSpanTestServer(t, true)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{}, withSSLVerifyOff())
	mgr := newSpanTestManager(t, cfg)

	toolSC, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping")
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	span := onlySpan(t, exp, "tools/call ping")
	if span.Parent.SpanID() != toolSC.SpanID() {
		t.Errorf("MCP span parent = %s, want tool span %s", span.Parent.SpanID(), toolSC.SpanID())
	}
	calls := rec.toolCalls()
	if len(calls) != 1 {
		t.Fatalf("server saw %d tools/call, want 1", len(calls))
	}
	if diff := cmp.Diff(traceparentOf(span.SpanContext), calls[0].metaTraceparent); diff != "" {
		t.Errorf("params._meta.traceparent (-want +got):\n%s", diff)
	}
	var post *tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient && s.Name != span.Name && strings.Contains(calls[0].traceparent, s.SpanContext.SpanID().String()) {
			post = &s
		}
	}
	if post == nil {
		t.Fatalf("no HTTP CLIENT span matches the POST traceparent %q; spans: %v", calls[0].traceparent, spanNames(exp))
	}
	if post.Parent.SpanID() != span.SpanContext.SpanID() {
		t.Errorf("POST span parent = %s, want the MCP span %s", post.Parent.SpanID(), span.SpanContext.SpanID())
	}
}

func TestStdioToolCallSpanIsAPipeSpanAndCarriesMetaTraceparent(t *testing.T) {
	exp := tracingtest.Install(t)
	cfg := &ToolsetConfig{
		ConnectionType: connTypeStdio,
		Command:        os.Args[0],
		CommandArgs:    []string{"-test.run=^$"},
		EnvVars:        map[string]string{metaEchoStdioServerEnv: "1", "GORACE": goRaceNoAtexitSleep},
		ClientID:       "stdio_meta",
	}
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	ctx, toolSpan := tracing.Tracer().Start(t.Context(), "tool")
	defer toolSpan.End()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	result, err := mgr.ExecuteToolRaw(ctx, "stdio_meta-meta", map[string]any{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	span := onlySpan(t, exp, "tools/call meta")
	wantAttrs(t, span, map[string]string{"network.transport": "pipe", "mcp.method.name": "tools/call", "gen_ai.tool.name": "meta"})
	wantNoAttrs(t, span, "server.address", "server.port", "network.protocol.name")
	if got, _ := attrOf(span, "mcp.session.id"); got != "" {
		t.Errorf("mcp.session.id = %q for stdio, want empty", got)
	}
	var block struct {
		Text string `json:"text"`
	}
	if len(result.Content) == 0 || json.Unmarshal(result.Content[0], &block) != nil {
		t.Fatalf("unexpected result content: %+v", result)
	}
	if diff := cmp.Diff(traceparentOf(span.SpanContext), block.Text); diff != "" {
		t.Errorf("traceparent the stdio server read from params._meta (-want +got):\n%s", diff)
	}
}

func TestLegacyProtocolMetaHoldsOnlyTraceparent(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newLegacySpanTestServer(t)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := newSpanTestManager(t, cfg)
	if got := mgr.ProtocolVersion(cfg); got != mcpgo.LATEST_LEGACY_PROTOCOL_VERSION {
		t.Fatalf("negotiated %q, want the legacy version", got)
	}

	if _, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping"); err != nil {
		t.Fatalf("call: %v", err)
	}

	span := onlySpan(t, exp, "tools/call ping")
	wantAttrs(t, span, map[string]string{"mcp.protocol.version": mcpgo.LATEST_LEGACY_PROTOCOL_VERSION})
	calls := rec.toolCalls()
	if len(calls) != 1 {
		t.Fatalf("server saw %d tools/call, want 1", len(calls))
	}
	if diff := cmp.Diff([]string{"traceparent"}, calls[0].metaKeys); diff != "" {
		t.Errorf("params._meta keys (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(traceparentOf(span.SpanContext), calls[0].metaTraceparent); diff != "" {
		t.Errorf("params._meta.traceparent (-want +got):\n%s", diff)
	}
}

func TestPropagationOffKeepsTheSpanButSendsNoTraceContext(t *testing.T) {
	servers := map[string]func(t *testing.T) (*httptest.Server, *wireRecorder){
		"modern": func(t *testing.T) (*httptest.Server, *wireRecorder) { return newSpanTestServer(t, false) },
		"legacy": newLegacySpanTestServer,
	}
	for name, newServer := range servers {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetTraceContextPropagation(false)
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
			ts, rec := newServer(t)
			cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
			mgr := newSpanTestManager(t, cfg)

			if _, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping"); err != nil {
				t.Fatalf("call: %v", err)
			}

			onlySpan(t, exp, "tools/call ping")
			calls := rec.toolCalls()
			if len(calls) != 1 {
				t.Fatalf("server saw %d tools/call, want 1", len(calls))
			}
			if calls[0].traceparent != "" {
				t.Errorf("traceparent header = %q, want none", calls[0].traceparent)
			}
			for _, key := range calls[0].metaKeys {
				if key == "traceparent" {
					t.Errorf("params._meta carries traceparent %q, want none", calls[0].metaTraceparent)
				}
			}
		})
	}
}

func TestToolCallWithoutAParentSpanRecordsNoMCPSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, rec := newSpanTestServer(t, false)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := newSpanTestManager(t, cfg)

	if _, err := mgr.ExecuteToolRaw(t.Context(), cfg.ClientID+"-ping", map[string]any{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	if got := spansNamed(exp, "tools/call ping"); len(got) != 0 {
		t.Errorf("recorded %d MCP spans without a parent span, want none", len(got))
	}
	calls := rec.toolCalls()
	if len(calls) != 1 || calls[0].traceparent != "" || calls[0].metaTraceparent != "" {
		t.Errorf("tools/call = %+v, want one call without trace context", calls)
	}
}

func TestToolCallSpanErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		tool        string
		wantErrType string
		wantRPCCode string
		wantCallErr bool
		wantDesc    string
	}{
		"JSON-RPC error": {
			tool: "rpcfail", wantErrType: "-32603", wantRPCCode: "-32603", wantCallErr: true,
			wantDesc: "secret rpc failure text",
		},
		"CallToolResult isError": {tool: "toolfail", wantErrType: "tool_error", wantDesc: "tool_error"},
	} {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ts, _ := newSpanTestServer(t, false)
			cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
			mgr := newSpanTestManager(t, cfg)

			_, err := callToolUnderSpan(t, mgr, cfg.ClientID, tc.tool)

			if (err != nil) != tc.wantCallErr {
				t.Fatalf("call error = %v, want error: %v", err, tc.wantCallErr)
			}
			span := onlySpan(t, exp, "tools/call "+tc.tool)
			if span.Status.Code != codes.Error {
				t.Fatalf("status = %v, want Error", span.Status)
			}
			want := map[string]string{"error.type": tc.wantErrType}
			if tc.wantRPCCode != "" {
				want["rpc.response.status_code"] = tc.wantRPCCode
			} else {
				wantNoAttrs(t, span, "rpc.response.status_code")
			}
			wantAttrs(t, span, want)
			if tc.wantDesc != "tool_error" && !strings.Contains(span.Status.Description, tc.wantDesc) {
				t.Errorf("status description = %q, want it to hold %q with capture on", span.Status.Description, tc.wantDesc)
			}
			for _, a := range span.Attributes {
				if strings.Contains(a.Value.String(), "secret") {
					t.Errorf("attribute %s = %q leaks server text", a.Key, a.Value.String())
				}
			}
		})
	}
}

func TestToolCallSpanStatusDescriptionIsTheErrorTypeWithCaptureOff(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)
	ts, _ := newSpanTestServer(t, false)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := newSpanTestManager(t, cfg)

	if _, err := callToolUnderSpan(t, mgr, cfg.ClientID, "rpcfail"); err == nil {
		t.Fatal("rpcfail succeeded")
	}

	span := onlySpan(t, exp, "tools/call rpcfail")
	if diff := cmp.Diff(codes.Error, span.Status.Code); diff != "" {
		t.Errorf("status code (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff("-32603", span.Status.Description); diff != "" {
		t.Errorf("status description (-want +got):\n%s", diff)
	}
}

func TestToolCallSpanSessionIDNeedsContentCapture(t *testing.T) {
	for name, capture := range map[string]bool{"capture on": true, "capture off": false} {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(capture, 0)
			ts, _ := newSpanTestServer(t, false, server.WithStreamableHTTPProtocolVersions(mcpgo.LegacyProtocolVersions()...))
			cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
			mgr := newSpanTestManager(t, cfg)

			if _, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping"); err != nil {
				t.Fatalf("call: %v", err)
			}

			span := onlySpan(t, exp, "tools/call ping")
			got, ok := attrOf(span, "mcp.session.id")
			if capture && (!ok || got == "") {
				t.Errorf("mcp.session.id missing with capture on")
			}
			if !capture && ok {
				t.Errorf("mcp.session.id = %q with capture off, want none", got)
			}
		})
	}
}

func TestToolCallSpanClassifiesTransportErrors(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, _ := newSpanTestServer(t, false)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{})
	mgr := newSpanTestManager(t, cfg)
	closeEvenWithARequestInFlight(ts)

	if _, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping"); err == nil {
		t.Fatal("call to a closed server succeeded")
	}

	span := onlySpan(t, exp, "tools/call ping")
	if span.Status.Code != codes.Error {
		t.Errorf("status = %v, want Error", span.Status)
	}
	wantAttrs(t, span, map[string]string{"error.type": "connection_error"})
	wantNoAttrs(t, span, "rpc.response.status_code")
}

func closeEvenWithARequestInFlight(ts *httptest.Server) {
	_ = ts.Listener.Close()
	ts.CloseClientConnections()
	ts.Close()
}

func TestToolCallSpanMarksTheResponseByteCap(t *testing.T) {
	exp := tracingtest.Install(t)
	srv := newLargeResponseTLSServer(t, 2*1024*1024)
	cfg := newDirectClientCfg(srv, "span_cap", 1024*1024)
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err != nil {
		t.Fatalf("AddClient: %v", err)
	}

	_, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping")

	if !errors.Is(err, ErrMCPResponseTooLarge) {
		t.Fatalf("err = %v, want ErrMCPResponseTooLarge", err)
	}
	span := onlySpan(t, exp, "tools/call ping")
	if span.Status.Code != codes.Error {
		t.Errorf("status = %v, want Error", span.Status)
	}
	wantAttrs(t, span, map[string]string{"error.type": "response_too_large"})
}

func TestSessionLostReplayRecordsTwoToolCallSpans(t *testing.T) {
	exp := tracingtest.Install(t)
	srv, server := newSessionRejectingServer(t, sessionTerminated)
	mgr := newBifrostHTTPClient(t, srv.URL, "span_replay")

	toolSC, err := callToolUnderSpan(t, mgr, "span_replay", "ping")
	if err != nil {
		t.Fatalf("replayed call: %v", err)
	}

	if got := server.toolCalls.Load(); got != 2 {
		t.Fatalf("server saw %d tools/call, want the rejected call and its replay", got)
	}
	spans := spansNamed(exp, "tools/call ping")
	if len(spans) != 2 {
		t.Fatalf("got %d tools/call spans, want 2; spans: %v", len(spans), spanNames(exp))
	}
	failed, replayed := spans[0], spans[1]
	if failed.Status.Code != codes.Error {
		t.Errorf("first span status = %v, want Error", failed.Status)
	}
	if replayed.Status.Code == codes.Error {
		t.Errorf("replay span status = %v, want not Error", replayed.Status)
	}
	for _, s := range spans {
		if s.Parent.SpanID() != toolSC.SpanID() {
			t.Errorf("span parent = %s, want the tool span %s", s.Parent.SpanID(), toolSC.SpanID())
		}
	}
}

func TestLazyConnectRecordsAnInitializeSpanUnderTheToolSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, _ := newSpanTestServer(t, true)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{}, withSSLVerifyOff(),
		withManifest(ManifestTool{Name: "ping", Description: "ping"}))
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	host, port := hostAndPort(t, ts.URL)

	toolSC, err := callToolUnderSpan(t, mgr, cfg.ClientID, "ping")
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	init := onlySpan(t, exp, "initialize")
	if init.SpanKind != trace.SpanKindClient {
		t.Errorf("initialize kind = %v, want CLIENT", init.SpanKind)
	}
	if init.Parent.SpanID() != toolSC.SpanID() {
		t.Errorf("initialize parent = %s, want tool span %s", init.Parent.SpanID(), toolSC.SpanID())
	}
	wantAttrs(t, init, map[string]string{
		"mcp.method.name":       "initialize",
		"network.transport":     "tcp",
		"network.protocol.name": "http",
		"server.address":        host,
		"server.port":           port,
	})
	wantNoAttrs(t, init, "gen_ai.tool.name")
	onlySpan(t, exp, "tools/call ping")
}

func TestLazyConnectWithoutAParentSpanRecordsNoInitializeSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	ts, _ := newSpanTestServer(t, true)
	cfg := sharedEntryConfig(t, ts.URL, entryFilter{}, withSSLVerifyOff(),
		withManifest(ManifestTool{Name: "ping", Description: "ping"}))
	mgr := NewManager(slog.Default())
	t.Cleanup(mgr.Stop)
	if err := mgr.AddClient(cfg); err != nil {
		t.Fatalf("AddClient: %v", err)
	}

	if _, err := mgr.ExecuteToolRaw(t.Context(), cfg.ClientID+"-ping", map[string]any{}); err != nil {
		t.Fatalf("call: %v", err)
	}

	if got := spansNamed(exp, "initialize"); len(got) != 0 {
		t.Errorf("recorded %d initialize spans without a parent span, want none", len(got))
	}
}

func TestStdioToolCallNeverReusesARequestIDTheClientHasInFlight(t *testing.T) {
	for start := int64(0); start < 5; start++ {
		t.Run(strconv.FormatInt(start+1, 10), func(t *testing.T) {
			previous := requestIDCounter.Load()
			requestIDCounter.Store(start)
			t.Cleanup(func() { requestIDCounter.Store(previous) })
			cfg := &ToolsetConfig{
				ConnectionType: connTypeStdio,
				Command:        os.Args[0],
				CommandArgs:    []string{"-test.run=^$"},
				EnvVars:        map[string]string{metaEchoStdioServerEnv: "1", "GORACE": goRaceNoAtexitSleep},
				ClientID:       "stdio_ids",
			}
			mgr := NewManager(slog.Default())
			t.Cleanup(mgr.Stop)
			if err := mgr.AddClient(cfg); err != nil {
				t.Fatalf("AddClient: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()

			if _, err := mgr.ExecuteToolRaw(ctx, "stdio_ids-meta", map[string]any{}); err != nil {
				t.Fatalf("first raw tool call on a new stdio connection: %v", err)
			}
		})
	}
}

func TestServerAttributesDefaultThePortFromTheURLScheme(t *testing.T) {
	for name, tc := range map[string]struct {
		url      string
		wantPort int64
		wantNone bool
	}{
		"https without a port": {url: "https://mcp.example.com/mcp", wantPort: 443},
		"http without a port":  {url: "http://mcp.example.com/mcp", wantPort: 80},
		"explicit port":        {url: "https://mcp.example.com:8443/mcp", wantPort: 8443},
		"unknown scheme":       {url: "ftp://mcp.example.com/mcp", wantNone: true},
	} {
		t.Run(name, func(t *testing.T) {
			attrs := serverAttributes(&ToolsetConfig{URL: tc.url})

			var got int64
			found := false
			for _, a := range attrs {
				if string(a.Key) == tracing.AttrServerPort {
					got, found = a.Value.AsInt64(), true
				}
			}
			if tc.wantNone {
				if found {
					t.Fatalf("server.port = %d, want none", got)
				}
				return
			}
			if !found {
				t.Fatalf("server.port missing from %v", attrs)
			}
			if diff := cmp.Diff(tc.wantPort, got); diff != "" {
				t.Errorf("server.port (-want +got):\n%s", diff)
			}
		})
	}
}
