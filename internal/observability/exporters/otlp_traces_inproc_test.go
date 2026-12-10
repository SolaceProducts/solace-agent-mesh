// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/exporters"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type otlpHTTPTraceRecorder struct {
	mu       sync.Mutex
	paths    []string
	requests [][]byte
	headers  []http.Header
	server   *httptest.Server
}

func newOTLPHTTPTraceRecorder() *otlpHTTPTraceRecorder {
	r := &otlpHTTPTraceRecorder{}
	r.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() { _ = req.Body.Close() }()
		var rd io.Reader = req.Body
		if req.Header.Get("Content-Encoding") == "gzip" {
			gz, err := gzip.NewReader(req.Body)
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
		r.mu.Lock()
		r.paths = append(r.paths, req.URL.Path)
		r.requests = append(r.requests, body)
		r.headers = append(r.headers, req.Header.Clone())
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	return r
}

func (r *otlpHTTPTraceRecorder) Close() { r.server.Close() }

func (r *otlpHTTPTraceRecorder) snapshot() ([]string, []*coltracepb.ExportTraceServiceRequest, []http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	decoded := make([]*coltracepb.ExportTraceServiceRequest, 0, len(r.requests))
	for _, b := range r.requests {
		req := &coltracepb.ExportTraceServiceRequest{}
		if err := proto.Unmarshal(b, req); err != nil {
			panic(err)
		}
		decoded = append(decoded, req)
	}
	return append([]string{}, r.paths...), decoded, append([]http.Header{}, r.headers...)
}

func spansOf(reqs []*coltracepb.ExportTraceServiceRequest) []*tracepb.Span {
	var out []*tracepb.Span
	for _, req := range reqs {
		for _, rs := range req.GetResourceSpans() {
			for _, ss := range rs.GetScopeSpans() {
				out = append(out, ss.GetSpans()...)
			}
		}
	}
	return out
}

func spanNames(reqs []*coltracepb.ExportTraceServiceRequest) []string {
	var names []string
	for _, s := range spansOf(reqs) {
		names = append(names, s.GetName())
	}
	return names
}

func stringAttr(attrs []*commonpb.KeyValue, key string) (string, bool) {
	for _, kv := range attrs {
		if kv.GetKey() == key {
			return kv.GetValue().GetStringValue(), true
		}
	}
	return "", false
}

func newStartedTraceProvider(t *testing.T, cfg exporters.ExporterConfig, res *resource.Resource) *exporters.TraceProvider {
	t.Helper()
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{cfg}, res, nil)
	if err != nil {
		t.Fatalf("NewTraceProvider: %v", err)
	}
	if err := tp.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := tp.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = tp.Stop(context.Background()) })
	return tp
}

func stopWithTimeout(t *testing.T, tp *exporters.TraceProvider) {
	t.Helper()
	stopCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := tp.Stop(stopCtx); err != nil {
		t.Fatalf("Stop must flush without error: %v", err)
	}
}

func httpTraceConfig(rec *otlpHTTPTraceRecorder) exporters.ExporterConfig {
	return exporters.ExporterConfig{
		Type: "otlp", Endpoint: rec.server.URL, Protocol: "http", Traces: true, Timeout: 5, SampleRatio: 1,
	}
}

func langSmithHTTPTraceConfig(rec *otlpHTTPTraceRecorder) exporters.ExporterConfig {
	cfg := httpTraceConfig(rec)
	cfg.LangSmithAttrs = exporters.LangSmithAttributesOn
	return cfg
}

func TestOTLPTraces_EndToEnd(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	cfg := langSmithHTTPTraceConfig(rec)
	cfg.Headers = map[string]string{"x-api-key": "ls-secret", "Langsmith-Project": "sam-proto"}
	cfg.CaptureContent = true
	cfg.ContentMaxBytes = 1024
	res := resource.NewSchemaless(attribute.String("service.name", "sam-inproc"))
	tp := newStartedTraceProvider(t, cfg, res)

	if !tracing.CaptureContent() {
		t.Error("Init must apply capture_content")
	}
	extracted := tracing.Extract(t.Context(), map[string]string{
		tracing.PropTraceParent: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	})
	if !trace.SpanContextFromContext(extracted).IsValid() {
		t.Error("Init must install a propagator that handles traceparent")
	}

	samID := uuid.Must(uuid.NewV7())
	ctx := tracing.WithSAMTraceID(t.Context(), samID.String())
	ctx = tracing.WithMetadata(ctx, tracing.Metadata{ThreadID: "thread-42"})
	_, span := tracing.Tracer().Start(ctx, "gateway.request")
	span.End()

	stopWithTimeout(t, tp)
	if err := tp.Health(); err != nil {
		t.Errorf("Health after Stop: %v", err)
	}

	paths, reqs, headers := rec.snapshot()
	if len(paths) == 0 {
		t.Fatal("expected at least one OTLP trace request, got 0")
	}
	if paths[0] != "/v1/traces" {
		t.Errorf("path = %q, want /v1/traces", paths[0])
	}
	if got := headers[0].Get("x-api-key"); got != "ls-secret" {
		t.Errorf("x-api-key = %q", got)
	}
	if got := headers[0].Get("Langsmith-Project"); got != "sam-proto" {
		t.Errorf("Langsmith-Project = %q", got)
	}
	if got, ok := stringAttr(reqs[0].GetResourceSpans()[0].GetResource().GetAttributes(), "service.name"); !ok || got != "sam-inproc" {
		t.Errorf("resource service.name = %q (present=%v), want sam-inproc", got, ok)
	}
	spans := spansOf(reqs)
	if len(spans) != 1 || spans[0].GetName() != "gateway.request" {
		t.Fatalf("spans = %v, want exactly gateway.request", spanNames(reqs))
	}
	if !bytes.Equal(spans[0].GetTraceId(), samID[:]) {
		t.Errorf("trace id = %x, want the SAM trace id %x", spans[0].GetTraceId(), samID[:])
	}
	if got, _ := stringAttr(spans[0].GetAttributes(), "langsmith.metadata.thread_id"); got != "thread-42" {
		t.Errorf("thread_id attribute = %q, want thread-42", got)
	}
}

func TestOTLPTraces_GzipSetsContentEncoding(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	cfg := httpTraceConfig(rec)
	cfg.Compression = exporters.CompressionGzip
	tp := newStartedTraceProvider(t, cfg, nil)

	_, span := tracing.Tracer().Start(t.Context(), "zipped")
	span.End()
	stopWithTimeout(t, tp)

	_, reqs, headers := rec.snapshot()
	if len(headers) == 0 {
		t.Fatal("no request received")
	}
	if got := headers[0].Get("Content-Encoding"); got != "gzip" {
		t.Errorf("Content-Encoding = %q, want gzip", got)
	}
	if !slices.Contains(spanNames(reqs), "zipped") {
		t.Errorf("gzip body did not decode to the span, got %v", spanNames(reqs))
	}
}

func TestOTLPTraces_OnlyInstalledTracerIsExported(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	tp := newStartedTraceProvider(t, httpTraceConfig(rec), nil)

	_, foreign := otel.GetTracerProvider().Tracer("x").Start(t.Context(), "foreign.library.span")
	foreign.End()
	_, ours := tracing.Tracer().Start(t.Context(), "sam.span")
	ours.End()
	stopWithTimeout(t, tp)

	_, reqs, _ := rec.snapshot()
	names := spanNames(reqs)
	if !slices.Contains(names, "sam.span") {
		t.Errorf("SAM span missing from export: %v", names)
	}
	if slices.Contains(names, "foreign.library.span") {
		t.Errorf("a span from the global OTel provider was exported: %v", names)
	}
}

func TestOTLPTraces_InvalidUTF8AttributeDoesNotDropNeighbours(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	tp := newStartedTraceProvider(t, httpTraceConfig(rec), nil)

	for _, name := range []string{"span.before", "span.bad", "span.after"} {
		_, span := tracing.Tracer().Start(t.Context(), name)
		if name == "span.bad" {
			span.SetAttributes(attribute.String("output.value", tracing.Truncate("ok\xff\xfe")))
		}
		span.End()
	}
	stopWithTimeout(t, tp)

	_, reqs, _ := rec.snapshot()
	names := spanNames(reqs)
	for _, want := range []string{"span.before", "span.bad", "span.after"} {
		if !slices.Contains(names, want) {
			t.Errorf("span %q did not arrive, got %v", want, names)
		}
	}
}

func TestOTLPTraces_StopIsIdempotent(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{httpTraceConfig(rec)}, nil, nil)
	if err != nil {
		t.Fatalf("NewTraceProvider: %v", err)
	}
	for i := range 2 {
		if err := tp.Stop(context.Background()); err != nil {
			t.Fatalf("Stop #%d: %v", i, err)
		}
	}
}

func TestOTLPTraces_InitTwiceThenStopRestoresTheNoopPipeline(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{httpTraceConfig(rec)}, nil, nil)
	if err != nil {
		t.Fatalf("NewTraceProvider: %v", err)
	}
	for i := range 2 {
		if err := tp.Init(t.Context(), nil); err != nil {
			t.Fatalf("Init #%d: %v", i, err)
		}
	}
	if err := tp.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	_, span := tracing.Tracer().Start(context.Background(), "after.stop")
	defer span.End()
	if span.IsRecording() {
		t.Fatal("a span started after Stop is recording; Stop did not restore the no-op pipeline")
	}
	props := map[string]string{}
	tracing.Inject(tracing.ExtractTraceParent(context.Background(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", ""), props)
	if len(props) != 0 {
		t.Fatalf("trace context is still relayed after Stop: %v", props)
	}
}

func TestOTLPTraces_StopKeepsFirstErrorForLaterStopAndHealth(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	tp := newStartedTraceProvider(t, httpTraceConfig(rec), nil)
	_, span := tracing.Tracer().Start(t.Context(), "pending")
	span.End()

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	first := tp.Stop(canceled)
	if !errors.Is(first, context.Canceled) {
		t.Fatalf("first Stop = %v, want a context.Canceled error", first)
	}
	if second := tp.Stop(context.Background()); second == nil || second.Error() != first.Error() {
		t.Errorf("second Stop = %v, want the first error %v", second, first)
	}
	if h := tp.Health(); h == nil || h.Error() != first.Error() {
		t.Errorf("Health = %v, want the first error %v", h, first)
	}
}

func TestOTLPTraces_HashedUserIDIsExportedWithCaptureOff(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	cfg := langSmithHTTPTraceConfig(rec)
	cfg.UserIDMode = "hashed"
	cfg.UserIDSalt = "0123456789abcdef-salt"
	tp := newStartedTraceProvider(t, cfg, nil)

	ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{UserID: "alice@example.com"})
	_, span := tracing.Tracer().Start(ctx, "gateway.request")
	span.End()
	stopWithTimeout(t, tp)

	_, reqs, _ := rec.snapshot()
	spans := spansOf(reqs)
	if len(spans) != 1 {
		t.Fatalf("spans = %v, want exactly gateway.request", spanNames(reqs))
	}
	want := "h1:50284e800e79be80e16d30c01221a082c2814686b266de6022a1092be83f4008"
	if got, _ := stringAttr(spans[0].GetAttributes(), "langsmith.metadata.user_id"); got != want {
		t.Errorf("user_id = %q, want the salted hash %q", got, want)
	}
	if tracing.CaptureContent() {
		t.Error("capture must stay off")
	}
}

func TestOTLPTraces_InitAppliesInboundTraceContextAndStopResetsIt(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	in := tracing.Inbound{TraceParent: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}

	cfg := httpTraceConfig(rec)
	cfg.InboundTraceContext = tracing.InboundModeParent
	tp := newStartedTraceProvider(t, cfg, nil)

	ctx, opts := tracing.ContinueInbound(t.Context(), in)
	if !trace.SpanContextFromContext(ctx).IsValid() || len(opts) != 0 {
		t.Error("under inbound_trace_context parent the caller must be made the parent, not linked")
	}
	stopWithTimeout(t, tp)

	t.Cleanup(tracing.Install(sdktrace.NewTracerProvider()))
	ctx, opts = tracing.ContinueInbound(t.Context(), in)
	if trace.SpanContextFromContext(ctx).IsValid() || len(opts) == 0 {
		t.Error("after Stop the caller must be linked again (the parent mode must be reset)")
	}
}

func TestOTLPTraces_InitAppliesBrokerTraceContextAndStopResetsIt(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	cfg := httpTraceConfig(rec)
	cfg.BrokerTraceContext = true
	tp := newStartedTraceProvider(t, cfg, nil)
	if !tracing.PrefersBrokerTraceContext() {
		t.Error("broker_trace_context: true must make receivers prefer the broker's transport trace context")
	}
	stopWithTimeout(t, tp)
	if tracing.PrefersBrokerTraceContext() {
		t.Error("after Stop the broker's transport trace context must no longer be preferred")
	}
}

func TestOTLPTraces_StopResetsTheUserIDMode(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()

	cfg := httpTraceConfig(rec)
	cfg.UserIDMode = "omit"
	tp := newStartedTraceProvider(t, cfg, nil)
	stopWithTimeout(t, tp)

	tracing.SetContentCapture(true, 0)
	mem := tracetest.NewInMemoryExporter()
	local := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(mem), true)))
	t.Cleanup(tracing.Install(local))
	ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{UserID: "alice@example.com"})
	_, span := tracing.Tracer().Start(ctx, "after.stop")
	span.End()

	spans := mem.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	var got string
	for _, kv := range spans[0].Attributes {
		if string(kv.Key) == "langsmith.metadata.user_id" {
			got = kv.Value.AsString()
		}
	}
	if got != "alice@example.com" {
		t.Errorf("user_id = %q after Stop, want the raw id (the omit policy must be reset)", got)
	}
}
