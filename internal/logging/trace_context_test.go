// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	testTraceIDHex = "4bf92f3577b34da6a3ce929d0e0e4736"
	testSpanIDHex  = "00f067aa0ba902b7"
)

func spanContextForTest(t *testing.T) context.Context {
	t.Helper()
	return spanContextWithFlags(t, trace.FlagsSampled)
}

func spanContextWithFlags(t *testing.T, flags trace.TraceFlags) context.Context {
	t.Helper()
	tid, err := trace.TraceIDFromHex(testTraceIDHex)
	if err != nil {
		t.Fatalf("TraceIDFromHex: %v", err)
	}
	sid, err := trace.SpanIDFromHex(testSpanIDHex)
	if err != nil {
		t.Fatalf("SpanIDFromHex: %v", err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: flags})
	return trace.ContextWithSpanContext(t.Context(), sc)
}

func decodeJSONLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("json.Unmarshal: %v (raw: %s)", err, buf.String())
	}
	return m
}

func TestNewHandler_JSONAddsTraceAndSpanIDsFromSpanContext(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json")).With("taskID", "task-1")

	logger.InfoContext(spanContextForTest(t), "turn started")

	m := decodeJSONLine(t, &buf)
	if m[traceIDLogKey] != testTraceIDHex {
		t.Errorf("%s = %v, want %s", traceIDLogKey, m[traceIDLogKey], testTraceIDHex)
	}
	if m[spanIDLogKey] != testSpanIDHex {
		t.Errorf("%s = %v, want %s", spanIDLogKey, m[spanIDLogKey], testSpanIDHex)
	}
	if m["taskID"] != "task-1" {
		t.Errorf("taskID = %v, want task-1", m["taskID"])
	}
}

func TestNewHandler_TextAddsTraceAndSpanIDsFromSpanContext(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "text"))

	logger.WarnContext(spanContextForTest(t), "tool failed")

	out := buf.String()
	for _, want := range []string{traceIDLogKey + "=" + testTraceIDHex, spanIDLogKey + "=" + testSpanIDHex} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in text output, got: %s", want, out)
		}
	}
}

func TestNewHandler_OmitsTraceIDsWithoutValidSpanContext(t *testing.T) {
	t.Parallel()
	noopCtx, span := noop.NewTracerProvider().Tracer("test").Start(t.Context(), "tracing flag off")
	defer span.End()

	cases := map[string]context.Context{
		"no span in context":         t.Context(),
		"invalid span context":       trace.ContextWithSpanContext(t.Context(), trace.SpanContext{}),
		"noop tracer without parent": noopCtx,
	}
	for name, ctx := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json"))

			logger.InfoContext(ctx, "no trace")

			m := decodeJSONLine(t, &buf)
			for _, key := range []string{traceIDLogKey, spanIDLogKey} {
				if _, present := m[key]; present {
					t.Errorf("unexpected %s in output: %v", key, m)
				}
			}
		})
	}
}

func TestNewHandler_ContextlessCallOmitsTraceIDs(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json"))

	logger.Info("no context")

	m := decodeJSONLine(t, &buf)
	if m[datadogMessageKey] != "no context" {
		t.Fatalf("%s = %v, want the logged record", datadogMessageKey, m[datadogMessageKey])
	}
	for _, key := range []string{traceIDLogKey, spanIDLogKey} {
		if _, present := m[key]; present {
			t.Errorf("unexpected %s in output: %v", key, m)
		}
	}
}

func TestNewHandler_SampledOutSpanStillAddsTraceIDs(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json"))

	logger.InfoContext(spanContextWithFlags(t, 0), "sampled out")

	m := decodeJSONLine(t, &buf)
	if m[traceIDLogKey] != testTraceIDHex {
		t.Errorf("%s = %v, want %s", traceIDLogKey, m[traceIDLogKey], testTraceIDHex)
	}
	if m[spanIDLogKey] != testSpanIDHex {
		t.Errorf("%s = %v, want %s", spanIDLogKey, m[spanIDLogKey], testSpanIDHex)
	}
}

func TestNewHandler_ReportsJSONHandlerInsideForAuditDetection(t *testing.T) {
	t.Parallel()
	type jsonInside interface{ JSONHandlerInside() bool }
	cases := map[string]bool{"json": true, "text": false}
	for format, want := range cases {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			h := slog.New(NewHandler(io.Discard, nil, format)).With("component", "gateway").Handler()
			marker, ok := h.(jsonInside)
			if !ok {
				t.Fatalf("%T has no JSONHandlerInside marker", h)
			}
			if got := marker.JSONHandlerInside(); got != want {
				t.Errorf("JSONHandlerInside() = %v, want %v", got, want)
			}
		})
	}
}

func TestMultiHandler_PassesSpanContextToEveryHandler(t *testing.T) {
	t.Parallel()
	var jsonBuf, textBuf bytes.Buffer
	multi := NewMultiHandler(
		NewHandler(&jsonBuf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json"),
		NewHandler(&textBuf, &slog.HandlerOptions{Level: slog.LevelDebug}, "text"),
	)
	logger := slog.New(multi).With("component", "gateway")

	logger.ErrorContext(spanContextForTest(t), "request failed", "apiKey", "secret-value")

	m := decodeJSONLine(t, &jsonBuf)
	if m[traceIDLogKey] != testTraceIDHex || m[spanIDLogKey] != testSpanIDHex {
		t.Errorf("JSON handler missing trace ids: %v", m)
	}
	if m["apiKey"] != "[REDACTED]" {
		t.Errorf("apiKey = %v, want masked", m["apiKey"])
	}
	if !strings.Contains(textBuf.String(), traceIDLogKey+"="+testTraceIDHex) {
		t.Errorf("text handler missing trace id: %s", textBuf.String())
	}
}

func TestNewHandler_GroupedLoggerKeepsTraceIDsInsideGroup(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json")).WithGroup("req")

	logger.InfoContext(spanContextForTest(t), "grouped", "path", "/x")

	m := decodeJSONLine(t, &buf)
	req, ok := m["req"].(map[string]any)
	if !ok {
		t.Fatalf("expected req group, got: %v", m)
	}
	if req[traceIDLogKey] != testTraceIDHex {
		t.Errorf("req.%s = %v, want %s", traceIDLogKey, req[traceIDLogKey], testTraceIDHex)
	}
}
