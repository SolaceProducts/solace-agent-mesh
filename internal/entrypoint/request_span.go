// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	errorTypeRPC          = "rpc_error"
	errorTypeTaskFailed   = "task_failed"
	errorTypeTaskRejected = "task_rejected"
)

func (g *GatewayCore) beginRequestSpan(ctx context.Context, taskID, agentName string, userProps *a2a.UserProperties, message a2a.Message, inbound tracing.Inbound) context.Context {
	ctx, startOpts := tracing.ContinueInbound(ctx, inbound)
	ctx = tracing.WithSAMTraceID(ctx, userProps.TraceID)
	ctx = tracing.WithMetadata(ctx, tracing.Metadata{
		ThreadID:   message.ContextID,
		UserID:     userProps.UserID,
		TaskID:     taskID,
		SAMTraceID: userProps.TraceID,
	})
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrSAMTaskID, taskID),
		attribute.String(tracing.AttrSAMTraceID, userProps.TraceID),
	}
	if agentName != "" {
		attrs = append(attrs, attribute.String(tracing.AttrSAMAgent, agentName))
	}
	startOpts = append(startOpts, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attrs...))
	ctx, span := tracing.Tracer().Start(ctx, "sam.request "+g.cfg.GatewayID, startOpts...)
	if tracing.RecordsContent(span) {
		if text := partsText(message.Parts); text != "" {
			span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(text)))
		}
	}
	if span.IsRecording() {
		if previous, loaded := g.spans.Swap(taskID, span); loaded {
			endForgotten(previous.(trace.Span))
		}
	}
	return ctx
}

func (g *GatewayCore) endRequestSpan(taskID string, task *a2a.Task, rpcErr *a2a.Error) {
	v, ok := g.spans.LoadAndDelete(taskID)
	if !ok {
		return
	}
	span := v.(trace.Span)
	switch {
	case rpcErr != nil:
		tracing.SetError(span, tracing.ErrorTypeFromCode(rpcErr.Code, errorTypeRPC), rpcErr.Message)
	case task != nil && task.Status.State == a2a.TaskStateFailed:
		tracing.SetError(span, errorTypeTaskFailed, "task "+string(task.Status.State))
	case task != nil && task.Status.State == a2a.TaskStateRejected:
		tracing.SetError(span, errorTypeTaskRejected, "task "+string(task.Status.State))
	}
	if task != nil && task.Status.Message != nil && tracing.RecordsContent(span) {
		if text := partsText(task.Status.Message.Parts); text != "" {
			span.SetAttributes(attribute.String(tracing.AttrOutputValue, tracing.Truncate(text)))
		}
	}
	span.End()
}

func (g *GatewayCore) forgetRequestSpan(taskID string) {
	if v, ok := g.spans.LoadAndDelete(taskID); ok {
		endForgotten(v.(trace.Span))
	}
}

func endForgotten(span trace.Span) {
	span.SetAttributes(attribute.Bool(tracing.AttrSAMRequestForgotten, true))
	span.End()
}

func (g *GatewayCore) forgetAllRequestSpans() {
	g.spans.Range(func(key, _ any) bool {
		g.forgetRequestSpan(key.(string))
		return true
	})
}

func partsText(parts []a2a.Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind != "text" || p.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(p.Text)
	}
	return b.String()
}
