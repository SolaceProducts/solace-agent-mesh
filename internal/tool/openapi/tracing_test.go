// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package openapi

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const petSpecFormat = `{
  "openapi": "3.0.0",
  "info": {"title": "Pets", "version": "1.0.0"},
  "servers": [{"url": %q}],
  "paths": {
    "/pets/{petId}": {
      "get": {
        "operationId": "getPet",
        "parameters": [
          {"name": "petId", "in": "path", "required": true, "schema": {"type": "string"}},
          {"name": "token", "in": "query", "schema": {"type": "string"}}
        ],
        "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object"}}}}}
      }
    }
  }
}`

type petServer struct {
	*httptest.Server
	mu           sync.Mutex
	traceparents []string
	requestURIs  []string
}

func (p *petServer) seenRequestURIs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.requestURIs...)
}

func (p *petServer) seenTraceparents() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.traceparents...)
}

func newPetServer(t *testing.T, status int) *petServer {
	t.Helper()
	ps := &petServer{}
	mux := http.NewServeMux()
	ps.Server = httptest.NewUnstartedServer(mux)
	mux.HandleFunc("/spec", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, petSpecFormat, ps.URL+"/api/v3")
	})
	mux.HandleFunc("/api/v3/pets/", func(w http.ResponseWriter, r *http.Request) {
		ps.mu.Lock()
		ps.traceparents = append(ps.traceparents, r.Header.Get("traceparent"))
		ps.requestURIs = append(ps.requestURIs, r.URL.RequestURI())
		ps.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	ps.Start()
	t.Cleanup(ps.Close)
	return ps
}

func executeGetPet(t *testing.T, ps *petServer) trace.SpanContext {
	t.Helper()
	mgr := NewManager(slog.Default(), nil)
	getPet := respLimitDiscoverOne(t, mgr, map[string]any{"specification_url": ps.URL + "/spec"})
	ctx, parent := tracing.Tracer().Start(t.Context(), "tool")
	defer parent.End()
	if _, err := mgr.ExecuteTool(ctx, getPet, map[string]any{"pet_id": "secret-pet-7", "token": "secret-query-9"}); err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	return parent.SpanContext()
}

func onlyOpenAPIClientSpan(t *testing.T, exp *tracetest.InMemoryExporter) tracetest.SpanStub {
	t.Helper()
	var spans []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			spans = append(spans, s)
		}
	}
	if len(spans) != 1 {
		t.Fatalf("exported %d CLIENT spans, want 1: %v", len(spans), spans)
	}
	return spans[0]
}

func spanAttrs(s tracetest.SpanStub) map[string]string {
	out := map[string]string{}
	for _, a := range s.Attributes {
		out[string(a.Key)] = a.Value.String()
	}
	return out
}

func TestExecuteTool_RecordsAClientSpanNamedForThePathTemplate(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)
	ps := newPetServer(t, http.StatusOK)

	parent := executeGetPet(t, ps)

	span := onlyOpenAPIClientSpan(t, exp)
	if span.Name != "GET /api/v3/pets/{petId}" {
		t.Errorf("span name = %q, want %q", span.Name, "GET /api/v3/pets/{petId}")
	}
	if span.Parent.SpanID() != parent.SpanID() {
		t.Errorf("span parent = %s, want %s", span.Parent.SpanID(), parent.SpanID())
	}
	if diff := cmp.Diff([]string{"/api/v3/pets/secret-pet-7?token=secret-query-9"}, ps.seenRequestURIs()); diff != "" {
		t.Fatalf("request the server received mismatch (-want +got):\n%s", diff)
	}
	attrs := spanAttrs(span)
	if want := ps.URL + "/api/v3/pets/{petId}"; attrs[tracing.AttrURLFull] != want {
		t.Errorf("url.full = %q, want %q", attrs[tracing.AttrURLFull], want)
	}
	for _, leaked := range []string{"secret-pet-7", "secret-query-9", span.Name + "?"} {
		if strings.Contains(attrs[tracing.AttrURLFull], leaked) || strings.Contains(span.Name, leaked) {
			t.Errorf("span leaks %q: name=%q url.full=%q", leaked, span.Name, attrs[tracing.AttrURLFull])
		}
	}
	seen := ps.seenTraceparents()
	if len(seen) != 1 || !strings.Contains(seen[0], span.SpanContext.SpanID().String()) {
		t.Errorf("server traceparents = %v, want one carrying span id %s", seen, span.SpanContext.SpanID())
	}
}

func TestExecuteTool_AnErrorStatusMarksTheSpanWithItsStatusCode(t *testing.T) {
	exp := tracingtest.Install(t)
	ps := newPetServer(t, http.StatusNotFound)

	executeGetPet(t, ps)

	attrs := spanAttrs(onlyOpenAPIClientSpan(t, exp))
	if attrs[tracing.AttrErrorType] != "404" {
		t.Errorf("error.type = %q, want 404", attrs[tracing.AttrErrorType])
	}
	if attrs[tracing.AttrHTTPResponseStatusCode] != "404" {
		t.Errorf("http.response.status_code = %q, want 404", attrs[tracing.AttrHTTPResponseStatusCode])
	}
}

func TestExecuteTool_WithoutAParentSpanSendsNoTraceparent(t *testing.T) {
	exp := tracingtest.Install(t)
	ps := newPetServer(t, http.StatusOK)
	mgr := NewManager(slog.Default(), nil)
	getPet := respLimitDiscoverOne(t, mgr, map[string]any{"specification_url": ps.URL + "/spec"})

	if _, err := mgr.ExecuteTool(t.Context(), getPet, map[string]any{"pet_id": "1"}); err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}

	if seen := ps.seenTraceparents(); len(seen) != 1 || seen[0] != "" {
		t.Errorf("server traceparents = %v, want one empty value", seen)
	}
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			t.Errorf("exported CLIENT span %q, want none without a parent span", s.Name)
		}
	}
}

func newSpecServerFor(t *testing.T, apiURL string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, petSpecFormat, apiURL)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func executeGetPetExpectingError(t *testing.T, spec *httptest.Server) error {
	t.Helper()
	mgr := NewManager(slog.Default(), nil)
	getPet := respLimitDiscoverOne(t, mgr, map[string]any{"specification_url": spec.URL})
	ctx, parent := tracing.Tracer().Start(t.Context(), "tool")
	defer parent.End()
	_, err := mgr.ExecuteTool(ctx, getPet, map[string]any{"pet_id": "1"})
	return err
}

func TestExecuteTool_AConnectionFailureEndsTheSpanWithAConnectionError(t *testing.T) {
	exp := tracingtest.Install(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	spec := newSpecServerFor(t, closedURL+"/api/v3")

	if err := executeGetPetExpectingError(t, spec); err == nil {
		t.Fatal("ExecuteTool succeeded, want a connection failure")
	}

	span := onlyOpenAPIClientSpan(t, exp)
	attrs := spanAttrs(span)
	if attrs[tracing.AttrErrorType] != "connection_error" {
		t.Errorf("error.type = %q, want connection_error", attrs[tracing.AttrErrorType])
	}
	if code, present := attrs[tracing.AttrHTTPResponseStatusCode]; present {
		t.Errorf("http.response.status_code = %q, want none: no response arrived", code)
	}
	if span.Status.Code != codes.Error {
		t.Errorf("span status = %v, want Error", span.Status.Code)
	}
}

func TestExecuteTool_ABodyThatFailsMidReadEndsTheSpanWithAnError(t *testing.T) {
	exp := tracingtest.Install(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{\"ok\"")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	t.Cleanup(api.Close)
	spec := newSpecServerFor(t, api.URL+"/api/v3")

	if err := executeGetPetExpectingError(t, spec); err == nil {
		t.Fatal("ExecuteTool succeeded, want a read failure")
	}

	span := onlyOpenAPIClientSpan(t, exp)
	attrs := spanAttrs(span)
	if attrs[tracing.AttrErrorType] == "" {
		t.Error("error.type is empty, want the body read failure recorded")
	}
	if attrs[tracing.AttrHTTPResponseStatusCode] != "200" {
		t.Errorf("http.response.status_code = %q, want 200: the headers arrived", attrs[tracing.AttrHTTPResponseStatusCode])
	}
	if span.Status.Code != codes.Error {
		t.Errorf("span status = %v, want Error", span.Status.Code)
	}
}
