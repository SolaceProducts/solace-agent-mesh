// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package spanrelay

import (
	"encoding/json"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	MaxSpans = 128
	MaxBytes = 64 * 1024
)

const (
	typeBool         = "bool"
	typeInt64        = "int64"
	typeFloat64      = "float64"
	typeString       = "string"
	typeBoolSlice    = "bool[]"
	typeInt64Slice   = "int64[]"
	typeFloat64Slice = "float64[]"
	typeStringSlice  = "string[]"
)

type Span struct {
	TraceID           string  `json:"trace_id"`
	SpanID            string  `json:"span_id"`
	ParentSpanID      string  `json:"parent_span_id,omitempty"`
	Name              string  `json:"name"`
	Kind              string  `json:"kind"`
	StartUnixNano     int64   `json:"start_unix_nano"`
	EndUnixNano       int64   `json:"end_unix_nano"`
	Attributes        []Attr  `json:"attributes,omitempty"`
	StatusCode        string  `json:"status_code,omitempty"`
	StatusDescription string  `json:"status_description,omitempty"`
	Events            []Event `json:"events,omitempty"`
}

type Attr struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

type Event struct {
	Name         string `json:"name"`
	TimeUnixNano int64  `json:"time_unix_nano"`
	Attributes   []Attr `json:"attributes,omitempty"`
}

func encodeSpan(s sdktrace.ReadOnlySpan) Span {
	out := Span{
		TraceID:           s.SpanContext().TraceID().String(),
		SpanID:            s.SpanContext().SpanID().String(),
		Name:              s.Name(),
		Kind:              s.SpanKind().String(),
		StartUnixNano:     s.StartTime().UnixNano(),
		EndUnixNano:       s.EndTime().UnixNano(),
		Attributes:        encodeAttrs(s.Attributes()),
		StatusDescription: s.Status().Description,
	}
	if parent := s.Parent(); parent.SpanID().IsValid() {
		out.ParentSpanID = parent.SpanID().String()
	}
	if code := s.Status().Code; code != codes.Unset {
		out.StatusCode = code.String()
	}
	for _, e := range s.Events() {
		out.Events = append(out.Events, Event{
			Name:         e.Name,
			TimeUnixNano: e.Time.UnixNano(),
			Attributes:   encodeAttrs(e.Attributes),
		})
	}
	return out
}

func encodeAttrs(kvs []attribute.KeyValue) []Attr {
	var out []Attr
	for _, kv := range kvs {
		typ, ok := wireType(kv.Value.Type())
		if !ok {
			continue
		}
		raw, err := json.Marshal(kv.Value.AsInterface())
		if err != nil {
			continue
		}
		out = append(out, Attr{Key: string(kv.Key), Type: typ, Value: raw})
	}
	return out
}

func wireType(t attribute.Type) (string, bool) {
	switch t {
	case attribute.BOOL:
		return typeBool, true
	case attribute.INT64:
		return typeInt64, true
	case attribute.FLOAT64:
		return typeFloat64, true
	case attribute.STRING:
		return typeString, true
	case attribute.BOOLSLICE:
		return typeBoolSlice, true
	case attribute.INT64SLICE:
		return typeInt64Slice, true
	case attribute.FLOAT64SLICE:
		return typeFloat64Slice, true
	case attribute.STRINGSLICE:
		return typeStringSlice, true
	}
	return "", false
}

func decodeAttr(a Attr, truncate func(string) string) (attribute.KeyValue, error) {
	if a.Key == "" {
		return attribute.KeyValue{}, fmt.Errorf("empty attribute key")
	}
	switch a.Type {
	case typeBool:
		return decodeAs(a, attribute.Bool)
	case typeInt64:
		return decodeAs(a, attribute.Int64)
	case typeFloat64:
		return decodeAs(a, attribute.Float64)
	case typeString:
		return decodeAs(a, func(k string, v string) attribute.KeyValue { return attribute.String(k, truncate(v)) })
	case typeBoolSlice:
		return decodeAs(a, attribute.BoolSlice)
	case typeInt64Slice:
		return decodeAs(a, attribute.Int64Slice)
	case typeFloat64Slice:
		return decodeAs(a, attribute.Float64Slice)
	case typeStringSlice:
		return decodeAs(a, func(k string, v []string) attribute.KeyValue {
			cut := make([]string, len(v))
			for i, s := range v {
				cut[i] = truncate(s)
			}
			return attribute.StringSlice(k, cut)
		})
	}
	return attribute.KeyValue{}, fmt.Errorf("unknown attribute type %q", a.Type)
}

func decodeAs[T any](a Attr, build func(string, T) attribute.KeyValue) (attribute.KeyValue, error) {
	var v T
	if err := json.Unmarshal(a.Value, &v); err != nil {
		return attribute.KeyValue{}, fmt.Errorf("decode %s attribute: %w", a.Type, err)
	}
	return build(a.Key, v), nil
}

func parseKind(s string) trace.SpanKind {
	for _, k := range []trace.SpanKind{trace.SpanKindClient, trace.SpanKindProducer} {
		if k.String() == s {
			return k
		}
	}
	return trace.SpanKindInternal
}

func parseStatus(s string) codes.Code {
	switch s {
	case codes.Error.String():
		return codes.Error
	case codes.Ok.String():
		return codes.Ok
	}
	return codes.Unset
}
