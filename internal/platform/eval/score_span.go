// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	spanNameScorePrefix = "sam.eval.score "
	errorTypeScoreError = "score_errored"
)

func beginScoreSpan(ctx context.Context, in ScoreInputs) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue(nil)
	if in.Spend != nil {
		ctx = tracing.WithSAMTraceID(ctx, in.Spend.TraceID)
		ctx = tracing.WithMetadata(ctx, tracing.Metadata{
			UserID:     in.Spend.UserID,
			TaskID:     in.Spend.TaskID,
			SAMTraceID: in.Spend.TraceID,
		})
		if in.Spend.TaskID != "" {
			attrs = append(attrs, attribute.String(tracing.AttrSAMTaskID, in.Spend.TaskID))
		}
		if in.Spend.TraceID != "" {
			attrs = append(attrs, attribute.String(tracing.AttrSAMTraceID, in.Spend.TraceID))
		}
	}
	return tracing.Tracer().Start(ctx, spanNameScorePrefix+in.Evaluator.Type,
		trace.WithSpanKind(trace.SpanKindInternal), trace.WithAttributes(attrs...))
}

func endScoreSpan(span trace.Span, out ScoreOutput) {
	if out.Errored {
		tracing.SetError(span, errorTypeScoreError, "")
	}
	span.End()
}

func scoreInSpan(ctx context.Context, in ScoreInputs, score func(context.Context) ScoreOutput) ScoreOutput {
	ctx, span := beginScoreSpan(ctx, in)
	out := ScoreOutput{Errored: true}
	defer func() { endScoreSpan(span, out) }()
	out = score(ctx)
	return out
}
