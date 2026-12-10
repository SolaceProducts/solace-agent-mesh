// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

type traceCollector struct {
	mu       sync.Mutex
	requests []*coltracepb.ExportTraceServiceRequest
}

func (c *traceCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	var rd io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer func() { _ = gz.Close() }()
		rd = gz
	}
	body, err := io.ReadAll(rd)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req := &coltracepb.ExportTraceServiceRequest{}
	if err := proto.Unmarshal(body, req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.requests = append(c.requests, req)
	c.mu.Unlock()
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}

func (c *traceCollector) spanNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var names []string
	for _, req := range c.requests {
		for _, rs := range req.GetResourceSpans() {
			for _, ss := range rs.GetScopeSpans() {
				for _, s := range ss.GetSpans() {
					names = append(names, s.GetName())
				}
			}
		}
	}
	return names
}

func (c *traceCollector) serviceNames() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var names []string
	for _, req := range c.requests {
		for _, rs := range req.GetResourceSpans() {
			for _, kv := range rs.GetResource().GetAttributes() {
				if kv.GetKey() == "service.name" {
					names = append(names, kv.GetValue().GetStringValue())
				}
			}
		}
	}
	return names
}

func TestInstallOTLPTraces_ExportsSpansWithServiceNameThroughRuntime(t *testing.T) {
	t.Setenv("SAM_FEATURE_OTEL_TRACING", "true")
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	collector := &traceCollector{}
	server := httptest.NewServer(collector)
	defer server.Close()

	root := tracesExporterCfg(server.URL, map[string]any{"timeout": 5})
	register, err := InstallOTLPTraces(t.Context(), root, nil, "sam-wiring-test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("InstallOTLPTraces: %v", err)
	}
	rt := runtime.NewRuntime(nil, nil)
	register(rt)

	if err := rt.Init(t.Context()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	_, span := tracing.Tracer().Start(t.Context(), "wiring.span")
	span.End()

	stopCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := rt.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if names := collector.spanNames(); !slices.Contains(names, "wiring.span") {
		t.Errorf("exported spans = %v, want wiring.span", names)
	}
	if got := collector.serviceNames(); !slices.Contains(got, "sam-wiring-test") {
		t.Errorf("service.name resources = %v, want sam-wiring-test", got)
	}
}
