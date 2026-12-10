// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spanrelay_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/spanrelay"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

const (
	parentTraceID = "0af7651916cd43dd8448eb211c80319c"
	parentSpanID  = "b7ad6b7169203331"
	foreignTrace  = "11111111111111111111111111111111"
)

var epoch = time.Unix(0, 0)

func parentContext() trace.SpanContext {
	tid, _ := trace.TraceIDFromHex(parentTraceID)
	sid, _ := trace.SpanIDFromHex(parentSpanID)
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled})
}

func recordingConfig() *spanrelay.Config {
	return &spanrelay.Config{
		TraceParent:           fmt.Sprintf("00-%s-%s-01", parentTraceID, parentSpanID),
		CaptureContent:        true,
		ContentMaxBytes:       2048,
		PropagateTraceContext: false,
	}
}

func wireSpan(id, parent string) spanrelay.Span {
	return spanrelay.Span{
		TraceID:       parentTraceID,
		SpanID:        id,
		ParentSpanID:  parent,
		Name:          "span-" + id,
		Kind:          "internal",
		StartUnixNano: 1_000,
		EndUnixNano:   2_000,
	}
}

func resetGlobals(t *testing.T) {
	t.Helper()
	t.Setenv("SAM_SPANRELAY_SERIAL", "1")
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		tracing.SetTraceContextPropagation(true)
	})
}

func TestConfigFor_NilWithoutARecordingSpan(t *testing.T) {
	t.Parallel()
	sampledOut := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, Remote: true,
	}))
	for name, ctx := range map[string]context.Context{
		"no span":               context.Background(),
		"remote sampled-out":    sampledOut,
		"non-recording sampled": trace.ContextWithSpanContext(context.Background(), parentContext()),
	} {
		if got := spanrelay.ConfigFor(ctx); got != nil {
			t.Errorf("ConfigFor(%s) = %+v, want nil", name, got)
		}
	}
}

func TestConfigFor_CarriesTheSpanContextAndGlobalSettings(t *testing.T) {
	resetGlobals(t)
	tracingtest.Install(t)
	tracing.SetContentCapture(true, 777)
	tracing.SetTraceContextPropagation(false)
	ctx, span := tracing.Tracer().Start(context.Background(), "sandbox")
	defer span.End()

	got := spanrelay.ConfigFor(ctx)
	if got == nil {
		t.Fatal("ConfigFor returned nil under a recording span")
	}
	want := &spanrelay.Config{
		TraceParent:           fmt.Sprintf("00-%s-%s-01", span.SpanContext().TraceID(), span.SpanContext().SpanID()),
		CaptureContent:        true,
		ContentMaxBytes:       777,
		PropagateTraceContext: false,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ConfigFor mismatch (-want +got):\n%s", diff)
	}
}

func TestConfig_JSONKeys(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(spanrelay.Config{TraceParent: "tp", CaptureContent: true, ContentMaxBytes: 5, PropagateTraceContext: true})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"traceparent":"tp","capture_content":true,"content_max_bytes":5,"propagate_trace_context":true}`
	if string(data) != want {
		t.Errorf("config JSON = %s, want %s", data, want)
	}
}

func TestStartRecording_NilConfigIsANoOp(t *testing.T) {
	t.Parallel()
	ctx, rec := spanrelay.StartRecording(t.Context(), nil)
	if ctx != t.Context() || rec != nil {
		t.Fatalf("StartRecording(nil) = %v, %v, want the same ctx and a nil recorder", ctx, rec)
	}
	spans, dropped := rec.Finish(t.Context())
	if spans != nil || dropped != 0 {
		t.Errorf("nil recorder Finish = %v, %d, want nil, 0", spans, dropped)
	}
}

func TestStartRecording_InvalidTraceParentRecordsNothing(t *testing.T) {
	resetGlobals(t)
	_, rec := spanrelay.StartRecording(t.Context(), &spanrelay.Config{TraceParent: "garbage"})
	if rec != nil {
		t.Fatal("recorder created from an unparseable traceparent")
	}
}

func attrsOf(kvs []attribute.KeyValue) map[string]string {
	out := map[string]string{}
	for _, kv := range kvs {
		out[string(kv.Key)] = kv.Value.Type().String() + ":" + kv.Value.String()
	}
	return out
}

func TestRecorderToAccept_RoundTrip(t *testing.T) {
	resetGlobals(t)
	cfg := recordingConfig()
	ctx, rec := spanrelay.StartRecording(t.Context(), cfg)
	if rec == nil {
		t.Fatal("no recorder")
	}
	if !tracing.CaptureContent() || tracing.ContentMaxBytes() != 2048 || tracing.PropagatesTraceContext() {
		t.Errorf("settings during recording = capture %v max %d propagate %v", tracing.CaptureContent(), tracing.ContentMaxBytes(), tracing.PropagatesTraceContext())
	}

	ctx, parent := tracing.Tracer().Start(ctx, "outer", trace.WithSpanKind(trace.SpanKindClient))
	parent.SetAttributes(
		attribute.Bool("b", true),
		attribute.Int64("i", 1<<60),
		attribute.Float64("f", 1.5),
		attribute.String("s", "text"),
		attribute.BoolSlice("bs", []bool{true, false}),
		attribute.Int64Slice("is", []int64{1, 2}),
		attribute.Float64Slice("fs", []float64{0.5}),
		attribute.StringSlice("ss", []string{"a", "b"}),
	)
	parent.AddEvent("note", trace.WithAttributes(attribute.String("k", "v")))
	parent.SetStatus(codes.Error, "boom")
	_, child := tracing.Tracer().Start(ctx, "inner")
	child.End()
	parent.End()

	spans, dropped := rec.Finish(t.Context())
	if dropped != 0 || len(spans) != 2 {
		t.Fatalf("Finish = %d spans, %d dropped, want 2 and 0", len(spans), dropped)
	}
	if tracing.CaptureContent() || !tracing.PropagatesTraceContext() {
		t.Errorf("settings after Finish = capture %v propagate %v, want them restored", tracing.CaptureContent(), tracing.PropagatesTraceContext())
	}

	data, err := json.Marshal(spans)
	if err != nil {
		t.Fatal(err)
	}
	var wire []spanrelay.Span
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	tracing.SetContentCapture(true, 0)
	kept, rejected := spanrelay.Accept(parentContext(), epoch, wire)
	if rejected != 0 || len(kept) != 2 {
		t.Fatalf("Accept = %d kept, %d rejected, want 2 and 0", len(kept), rejected)
	}

	outer, inner := kept[0], kept[1]
	if outer.Name() != "outer" || inner.Name() != "inner" {
		t.Fatalf("accepted order = %s, %s, want outer then inner", outer.Name(), inner.Name())
	}
	if outer.Parent().SpanID().String() != parentSpanID || inner.Parent().SpanID() != outer.SpanContext().SpanID() {
		t.Errorf("parents = %s, %s", outer.Parent().SpanID(), inner.Parent().SpanID())
	}
	if outer.SpanKind() != trace.SpanKindClient {
		t.Errorf("kind = %v, want client", outer.SpanKind())
	}
	wantAttrs := map[string]string{
		"b": "BOOL:true", "i": "INT64:1152921504606846976", "f": "FLOAT64:1.5", "s": "STRING:text",
		"bs": "BOOLSLICE:[true,false]", "is": "INT64SLICE:[1,2]", "fs": "FLOAT64SLICE:[0.5]", "ss": "STRINGSLICE:[\"a\",\"b\"]",
	}
	if diff := cmp.Diff(wantAttrs, attrsOf(outer.Attributes())); diff != "" {
		t.Errorf("attributes (-want +got):\n%s", diff)
	}
	if outer.Status().Code != codes.Error || outer.Status().Description != "boom" {
		t.Errorf("status = %+v", outer.Status())
	}
	events := outer.Events()
	if len(events) != 1 || events[0].Name != "note" || attrsOf(events[0].Attributes)["k"] != "STRING:v" {
		t.Errorf("events = %+v", events)
	}
	if !outer.StartTime().Before(outer.EndTime()) && !outer.StartTime().Equal(outer.EndTime()) {
		t.Errorf("start %v after end %v", outer.StartTime(), outer.EndTime())
	}
	if outer.Resource() != nil {
		t.Errorf("resource = %v, want nil so the sink stamps it", outer.Resource())
	}
	if outer.InstrumentationScope().Name != "sam-tool" {
		t.Errorf("scope = %q, want sam-tool", outer.InstrumentationScope().Name)
	}
	if !outer.SpanContext().IsSampled() {
		t.Error("accepted span is not flagged sampled")
	}
}

func TestRecorder_CapsTheSpanCountAndReportsDropped(t *testing.T) {
	resetGlobals(t)
	ctx, rec := spanrelay.StartRecording(t.Context(), recordingConfig())
	total := spanrelay.MaxSpans + 10
	for i := range total {
		_, span := tracing.Tracer().Start(ctx, fmt.Sprintf("s%03d", i))
		span.End()
	}
	spans, dropped := rec.Finish(t.Context())
	if len(spans) != spanrelay.MaxSpans || dropped != 10 {
		t.Fatalf("Finish = %d spans, %d dropped, want %d and 10", len(spans), dropped, spanrelay.MaxSpans)
	}
	if spans[0].Name != "s000" || spans[len(spans)-1].Name != fmt.Sprintf("s%03d", spanrelay.MaxSpans-1) {
		t.Errorf("kept %s..%s, want the earliest started", spans[0].Name, spans[len(spans)-1].Name)
	}
}

func TestRecorder_CapsTheEncodedSize(t *testing.T) {
	resetGlobals(t)
	cfg := recordingConfig()
	ctx, rec := spanrelay.StartRecording(t.Context(), cfg)
	big := strings.Repeat("x", 20_000)
	for i := range 10 {
		_, span := tracing.Tracer().Start(ctx, fmt.Sprintf("big%d", i))
		span.SetAttributes(attribute.String("payload", big))
		span.End()
	}
	spans, dropped := rec.Finish(t.Context())
	data, err := json.Marshal(spans)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > spanrelay.MaxBytes {
		t.Errorf("encoded spans = %d bytes, want at most %d", len(data), spanrelay.MaxBytes)
	}
	if len(spans) == 0 || dropped != 10-len(spans) {
		t.Fatalf("Finish = %d spans, %d dropped, want a non-empty prefix and the rest dropped", len(spans), dropped)
	}
	if spans[0].Name != "big0" {
		t.Errorf("first kept span = %s, want big0", spans[0].Name)
	}
}

func TestAccept_RejectsByTraceAndParent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		spans        []spanrelay.Span
		wantKept     []string
		wantRejected int
	}{
		{"direct child of the sandbox span", []spanrelay.Span{wireSpan("0000000000000001", parentSpanID)}, []string{"span-0000000000000001"}, 0},
		{"chain parent then child", []spanrelay.Span{
			wireSpan("0000000000000001", parentSpanID), wireSpan("0000000000000002", "0000000000000001"),
		}, []string{"span-0000000000000001", "span-0000000000000002"}, 0},
		{"chain listed child first", []spanrelay.Span{
			wireSpan("0000000000000002", "0000000000000001"), wireSpan("0000000000000001", parentSpanID),
		}, []string{"span-0000000000000001", "span-0000000000000002"}, 0},
		{"foreign trace id", []spanrelay.Span{func() spanrelay.Span {
			s := wireSpan("0000000000000001", parentSpanID)
			s.TraceID = foreignTrace
			return s
		}()}, nil, 1},
		{"unknown parent", []spanrelay.Span{wireSpan("0000000000000001", "00000000000000ff")}, nil, 1},
		{"no parent", []spanrelay.Span{wireSpan("0000000000000001", "")}, nil, 1},
		{"child of a rejected span", []spanrelay.Span{
			wireSpan("0000000000000001", "00000000000000ff"), wireSpan("0000000000000002", "0000000000000001"),
		}, nil, 2},
		{"cycle", []spanrelay.Span{
			wireSpan("0000000000000001", "0000000000000002"), wireSpan("0000000000000002", "0000000000000001"),
		}, nil, 2},
		{"duplicate span id", []spanrelay.Span{
			wireSpan("0000000000000001", parentSpanID), wireSpan("0000000000000001", parentSpanID),
		}, []string{"span-0000000000000001"}, 1},
		{"reuses the sandbox span id", []spanrelay.Span{wireSpan(parentSpanID, parentSpanID)}, nil, 1},
		{"malformed trace id", []spanrelay.Span{func() spanrelay.Span {
			s := wireSpan("0000000000000001", parentSpanID)
			s.TraceID = "nothex"
			return s
		}()}, nil, 1},
		{"malformed span id", []spanrelay.Span{wireSpan("zz", parentSpanID)}, nil, 1},
		{"all-zero span id", []spanrelay.Span{wireSpan("0000000000000000", parentSpanID)}, nil, 1},
		{"malformed parent id", []spanrelay.Span{wireSpan("0000000000000001", "xyz")}, nil, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			kept, rejected := spanrelay.Accept(parentContext(), epoch, tt.spans)
			var names []string
			for _, s := range kept {
				names = append(names, s.Name())
			}
			if diff := cmp.Diff(tt.wantKept, names); diff != "" {
				t.Errorf("kept (-want +got):\n%s", diff)
			}
			if rejected != tt.wantRejected {
				t.Errorf("rejected = %d, want %d", rejected, tt.wantRejected)
			}
		})
	}
}

func TestAccept_InvalidParentRejectsEverything(t *testing.T) {
	t.Parallel()
	kept, rejected := spanrelay.Accept(trace.SpanContext{}, epoch, []spanrelay.Span{wireSpan("0000000000000001", parentSpanID)})
	if len(kept) != 0 || rejected != 1 {
		t.Fatalf("Accept = %d kept, %d rejected, want 0 and 1", len(kept), rejected)
	}
}

func TestAccept_TruncatesStringsAndStatusDescription(t *testing.T) {
	resetGlobals(t)
	tracing.SetContentCapture(true, 16)
	long := strings.Repeat("y", 100)
	s := wireSpan("0000000000000001", parentSpanID)
	s.StatusCode = "Error"
	s.StatusDescription = long
	s.Attributes = []spanrelay.Attr{
		{Key: "str", Type: "string", Value: json.RawMessage(`"` + long + `"`)},
		{Key: "strs", Type: "string[]", Value: json.RawMessage(`["` + long + `"]`)},
	}
	s.Events = []spanrelay.Event{{Name: "e", TimeUnixNano: 1_500, Attributes: []spanrelay.Attr{{Key: "k", Type: "string", Value: json.RawMessage(`"` + long + `"`)}}}}

	kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
	if rejected != 0 || len(kept) != 1 {
		t.Fatalf("Accept = %d kept, %d rejected", len(kept), rejected)
	}
	want := tracing.Truncate(long)
	if got := kept[0].Status().Description; got != want {
		t.Errorf("status description = %q, want %q", got, want)
	}
	attrs := attrsOf(kept[0].Attributes())
	if attrs["str"] != "STRING:"+want || attrs["strs"] != `STRINGSLICE:["`+want+`"]` {
		t.Errorf("attributes = %v, want truncated to %q", attrs, want)
	}
	if got := attrsOf(kept[0].Events()[0].Attributes)["k"]; got != "STRING:"+want {
		t.Errorf("event attribute = %q, want truncated", got)
	}
}

func TestAccept_SkipsAttributesItCannotDecode(t *testing.T) {
	t.Parallel()
	s := wireSpan("0000000000000001", parentSpanID)
	s.Attributes = []spanrelay.Attr{
		{Key: "ok", Type: "int64", Value: json.RawMessage(`7`)},
		{Key: "wrong", Type: "int64", Value: json.RawMessage(`"seven"`)},
		{Key: "unknown", Type: "complex", Value: json.RawMessage(`1`)},
		{Key: "", Type: "string", Value: json.RawMessage(`"v"`)},
	}
	kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
	if rejected != 0 || len(kept) != 1 {
		t.Fatalf("Accept = %d kept, %d rejected", len(kept), rejected)
	}
	if diff := cmp.Diff(map[string]string{"ok": "INT64:7"}, attrsOf(kept[0].Attributes())); diff != "" {
		t.Errorf("attributes (-want +got):\n%s", diff)
	}
}

func TestAccept_CapsTheInput(t *testing.T) {
	t.Parallel()
	spans := make([]spanrelay.Span, 0, spanrelay.MaxSpans+5)
	for i := range spanrelay.MaxSpans + 5 {
		spans = append(spans, wireSpan(fmt.Sprintf("%016x", i+1), parentSpanID))
	}
	kept, rejected := spanrelay.Accept(parentContext(), epoch, spans)
	if len(kept) != spanrelay.MaxSpans || rejected != 5 {
		t.Fatalf("Accept = %d kept, %d rejected, want %d and 5", len(kept), rejected, spanrelay.MaxSpans)
	}
}

func manyAttrs(n int) []spanrelay.Attr {
	out := make([]spanrelay.Attr, n)
	for i := range out {
		out[i] = spanrelay.Attr{Key: fmt.Sprintf("k%03d", i), Type: "int64", Value: json.RawMessage(`1`)}
	}
	return out
}

func TestAccept_RejectsSpansPastTheByteBudget(t *testing.T) {
	t.Parallel()
	big := json.RawMessage(`"` + strings.Repeat("x", 20_000) + `"`)
	var spans []spanrelay.Span
	for i := range 10 {
		s := wireSpan(fmt.Sprintf("%016x", i+1), parentSpanID)
		s.Attributes = []spanrelay.Attr{{Key: "payload", Type: "string", Value: big}}
		spans = append(spans, s)
	}
	kept, rejected := spanrelay.Accept(parentContext(), epoch, spans)
	if len(kept) == 0 || len(kept) >= len(spans) {
		t.Fatalf("Accept kept %d of %d spans, want a non-empty strict prefix", len(kept), len(spans))
	}
	if rejected != len(spans)-len(kept) {
		t.Errorf("rejected = %d, want %d", rejected, len(spans)-len(kept))
	}
	if kept[0].Name() != "span-0000000000000001" {
		t.Errorf("first kept span = %s, want the first sent", kept[0].Name())
	}
	data, err := json.Marshal(spans[:len(kept)])
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > spanrelay.MaxBytes {
		t.Errorf("kept spans encode to %d bytes, want at most %d", len(data), spanrelay.MaxBytes)
	}
}

func TestAccept_CapsAttributesAndEventsPerSpan(t *testing.T) {
	t.Parallel()
	s := wireSpan("0000000000000001", parentSpanID)
	s.Attributes = manyAttrs(spanrelay.MaxSpans + 40)
	for range spanrelay.MaxSpans + 40 {
		s.Events = append(s.Events, spanrelay.Event{Name: "e", TimeUnixNano: 1_500})
	}
	s.Events[0].Attributes = manyAttrs(spanrelay.MaxSpans + 40)

	kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
	if rejected != 0 || len(kept) != 1 {
		t.Fatalf("Accept = %d kept, %d rejected, want 1 and 0", len(kept), rejected)
	}
	if got := len(kept[0].Attributes()); got != 128 {
		t.Errorf("span attributes = %d, want 128", got)
	}
	events := kept[0].Events()
	if len(events) != 128 {
		t.Fatalf("events = %d, want 128", len(events))
	}
	if got := len(events[0].Attributes); got != 128 {
		t.Errorf("event attributes = %d, want 128", got)
	}
}

func TestAccept_ClampsTimesIntoTheSandboxWindow(t *testing.T) {
	t.Parallel()
	now := time.Now()
	notBefore := now.Add(-time.Hour)
	tests := []struct {
		name       string
		start, end time.Time
		event      time.Time
	}{
		{"before the window", time.Unix(0, 1), time.Unix(0, 2), time.Unix(0, 3)},
		{"after now", now.Add(24 * time.Hour), now.Add(48 * time.Hour), now.Add(72 * time.Hour)},
		{"inside the window", notBefore.Add(time.Minute), notBefore.Add(2 * time.Minute), notBefore.Add(90 * time.Second)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := wireSpan("0000000000000001", parentSpanID)
			s.StartUnixNano, s.EndUnixNano = tt.start.UnixNano(), tt.end.UnixNano()
			s.Events = []spanrelay.Event{{Name: "e", TimeUnixNano: tt.event.UnixNano()}}

			kept, rejected := spanrelay.Accept(parentContext(), notBefore, []spanrelay.Span{s})
			if rejected != 0 || len(kept) != 1 {
				t.Fatalf("Accept = %d kept, %d rejected, want 1 and 0", len(kept), rejected)
			}
			got := kept[0]
			times := map[string]time.Time{"start": got.StartTime(), "end": got.EndTime(), "event": got.Events()[0].Time}
			for what, ts := range times {
				if ts.Before(notBefore) || ts.After(time.Now()) {
					t.Errorf("%s = %v, want within [%v, now]", what, ts, notBefore)
				}
			}
			if got.EndTime().Before(got.StartTime()) {
				t.Errorf("end %v before start %v", got.EndTime(), got.StartTime())
			}
			if tt.name == "inside the window" && !got.StartTime().Equal(tt.start) {
				t.Errorf("start = %v, want %v untouched", got.StartTime(), tt.start)
			}
		})
	}
}

func TestAccept_DropsContentAttributesUnlessTheRuntimeCapturesContent(t *testing.T) {
	str := func(k, v string) spanrelay.Attr {
		return spanrelay.Attr{Key: k, Type: "string", Value: json.RawMessage(`"` + v + `"`)}
	}
	contentKeys := []string{
		"input.value", "output.value", "gen_ai.input.messages", "gen_ai.output.messages",
		"gen_ai.system_instructions", "gen_ai.tool.call.arguments", "gen_ai.tool.call.result",
	}
	attrs := []spanrelay.Attr{str("http.request.method", "POST")}
	for _, k := range contentKeys {
		attrs = append(attrs, str(k, "secret"))
	}
	withContent := map[string]string{"http.request.method": "STRING:POST"}
	for _, k := range contentKeys {
		withContent[k] = "STRING:secret"
	}

	tests := []struct {
		name    string
		capture bool
		want    map[string]string
	}{
		{name: "capture off", capture: false, want: map[string]string{"http.request.method": "STRING:POST"}},
		{name: "capture on", capture: true, want: withContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetGlobals(t)
			tracing.SetContentCapture(tt.capture, 0)
			s := wireSpan("0000000000000001", parentSpanID)
			s.Attributes = attrs
			s.Events = []spanrelay.Event{{Name: "e", TimeUnixNano: 1_500, Attributes: attrs}}

			kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
			if rejected != 0 || len(kept) != 1 {
				t.Fatalf("Accept = %d kept, %d rejected, want 1 and 0", len(kept), rejected)
			}
			if diff := cmp.Diff(tt.want, attrsOf(kept[0].Attributes())); diff != "" {
				t.Errorf("span attributes (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.want, attrsOf(kept[0].Events()[0].Attributes)); diff != "" {
				t.Errorf("event attributes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAccept_WithholdsErrorTextAndURLDetailUnlessTheRuntimeCapturesContent(t *testing.T) {
	str := func(k, v string) spanrelay.Attr {
		return spanrelay.Attr{Key: k, Type: "string", Value: json.RawMessage(`"` + v + `"`)}
	}
	tests := []struct {
		name       string
		capture    bool
		wantDesc   string
		wantURL    string
		wantQuery  bool
		wantEvents []string
	}{
		{name: "capture off", capture: false, wantDesc: "timeout", wantURL: "https://search.example:9200/{index}/_search", wantEvents: []string{"retry"}},
		{name: "capture on", capture: true, wantDesc: "dial secret-host failed", wantURL: "https://search.example:9200/orders/_search", wantQuery: true, wantEvents: []string{"exception", "retry"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetGlobals(t)
			tracing.SetContentCapture(tt.capture, 0)
			s := wireSpan("0000000000000001", parentSpanID)
			s.StatusCode = "Error"
			s.StatusDescription = "dial secret-host failed"
			s.Attributes = []spanrelay.Attr{
				str("error.type", "timeout"),
				str("url.full", "https://user:pw@search.example:9200/orders/_search?q=secret#frag"),
				str("url.template", "/{index}/_search"),
				str("url.query", "q=secret"),
			}
			s.Events = []spanrelay.Event{
				{Name: "exception", TimeUnixNano: 1_500, Attributes: []spanrelay.Attr{str("exception.message", "secret")}},
				{Name: "retry", TimeUnixNano: 1_600},
			}

			kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
			if rejected != 0 || len(kept) != 1 {
				t.Fatalf("Accept = %d kept, %d rejected, want 1 and 0", len(kept), rejected)
			}
			span := kept[0]
			if diff := cmp.Diff(tt.wantDesc, span.Status().Description); diff != "" {
				t.Errorf("status description (-want +got):\n%s", diff)
			}
			attrs := attrsOf(span.Attributes())
			if diff := cmp.Diff("STRING:"+tt.wantURL, attrs["url.full"]); diff != "" {
				t.Errorf("url.full (-want +got):\n%s", diff)
			}
			if _, ok := attrs["url.query"]; ok != tt.wantQuery {
				t.Errorf("url.query present = %v, want %v", ok, tt.wantQuery)
			}
			var events []string
			for _, e := range span.Events() {
				events = append(events, e.Name)
			}
			if diff := cmp.Diff(tt.wantEvents, events); diff != "" {
				t.Errorf("events (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAccept_DropsReservedAttributeKeys(t *testing.T) {
	t.Parallel()
	str := func(k, v string) spanrelay.Attr {
		return spanrelay.Attr{Key: k, Type: "string", Value: json.RawMessage(`"` + v + `"`)}
	}
	attrs := []spanrelay.Attr{
		str("sam.task.id", "forged"), str("sam.str.outcome", "forged"), str("langsmith.span.kind", "forged"),
		str("user.id", "forged"), str("gen_ai.conversation.id", "forged"), str("gen_ai.agent.name", "forged"),
		str("gen_ai.agent.id", "forged"), str("gen_ai.workflow.name", "forged"), str("enduser.id", "forged"),
		str("enduser.pseudo.id", "forged"), str("session.id", "forged"),
		str("http.method", "POST"), str("samurai", "kept"), str("gen_ai.tool.name", "kept"),
	}
	s := wireSpan("0000000000000001", parentSpanID)
	s.Attributes = attrs
	s.Events = []spanrelay.Event{{Name: "e", TimeUnixNano: 1_500, Attributes: attrs}}

	kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
	if rejected != 0 || len(kept) != 1 {
		t.Fatalf("Accept = %d kept, %d rejected, want 1 and 0", len(kept), rejected)
	}
	want := map[string]string{"http.method": "STRING:POST", "samurai": "STRING:kept", "gen_ai.tool.name": "STRING:kept"}
	if diff := cmp.Diff(want, attrsOf(kept[0].Attributes())); diff != "" {
		t.Errorf("span attributes (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, attrsOf(kept[0].Events()[0].Attributes)); diff != "" {
		t.Errorf("event attributes (-want +got):\n%s", diff)
	}
}

func TestAccept_LegacyContentAndURLKeys(t *testing.T) {
	str := func(k, v string) spanrelay.Attr {
		return spanrelay.Attr{Key: k, Type: "string", Value: json.RawMessage(`"` + v + `"`)}
	}
	legacy := []string{"http.target", "db.statement", "db.query.text", "gen_ai.prompt", "gen_ai.completion"}
	tests := []struct {
		name    string
		capture bool
		wantURL string
	}{
		{name: "capture off", capture: false, wantURL: "https://search.example:9200/{index}/_search"},
		{name: "capture on", capture: true, wantURL: "https://search.example:9200/orders/_search"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetGlobals(t)
			tracing.SetContentCapture(tt.capture, 0)
			s := wireSpan("0000000000000001", parentSpanID)
			s.Attributes = []spanrelay.Attr{
				str("http.url", "https://user:pw@search.example:9200/orders/_search?q=secret#frag"),
				str("url.template", "/{index}/_search"),
			}
			for _, k := range legacy {
				s.Attributes = append(s.Attributes, str(k, "secret"))
			}
			dropped := wireSpan("0000000000000002", parentSpanID)
			dropped.Attributes = []spanrelay.Attr{str("url.full", "/relative/only"), str("http.url", "not a url")}

			kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s, dropped})
			if rejected != 0 || len(kept) != 2 {
				t.Fatalf("Accept = %d kept, %d rejected, want 2 and 0", len(kept), rejected)
			}
			attrs := attrsOf(kept[0].Attributes())
			if diff := cmp.Diff("STRING:"+tt.wantURL, attrs["http.url"]); diff != "" {
				t.Errorf("http.url (-want +got):\n%s", diff)
			}
			for _, k := range legacy {
				if _, ok := attrs[k]; ok != tt.capture {
					t.Errorf("%s present = %v, want %v", k, ok, tt.capture)
				}
			}
			if got := attrsOf(kept[1].Attributes()); len(got) != 0 {
				t.Errorf("hostless urls kept: %v", got)
			}
		})
	}
}

func TestAccept_ARelayedSpanCannotClaimToBeAServerOrConsumer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		wire string
		want trace.SpanKind
	}{
		{"server", trace.SpanKindInternal},
		{"consumer", trace.SpanKindInternal},
		{"client", trace.SpanKindClient},
		{"producer", trace.SpanKindProducer},
		{"internal", trace.SpanKindInternal},
		{"bogus", trace.SpanKindInternal},
	}
	for _, tt := range tests {
		t.Run(tt.wire, func(t *testing.T) {
			t.Parallel()
			s := wireSpan("0000000000000001", parentSpanID)
			s.Kind = tt.wire
			kept, _ := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
			if len(kept) != 1 || kept[0].SpanKind() != tt.want {
				t.Errorf("kind for %q = %v, want %v", tt.wire, kept, tt.want)
			}
		})
	}
}

func TestAccept_ByteBudgetStaysExhaustedForLaterSmallSpans(t *testing.T) {
	t.Parallel()
	huge := wireSpan("0000000000000001", parentSpanID)
	huge.Attributes = []spanrelay.Attr{{Key: "payload", Type: "string", Value: json.RawMessage(`"` + strings.Repeat("x", spanrelay.MaxBytes) + `"`)}}
	small := wireSpan("0000000000000002", parentSpanID)

	kept, rejected := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{huge, small})
	if len(kept) != 0 || rejected != 2 {
		t.Errorf("Accept = %d kept, %d rejected, want 0 and 2", len(kept), rejected)
	}
}

func TestAccept_EndBeforeStartIsRaisedToStart(t *testing.T) {
	t.Parallel()
	now := time.Now()
	s := wireSpan("0000000000000001", parentSpanID)
	s.StartUnixNano = now.Add(-time.Minute).UnixNano()
	s.EndUnixNano = now.Add(-time.Hour).UnixNano()

	kept, _ := spanrelay.Accept(parentContext(), now.Add(-2*time.Hour), []spanrelay.Span{s})
	if len(kept) != 1 || !kept[0].EndTime().Equal(kept[0].StartTime()) {
		t.Fatalf("kept = %v, want one span whose end equals its start", kept)
	}
}

func TestAccept_TruncatesSpanAndEventNames(t *testing.T) {
	resetGlobals(t)
	tracing.SetContentCapture(true, 16)
	long := strings.Repeat("n", 100)
	s := wireSpan("0000000000000001", parentSpanID)
	s.Name = long
	s.Events = []spanrelay.Event{{Name: long, TimeUnixNano: 1_500}}

	kept, _ := spanrelay.Accept(parentContext(), epoch, []spanrelay.Span{s})
	if len(kept) != 1 {
		t.Fatalf("kept %d spans, want 1", len(kept))
	}
	want := tracing.Truncate(long)
	if kept[0].Name() != want || kept[0].Events()[0].Name != want || len(want) >= len(long) {
		t.Errorf("name %q, event %q, want both %q", kept[0].Name(), kept[0].Events()[0].Name, want)
	}
}
