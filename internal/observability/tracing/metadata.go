// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type Metadata struct {
	ThreadID   string
	UserID     string
	AgentName  string
	TaskID     string
	SAMTraceID string
}

type metadataKey struct{}

func WithMetadata(ctx context.Context, m Metadata) context.Context {
	cur := MetadataFrom(ctx)
	if m.ThreadID != "" {
		cur.ThreadID = m.ThreadID
	}
	if m.UserID != "" {
		cur.UserID = m.UserID
	}
	if m.AgentName != "" {
		cur.AgentName = m.AgentName
	}
	if m.TaskID != "" {
		cur.TaskID = m.TaskID
	}
	if m.SAMTraceID != "" {
		cur.SAMTraceID = m.SAMTraceID
	}
	return context.WithValue(ctx, metadataKey{}, cur)
}

func MetadataFrom(ctx context.Context) Metadata {
	m, _ := ctx.Value(metadataKey{}).(Metadata)
	return m
}

func NewMetadataProcessor(next sdktrace.SpanProcessor, langSmith bool) sdktrace.SpanProcessor {
	return metadataProcessor{next: next, langSmith: langSmith}
}

type metadataProcessor struct {
	next      sdktrace.SpanProcessor
	langSmith bool
}

func (p metadataProcessor) OnStart(parent context.Context, s sdktrace.ReadWriteSpan) {
	m := MetadataFrom(parent)
	userID := exportedUserID(m.UserID)
	setMissing(s, []attribute.KeyValue{
		attribute.String(AttrGenAIConversationID, m.ThreadID),
		attribute.String(AttrUserID, userID),
		attribute.String(AttrGenAIAgentName, m.AgentName),
		attribute.String(AttrSAMTaskID, m.TaskID),
		attribute.String(AttrSAMTraceID, m.SAMTraceID),
	})
	if p.langSmith {
		setLangSmithAttributes(s, m, userID)
	}
	p.next.OnStart(parent, s)
}

func setMissing(s sdktrace.ReadWriteSpan, candidates []attribute.KeyValue) {
	present := make(map[attribute.Key]bool, len(s.Attributes()))
	for _, kv := range s.Attributes() {
		present[kv.Key] = true
	}
	for _, kv := range candidates {
		if kv.Value.AsString() != "" && !present[kv.Key] {
			s.SetAttributes(kv)
		}
	}
}

func setLangSmithAttributes(s sdktrace.ReadWriteSpan, m Metadata, userID string) {
	s.SetAttributes(attribute.String(AttrLSSpanKind, LangSmithSpanKind(operationOf(s))))
	pairs := []struct{ key, val string }{
		{"thread_id", m.ThreadID},
		{"user_id", userID},
		{"agent_name", m.AgentName},
		{"task_id", m.TaskID},
		{"sam_trace_id", m.SAMTraceID},
	}
	for _, kv := range pairs {
		if kv.val != "" {
			s.SetAttributes(attribute.String(AttrLSMetaPrefix+kv.key, kv.val))
		}
	}
}

func operationOf(s sdktrace.ReadOnlySpan) string {
	for _, kv := range s.Attributes() {
		if kv.Key == AttrGenAIOperationName {
			return kv.Value.AsString()
		}
	}
	return ""
}

func (p metadataProcessor) OnEnd(s sdktrace.ReadOnlySpan) { p.next.OnEnd(s) }

func (p metadataProcessor) Shutdown(ctx context.Context) error { return p.next.Shutdown(ctx) }

func (p metadataProcessor) ForceFlush(ctx context.Context) error { return p.next.ForceFlush(ctx) }
