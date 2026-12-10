// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spanrelay

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	scopeName    = "sam-tool"
	maxAttrs     = 128
	maxEvents    = 128
	prefixSAM    = "sam."
	prefixLangSm = "langsmith."
)

var contentKeys = map[string]bool{
	tracing.AttrInputValue:       true,
	tracing.AttrOutputValue:      true,
	"gen_ai.input.messages":      true,
	"gen_ai.output.messages":     true,
	"gen_ai.system_instructions": true,
	"gen_ai.tool.call.arguments": true,
	"gen_ai.tool.call.result":    true,
	"exception.message":          true,
	"exception.stacktrace":       true,
	"url.query":                  true,
	"http.target":                true,
	"db.statement":               true,
	"db.query.text":              true,
	"gen_ai.prompt":              true,
	"gen_ai.completion":          true,
}

const legacyURLKey = "http.url"

const exceptionEvent = "exception"

func Accept(parent trace.SpanContext, notBefore time.Time, spans []Span) (kept []sdktrace.ReadOnlySpan, rejected int) {
	if len(spans) > MaxSpans {
		rejected = len(spans) - MaxSpans
		spans = spans[:MaxSpans]
	}
	if !parent.IsValid() {
		return nil, rejected + len(spans)
	}
	window := timeWindow{notBefore: notBefore, now: time.Now()}
	valid := make([]validSpan, 0, len(spans))
	budget := MaxBytes
	for _, s := range spans {
		v, ok := validate(parent, s)
		if !ok {
			rejected++
			continue
		}
		size := encodedSize(s)
		if size > budget {
			budget = 0
			rejected++
			continue
		}
		budget -= size
		valid = append(valid, v)
	}

	known := map[trace.SpanID]bool{parent.SpanID(): true}
	pending := valid
	for len(pending) > 0 {
		var next []validSpan
		for _, v := range pending {
			switch {
			case known[v.id]:
				rejected++
			case known[v.parentID]:
				known[v.id] = true
				kept = append(kept, v.snapshot(parent, window))
			default:
				next = append(next, v)
			}
		}
		if len(next) == len(pending) {
			rejected += len(next)
			break
		}
		pending = next
	}
	return kept, rejected
}

type timeWindow struct {
	notBefore time.Time
	now       time.Time
}

func (w timeWindow) clamp(t time.Time) time.Time {
	if t.Before(w.notBefore) {
		return w.notBefore
	}
	if t.After(w.now) {
		return w.now
	}
	return t
}

func encodedSize(s Span) int {
	data, err := json.Marshal(s)
	if err != nil {
		return MaxBytes + 1
	}
	return len(data)
}

type validSpan struct {
	wire     Span
	id       trace.SpanID
	parentID trace.SpanID
}

func validate(parent trace.SpanContext, s Span) (validSpan, bool) {
	traceID, err := trace.TraceIDFromHex(s.TraceID)
	if err != nil || traceID != parent.TraceID() {
		return validSpan{}, false
	}
	id, err := trace.SpanIDFromHex(s.SpanID)
	if err != nil || !id.IsValid() {
		return validSpan{}, false
	}
	parentID, err := trace.SpanIDFromHex(s.ParentSpanID)
	if err != nil || !parentID.IsValid() {
		return validSpan{}, false
	}
	return validSpan{wire: s, id: id, parentID: parentID}, true
}

func (v validSpan) snapshot(parent trace.SpanContext, window timeWindow) sdktrace.ReadOnlySpan {
	start := window.clamp(time.Unix(0, v.wire.StartUnixNano))
	end := window.clamp(time.Unix(0, v.wire.EndUnixNano))
	if end.Before(start) {
		end = start
	}
	stub := tracetest.SpanStub{
		Name: tracing.Truncate(v.wire.Name),
		SpanContext: trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    parent.TraceID(),
			SpanID:     v.id,
			TraceFlags: parent.TraceFlags(),
		}),
		Parent: trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    parent.TraceID(),
			SpanID:     v.parentID,
			TraceFlags: parent.TraceFlags(),
		}),
		SpanKind:             parseKind(v.wire.Kind),
		StartTime:            start,
		EndTime:              end,
		Attributes:           decodeAttrs(v.wire.Attributes),
		InstrumentationScope: instrumentation.Scope{Name: scopeName},
	}
	stub.Status.Code = parseStatus(v.wire.StatusCode)
	stub.Status.Description = relayedStatusDescription(v.wire)
	withContent := tracing.CaptureContent()
	for _, e := range v.wire.Events[:min(len(v.wire.Events), maxEvents)] {
		if !withContent && e.Name == exceptionEvent {
			continue
		}
		stub.Events = append(stub.Events, sdktrace.Event{
			Name:       tracing.Truncate(e.Name),
			Time:       window.clamp(time.Unix(0, e.TimeUnixNano)),
			Attributes: decodeAttrs(e.Attributes),
		})
	}
	return stub.Snapshot()
}

func relayedStatusDescription(s Span) string {
	if tracing.CaptureContent() {
		return tracing.Truncate(s.StatusDescription)
	}
	for _, a := range s.Attributes {
		if a.Key != tracing.AttrErrorType {
			continue
		}
		if kv, err := decodeAttr(a, tracing.Truncate); err == nil {
			return kv.Value.String()
		}
	}
	return ""
}

func decodeAttrs(in []Attr) []attribute.KeyValue {
	var out []attribute.KeyValue
	withContent := tracing.CaptureContent()
	for _, a := range in {
		if len(out) == maxAttrs {
			break
		}
		if reservedKey(a.Key) || (!withContent && contentKeys[a.Key]) {
			continue
		}
		kv, err := decodeAttr(a, tracing.Truncate)
		if err != nil {
			continue
		}
		out = append(out, kv)
	}
	return sanitizeURLFull(out, withContent)
}

func sanitizeURLFull(attrs []attribute.KeyValue, withContent bool) []attribute.KeyValue {
	template := ""
	for _, kv := range attrs {
		if kv.Key == tracing.AttrURLTemplate {
			template = kv.Value.AsString()
		}
	}
	out := attrs[:0]
	for _, kv := range attrs {
		if kv.Key == tracing.AttrURLFull || kv.Key == legacyURLKey {
			u, err := url.Parse(kv.Value.AsString())
			if err != nil || u.Scheme == "" || u.Host == "" {
				continue
			}
			kv = attribute.String(string(kv.Key), tracing.SanitizeURL(u, template, withContent))
		}
		out = append(out, kv)
	}
	return out
}

func reservedKey(key string) bool {
	switch key {
	case tracing.AttrUserID, tracing.AttrGenAIConversationID, tracing.AttrGenAIAgentName,
		tracing.AttrGenAIAgentID, tracing.AttrGenAIWorkflowName,
		"enduser.id", "enduser.pseudo.id", "session.id":
		return true
	}
	return strings.HasPrefix(key, prefixSAM) || strings.HasPrefix(key, prefixLangSm)
}
