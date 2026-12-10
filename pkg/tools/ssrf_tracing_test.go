// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

type traceparentServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []string
}

func newTraceparentServer(t *testing.T) *traceparentServer {
	t.Helper()
	s := &traceparentServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen = append(s.seen, r.Header.Get("traceparent"))
		s.mu.Unlock()
		_, _ = w.Write([]byte("body"))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *traceparentServer) traceparents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

func fetchUnderSpan(t *testing.T, rawURL string, allowLoopback bool) {
	t.Helper()
	fetchWithMethodUnderSpan(t, http.MethodGet, rawURL, allowLoopback)
}

func fetchWithMethodUnderSpan(t *testing.T, method, rawURL string, allowLoopback bool) {
	t.Helper()
	ctx, parent := tracing.Tracer().Start(t.Context(), "tool")
	defer parent.End()
	req, err := http.NewRequestWithContext(ctx, method, rawURL+"/some/secret-path?q=secret", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := newSSRFSafeClient(5*time.Second, allowLoopback).Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func onlyClient(t *testing.T, exp *tracetest.InMemoryExporter) tracetest.SpanStub {
	t.Helper()
	var spans []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			spans = append(spans, s)
		}
	}
	if len(spans) != 1 {
		t.Fatalf("exported %d CLIENT spans, want 1", len(spans))
	}
	return spans[0]
}

func TestSSRFSafeClient_RecordsASpanButSendsNoTraceparent(t *testing.T) {
	exp := tracingtest.Install(t)
	srv := newTraceparentServer(t)

	fetchUnderSpan(t, srv.URL, true)

	onlyClient(t, exp)
	if seen := srv.traceparents(); len(seen) != 1 || seen[0] != "" {
		t.Errorf("server traceparents = %v, want one empty value", seen)
	}
}

func TestSSRFSafeClient_WithoutContentCaptureHidesTheDestination(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)
	srv := newTraceparentServer(t)

	fetchWithMethodUnderSpan(t, "secret-verb", srv.URL, true)

	span := onlyClient(t, exp)
	for _, a := range span.Attributes {
		switch string(a.Key) {
		case tracing.AttrServerAddress, tracing.AttrServerPort, tracing.AttrURLFull, tracing.AttrHTTPRequestMethodOriginal:
			t.Errorf("attribute %s = %q recorded with capture off, want none", a.Key, a.Value.String())
		}
		if strings.Contains(a.Value.String(), "secret") {
			t.Errorf("attribute %s leaks the path or query: %q", a.Key, a.Value.String())
		}
	}
	if strings.Contains(span.Name, "secret") {
		t.Errorf("span name %q leaks the path", span.Name)
	}
}

func TestSSRFSafeClient_StillBlocksLoopbackWhenTraced(t *testing.T) {
	tracingtest.Install(t)
	srv := newTraceparentServer(t)
	ctx, parent := tracing.Tracer().Start(t.Context(), "tool")
	defer parent.End()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	resp, err := newSSRFSafeClient(5*time.Second, false).Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("loopback request succeeded with allowLoopback=false")
	}
	if seen := srv.traceparents(); len(seen) != 0 {
		t.Errorf("server was reached %d times despite the SSRF block", len(seen))
	}
}
