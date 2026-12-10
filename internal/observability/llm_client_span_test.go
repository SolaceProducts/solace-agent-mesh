// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	clientSpanWait = 5 * time.Second
	chatSpanName   = "chat test-model"
	clientSpanName = "POST"
)

type traceparentRecorder struct {
	mu          sync.Mutex
	traceparent []string
	failFirst   atomic.Int32
}

func (r *traceparentRecorder) record(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.traceparent = append(r.traceparent, req.Header.Get("traceparent"))
}

func (r *traceparentRecorder) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.traceparent)
}

func (r *traceparentRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.record(req)
	if r.failFirst.Add(-1) >= 0 {
		http.Error(w, `{"error":{"message":"boom","type":"server_error"}}`, http.StatusInternalServerError)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"id": "c", "object": "chat.completion", "created": 1, "model": "test-model",
		"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "ok"}}},
		"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
	})
	if strings.Contains(requestBody(req), `"stream":true`) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := `{"id":"c","object":"chat.completion.chunk","created":1,"model":"test-model","choices":[{"index":0,"finish_reason":"stop","delta":{"content":"ok"}}]}`
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func requestBody(req *http.Request) string {
	b, _ := io.ReadAll(req.Body)
	return string(b)
}

func newClientSpanLLM(t *testing.T, baseURL string, cfg llm.BifrostConfig) *InstrumentedLLMClient {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "test-key-not-real")
	cfg.Provider, cfg.Model, cfg.BaseURL = "openai", "test-model", baseURL
	client, err := llm.NewBifrostClient(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	return NewInstrumentedLLMClient(client, "test-model")
}

func exportedSpans(t *testing.T, exp *tracetest.InMemoryExporter, name string, want int) []tracetest.SpanStub {
	t.Helper()
	deadline := time.Now().Add(clientSpanWait)
	for {
		var found []tracetest.SpanStub
		for _, s := range exp.GetSpans() {
			if s.Name == name {
				found = append(found, s)
			}
		}
		if len(found) >= want || time.Now().After(deadline) {
			if len(found) != want {
				t.Fatalf("got %d %q spans, want %d", len(found), name, want)
			}
			slices.SortFunc(found, func(a, b tracetest.SpanStub) int { return a.StartTime.Compare(b.StartTime) })
			return found
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func parseTraceparent(t *testing.T, header string) (traceID, spanID string) {
	t.Helper()
	parts := strings.Split(header, "-")
	if len(parts) != 4 || parts[0] != "00" {
		t.Fatalf("traceparent = %q, want version-traceid-spanid-flags", header)
	}
	return parts[1], parts[2]
}

func TestLLMClientSpan_TraceparentMatchesClientSpanUnderChatSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	rec := &traceparentRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	wrapped := newClientSpanLLM(t, srv.URL, llm.BifrostConfig{})

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatal(err)
	}

	client := exportedSpans(t, exp, clientSpanName, 1)[0]
	chat := exportedSpans(t, exp, chatSpanName, 1)[0]
	seen := rec.seen()
	if len(seen) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(seen))
	}
	traceID, spanID := parseTraceparent(t, seen[0])
	if spanID != client.SpanContext.SpanID().String() || traceID != client.SpanContext.TraceID().String() {
		t.Fatalf("traceparent %q does not match client span %s/%s", seen[0], client.SpanContext.TraceID(), client.SpanContext.SpanID())
	}
	if client.Parent.SpanID() != chat.SpanContext.SpanID() {
		t.Fatalf("client span parent = %s, want chat span %s", client.Parent.SpanID(), chat.SpanContext.SpanID())
	}
	attrs := spanAttrs(client)
	if got := attrs[tracing.AttrHTTPRequestMethod].AsString(); got != "POST" {
		t.Errorf("http.request.method = %q, want POST", got)
	}
	if got := attrs[tracing.AttrHTTPResponseStatusCode].AsInt64(); got != 200 {
		t.Errorf("http.response.status_code = %d, want 200", got)
	}
	if got := attrs[tracing.AttrServerAddress].AsString(); got != "127.0.0.1" {
		t.Errorf("server.address = %q, want 127.0.0.1", got)
	}
	if got := fmt.Sprint(attrs[tracing.AttrServerPort].AsInt64()); got != srv.URL[strings.LastIndex(srv.URL, ":")+1:] {
		t.Errorf("server.port = %s, want the test server port", got)
	}
	if _, present := attrs[tracing.AttrHTTPRequestResendCount]; present {
		t.Error("first attempt must not carry http.request.resend_count")
	}
}

func TestLLMClientSpan_URLFullDropsQueryAndHidesPathWithCaptureOff(t *testing.T) {
	cases := map[string]struct {
		capture bool
		suffix  string
		want    func(origin string) string
	}{
		"capture on keeps the template path":         {true, "/v1/chat/completions?api-version=7&key=secret", func(o string) string { return o + "/v1/chat/completions" }},
		"capture off is origin plus the template":    {false, "/v1/chat/completions?api-version=7&key=secret", func(o string) string { return o + "/v1/chat/completions" }},
		"capture off without a known path is origin": {false, "", func(o string) string { return o }},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(c.capture, 0)
			rec := &traceparentRecorder{}
			srv := httptest.NewServer(rec)
			t.Cleanup(srv.Close)
			wrapped := newClientSpanLLM(t, srv.URL+c.suffix, llm.BifrostConfig{})

			if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
				t.Fatal(err)
			}

			attrs := spanAttrs(exportedSpans(t, exp, clientSpanNameFor(c.suffix), 1)[0])
			if diff := cmp.Diff(c.want(srv.URL), attrs[tracing.AttrURLFull].AsString()); diff != "" {
				t.Fatalf("url.full mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func clientSpanNameFor(suffix string) string {
	if suffix == "" {
		return clientSpanName
	}
	return clientSpanName + " /v1/chat/completions"
}

func TestLLMClientSpan_RetryRecordsOneSpanPerAttempt(t *testing.T) {
	exp := tracingtest.Install(t)
	rec := &traceparentRecorder{}
	rec.failFirst.Store(1)
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	wrapped := newClientSpanLLM(t, srv.URL, llm.BifrostConfig{})

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatal(err)
	}

	spans := exportedSpans(t, exp, clientSpanName, 2)
	chat := exportedSpans(t, exp, chatSpanName, 1)[0]
	first, second := spanAttrs(spans[0]), spanAttrs(spans[1])
	if _, present := first[tracing.AttrHTTPRequestResendCount]; present {
		t.Error("first attempt must not carry http.request.resend_count")
	}
	if got := second[tracing.AttrHTTPRequestResendCount].AsInt64(); got != 1 {
		t.Errorf("second attempt resend_count = %d, want 1", got)
	}
	if got := first[tracing.AttrHTTPResponseStatusCode].AsInt64(); got != 500 {
		t.Errorf("first status = %d, want 500", got)
	}
	if got := first[tracing.AttrErrorType].AsString(); got != "500" {
		t.Errorf("first error.type = %q, want 500", got)
	}
	if spans[0].Status.Code != codes.Error {
		t.Errorf("first span status = %v, want Error", spans[0].Status.Code)
	}
	if got := second[tracing.AttrHTTPResponseStatusCode].AsInt64(); got != 200 {
		t.Errorf("second status = %d, want 200", got)
	}
	if spans[1].Status.Code == codes.Error {
		t.Error("second span must not be an error")
	}
	for i, s := range spans {
		if s.Parent.SpanID() != chat.SpanContext.SpanID() {
			t.Errorf("attempt %d parent = %s, want the single chat span %s", i+1, s.Parent.SpanID(), chat.SpanContext.SpanID())
		}
	}
	seen := rec.seen()
	if len(seen) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(seen))
	}
	for i, header := range seen {
		if _, spanID := parseTraceparent(t, header); spanID != spans[i].SpanContext.SpanID().String() {
			t.Errorf("attempt %d traceparent span id = %s, want %s", i+1, spanID, spans[i].SpanContext.SpanID())
		}
	}
}

func TestLLMClientSpan_RequestWithoutResponseRecordsTheTransportErrorType(t *testing.T) {
	tests := []struct {
		name     string
		wantType string
		call     func(t *testing.T, hanging *hangingProvider) error
	}{
		{"connection refused", "connection_error", func(t *testing.T, _ *hangingProvider) error {
			closed := httptest.NewServer(http.NotFoundHandler())
			closed.Close()
			_, err := newTransportFailureLLM(t, closed.URL).ChatCompletion(parentCtx(t), newReq("", nil))
			return err
		}},
		{"deadline passes while the provider hangs", "timeout", func(t *testing.T, hanging *hangingProvider) error {
			client := newTransportFailureLLM(t, hanging.URL)
			ctx, cancel := context.WithTimeout(parentCtx(t), 300*time.Millisecond)
			defer cancel()
			_, err := client.ChatCompletion(ctx, newReq("", nil))
			return err
		}},
		{"caller cancels while the provider hangs", "canceled", func(t *testing.T, hanging *hangingProvider) error {
			ctx, cancel := context.WithCancel(parentCtx(t))
			defer cancel()
			go func() {
				select {
				case <-hanging.arrived:
					cancel()
				case <-time.After(clientSpanWait):
				}
			}()
			_, err := newTransportFailureLLM(t, hanging.URL).ChatCompletion(ctx, newReq("", nil))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)

			if err := tt.call(t, newHangingProvider(t)); err == nil {
				t.Fatal("call succeeded, want a transport failure")
			}

			attrs := spanAttrs(exportedSpans(t, exp, clientSpanName, 1)[0])
			if got := attrs[tracing.AttrErrorType].AsString(); got != tt.wantType {
				t.Errorf("error.type = %q, want %q", got, tt.wantType)
			}
			if code, present := attrs[tracing.AttrHTTPResponseStatusCode]; present {
				t.Errorf("http.response.status_code = %d, want none: no response arrived", code.AsInt64())
			}
		})
	}
}

type hangingProvider struct {
	*httptest.Server
	arrived chan struct{}
}

func newHangingProvider(t *testing.T) *hangingProvider {
	t.Helper()
	release := make(chan struct{})
	p := &hangingProvider{arrived: make(chan struct{}, 1)}
	p.Server = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case p.arrived <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(p.Close)
	t.Cleanup(p.CloseClientConnections)
	t.Cleanup(func() { close(release) })
	return p
}

func newTransportFailureLLM(t *testing.T, baseURL string) *InstrumentedLLMClient {
	t.Helper()
	return newClientSpanLLM(t, baseURL, llm.BifrostConfig{MaxRetries: new(0)})
}

const (
	chatStreamChunk      = `{"id":"c","object":"chat.completion.chunk","created":1,"model":"test-model","choices":[{"index":0,"delta":{"content":"ok"}}]}`
	responsesStreamDelta = `{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"ok"}`
	responsesOnlyModel   = "gpt-5-pro"
)

func newHoldingStreamProvider(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := requestBody(r)
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions") && strings.Contains(body, responsesOnlyModel):
			http.Error(w, `{"error":{"message":"This model is only supported in v1/responses and not in v1/chat/completions.","type":"invalid_request_error"}}`, http.StatusBadRequest)
			return
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chatStreamChunk)
		case strings.HasSuffix(r.URL.Path, "/responses"):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: response.output_text.delta\ndata: %s\n\n", responsesStreamDelta)
		default:
			http.NotFound(w, r)
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	t.Cleanup(func() { close(release) })
	return srv
}

func okClientSpans(exp *tracetest.InMemoryExporter) []tracetest.SpanStub {
	var found []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.Name == clientSpanName && spanAttrs(s)[tracing.AttrHTTPResponseStatusCode].AsInt64() == 200 {
			found = append(found, s)
		}
	}
	return found
}

func TestLLMClientSpan_StreamingSpanEndsWhenTheResponseStartsNotWhenTheStreamCloses(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		chatName string
	}{
		{"chat completions stream", "", chatSpanName},
		{"responses stream", responsesOnlyModel, "chat " + responsesOnlyModel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			srv := newHoldingStreamProvider(t)
			wrapped := newClientSpanLLM(t, srv.URL, llm.BifrostConfig{MaxRetries: new(0)})

			stream, err := wrapped.ChatCompletionStream(parentCtx(t), newReq(tt.model, nil))
			if err != nil {
				t.Fatal(err)
			}
			select {
			case chunk, open := <-stream:
				if !open || chunk.Err != nil {
					t.Fatalf("first chunk = %+v open=%v, want a content chunk", chunk, open)
				}
			case <-time.After(clientSpanWait):
				t.Fatal("no chunk arrived while the provider held the stream open")
			}

			var clients []tracetest.SpanStub
			deadline := time.Now().Add(clientSpanWait)
			for len(clients) == 0 && time.Now().Before(deadline) {
				if clients = okClientSpans(exp); len(clients) == 0 {
					time.Sleep(10 * time.Millisecond)
				}
			}
			if len(clients) != 1 {
				t.Fatalf("got %d finished client spans while the stream was still open, want 1", len(clients))
			}
			for _, s := range exp.GetSpans() {
				if s.Name == tt.chatName {
					t.Fatalf("chat span %q exported while the stream was still open", s.Name)
				}
			}
			if got := spanAttrs(clients[0])[tracing.AttrHTTPResponseStatusCode].AsInt64(); got != 200 {
				t.Errorf("status = %d, want 200", got)
			}

			srv.CloseClientConnections()
			for range stream {
			}
			chat := exportedSpans(t, exp, tt.chatName, 1)[0]
			if clients[0].Parent.SpanID() != chat.SpanContext.SpanID() {
				t.Fatalf("client span parent = %s, want chat span %s", clients[0].Parent.SpanID(), chat.SpanContext.SpanID())
			}
		})
	}
}

func TestLLMClientSpan_NoTraceparentWhenSwitchedOff(t *testing.T) {
	cases := map[string]struct {
		cfg    llm.BifrostConfig
		before func(t *testing.T)
	}{
		"per-model propagate_trace_context false": {llm.BifrostConfig{PropagateTraceContext: new(false)}, func(*testing.T) {}},
		"process switch off": {llm.BifrostConfig{}, func(t *testing.T) {
			tracing.SetTraceContextPropagation(false)
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			c.before(t)
			rec := &traceparentRecorder{}
			srv := httptest.NewServer(rec)
			t.Cleanup(srv.Close)
			wrapped := newClientSpanLLM(t, srv.URL, c.cfg)

			if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
				t.Fatal(err)
			}

			exportedSpans(t, exp, clientSpanName, 1)
			if diff := cmp.Diff([]string{""}, rec.seen()); diff != "" {
				t.Fatalf("traceparent headers seen (-want +got):\n%s", diff)
			}
		})
	}
}

func TestLLMClientSpan_NoParentSpanMeansNoSpanAndNoHeader(t *testing.T) {
	exp := tracingtest.Install(t)
	rec := &traceparentRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	wrapped := newClientSpanLLM(t, srv.URL, llm.BifrostConfig{})

	if _, err := wrapped.ChatCompletion(context.WithoutCancel(t.Context()), newReq("", nil)); err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff([]string{""}, rec.seen()); diff != "" {
		t.Fatalf("traceparent headers seen (-want +got):\n%s", diff)
	}
	if spans := exp.GetSpans(); len(spans) != 0 {
		t.Fatalf("got %d spans, want none: %+v", len(spans), spans)
	}
}

func TestLLMClientSpan_TracingNotInstalledDoesNotPanicOrPropagate(t *testing.T) {
	rec := &traceparentRecorder{}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	wrapped := newClientSpanLLM(t, srv.URL, llm.BifrostConfig{})

	if _, err := wrapped.ChatCompletion(parentCtx(t), newReq("", nil)); err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff([]string{""}, rec.seen()); diff != "" {
		t.Fatalf("traceparent headers seen (-want +got):\n%s", diff)
	}
}
