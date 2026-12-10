// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	samlog "github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/exporters"
)

func exportedLogRecords(t *testing.T, rec *otlpHTTPLogRecorder) []*logspb.LogRecord {
	t.Helper()
	reqs, _ := rec.Snapshot()
	var out []*logspb.LogRecord
	for _, body := range reqs {
		var req collogspb.ExportLogsServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Fatalf("unmarshal OTLP logs request: %v", err)
		}
		for _, rl := range req.GetResourceLogs() {
			for _, sl := range rl.GetScopeLogs() {
				out = append(out, sl.GetLogRecords()...)
			}
		}
	}
	return out
}

func TestOTLPLogs_SpanContextFillsRecordTraceFields(t *testing.T) {
	t.Parallel()
	rec := newOTLPHTTPLogRecorder()
	defer rec.Close()

	cfgs := []exporters.ExporterConfig{{
		Type: "otlp", Endpoint: rec.URL(), Protocol: "http", Logs: true, LogLevel: "INFO", Timeout: 5,
	}}
	lp, err := exporters.NewLogProvider(t.Context(), cfgs, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewLogProvider: %v", err)
	}
	defer func() { _ = lp.Stop(context.Background()) }()

	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	spanCtx := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled,
	}))

	var stderr bytes.Buffer
	base := slog.New(samlog.NewHandler(&stderr, &slog.HandlerOptions{Level: slog.LevelInfo}, "json"))
	logger := samlog.AttachHandlers(base, lp.Handlers()...)
	logger.InfoContext(spanCtx, "with-span")
	logger.Info("without-span")

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := lp.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	records := exportedLogRecords(t, rec)
	byBody := map[string]*logspb.LogRecord{}
	for _, r := range records {
		byBody[r.GetBody().GetStringValue()] = r
	}

	withSpan, ok := byBody["with-span"]
	if !ok {
		t.Fatalf("with-span record not exported; got %d records", len(records))
	}
	if !bytes.Equal(withSpan.GetTraceId(), tid[:]) {
		t.Errorf("TraceId = %x, want %x", withSpan.GetTraceId(), tid[:])
	}
	if !bytes.Equal(withSpan.GetSpanId(), sid[:]) {
		t.Errorf("SpanId = %x, want %x", withSpan.GetSpanId(), sid[:])
	}
	for _, kv := range withSpan.GetAttributes() {
		if kv.GetKey() == "trace_id" || kv.GetKey() == "span_id" {
			t.Errorf("OTLP record duplicates %s as an attribute; trace fields already carry it", kv.GetKey())
		}
	}

	withoutSpan, ok := byBody["without-span"]
	if !ok {
		t.Fatalf("without-span record not exported; got %d records", len(records))
	}
	if len(withoutSpan.GetTraceId()) != 0 || len(withoutSpan.GetSpanId()) != 0 {
		t.Errorf("contextless record has trace fields: trace=%x span=%x", withoutSpan.GetTraceId(), withoutSpan.GetSpanId())
	}

	if !bytes.Contains(stderr.Bytes(), []byte(`"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`)) {
		t.Errorf("stderr JSON line missing trace_id: %s", stderr.String())
	}
}
