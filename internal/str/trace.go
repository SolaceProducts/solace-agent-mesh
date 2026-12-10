// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/spanrelay"
)

const (
	spanNameInvoke  = "sam.str.invoke"
	spanNameSandbox = "sam.str.sandbox"
	spanNameK8sJob  = "sam.str.k8s_job"

	attrSTRBackend        = "sam.str.backend"
	attrSTRSandboxMode    = "sam.str.sandbox_mode"
	attrSTRSandboxProfile = "sam.str.sandbox_profile"
	attrSTROutcome        = "sam.str.outcome"
	attrToolTimeoutMS     = "sam.tool.timeout_ms"
	attrSTRSpansDropped   = "sam.str.spans_dropped"

	maxToolSpansDropped = math.MaxInt32

	eventPodRunning = "pod_running"
	eventJobDone    = "job_done"

	backendInProcess = "in_process"
	backendBuiltin   = "builtin"
	backendSandbox   = "sandbox"
	backendK8sJob    = "kubernetes_job"

	outcomeOK                = "ok"
	outcomeError             = "error"
	outcomeCanceled          = "canceled"
	outcomeLeftForRedelivery = "left_for_redelivery"
	outcomeHopped            = "hopped"
)

type invokeSpan struct {
	span trace.Span
}

func (w *Worker) invokeBackend(entry *ManifestEntry) string {
	switch {
	case entry.inProcess != nil:
		return backendInProcess
	case entry.IsBuiltin:
		return backendBuiltin
	case w.runner != nil && w.runner.isolated != nil:
		return backendK8sJob
	}
	return backendSandbox
}

func (w *Worker) startInvokeSpan(ctx context.Context, msg *broker.Message, entry *ManifestEntry, params *remotetool.InvokeParams) (context.Context, *invokeSpan) {
	parent := tracing.Extract(ctx, msg.UserProperties)
	sc := trace.SpanContextFromContext(parent)
	if !sc.IsValid() || !sc.IsRemote() {
		return ctx, nil
	}
	backend := w.invokeBackend(entry)
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIToolName, entry.ToolName),
		attribute.String(attrSTRBackend, backend),
	}
	if profile := cmp.Or(params.SandboxProfile, entry.SandboxProfile); profile != "" {
		attrs = append(attrs, attribute.String(attrSTRSandboxProfile, profile))
	}
	if w.runner != nil {
		if backend == backendSandbox {
			attrs = append(attrs, attribute.String(attrSTRSandboxMode, w.runner.cfg.Mode))
		}
		seconds, _ := resolveExecTimeout(w.runner.cfg.DefaultTimeoutSeconds, w.runner.cfg.MaxTimeoutSeconds, entry, params)
		attrs = append(attrs, attribute.Int64(attrToolTimeoutMS, int64(seconds)*1000))
	}
	spanCtx, span := tracing.Tracer().Start(parent, spanNameInvoke+" "+entry.ToolName,
		trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attrs...))
	return spanCtx, &invokeSpan{span: span}
}

func (s *invokeSpan) setOutcome(outcome string) {
	if s == nil {
		return
	}
	s.span.SetAttributes(attribute.String(attrSTROutcome, outcome))
}

func (s *invokeSpan) fail(code remotetool.ErrorCode, message string) {
	if s == nil {
		return
	}
	s.setOutcome(outcomeError)
	tracing.SetError(s.span, string(code), redactSensitive(message))
}

func (s *invokeSpan) end() {
	if s == nil {
		return
	}
	s.span.End()
}

func (r *SandboxRunner) startBackendSpan(ctx context.Context, toolName string) (context.Context, trace.Span) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	attrs := []attribute.KeyValue{attribute.String(tracing.AttrGenAIToolName, toolName)}
	name := spanNameSandbox
	if r.isolated != nil {
		name = spanNameK8sJob
	} else {
		attrs = append(attrs, attribute.String(attrSTRSandboxMode, r.cfg.Mode))
	}
	return tracing.Tracer().Start(ctx, name+" "+toolName,
		trace.WithSpanKind(trace.SpanKindInternal), trace.WithAttributes(attrs...))
}

func endSpan(span trace.Span) {
	if span != nil && span.IsRecording() {
		span.End()
	}
}

func decodeToolSpans(result resultJSON, log *slog.Logger) (spans []spanrelay.Span, dropped int) {
	if len(result.Spans) > 2*spanrelay.MaxBytes {
		log.Warn("tool returned an oversized span list; relaying none", "bytes", len(result.Spans))
		dropped++
	} else if len(result.Spans) > 0 {
		if err := json.Unmarshal(result.Spans, &spans); err != nil {
			log.Warn("tool returned a malformed span list; relaying none", "bytes", len(result.Spans))
			spans = nil
			dropped++
		}
	}
	if len(result.SpansDropped) > 0 {
		var n int
		if err := json.Unmarshal(result.SpansDropped, &n); err != nil {
			log.Warn("tool returned a malformed dropped-span count", "bytes", len(result.SpansDropped))
			dropped++
		} else {
			dropped += min(max(n, 0), maxToolSpansDropped)
		}
	}
	return spans, dropped
}

func relayToolSpans(span trace.Span, notBefore time.Time, result resultJSON, log *slog.Logger) {
	if span == nil || !span.IsRecording() {
		return
	}
	spans, droppedByTool := decodeToolSpans(result, log)
	kept, rejected := spanrelay.Accept(span.SpanContext(), notBefore, spans)
	tracing.ExportRelayed(kept)
	if rejected > 0 {
		log.Warn("rejected relayed tool spans", "rejected", rejected)
	}
	if dropped := droppedByTool + rejected; dropped > 0 {
		span.SetAttributes(attribute.Int(attrSTRSpansDropped, dropped))
	}
}
