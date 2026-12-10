// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

type InstrumentedEvaluator struct {
	inner         decision.Evaluator
	model         string
	componentName string
	metrics       runtime.Metrics
}

func NewInstrumentedEvaluator(inner decision.Evaluator, model, componentName string, metrics ...runtime.Metrics) *InstrumentedEvaluator {
	e := &InstrumentedEvaluator{inner: inner, model: model, componentName: componentName}
	if len(metrics) > 0 {
		e.metrics = metrics[0]
	}
	return e
}

func (e *InstrumentedEvaluator) mp() runtime.Metrics {
	if e.metrics != nil {
		return e.metrics
	}
	return runtime.MetricProvider()
}

func (e *InstrumentedEvaluator) Evaluate(ctx context.Context, req decision.Request) (res decision.Result, err error) {
	model := cmp.Or(req.Model, e.model)
	defer NewGenAIMonitor(e.mp(), model).Stop(&err)

	ctx, span := startDecisionSpan(ctx, req, model)
	defer func() {
		if r := recover(); r != nil {
			endDecisionSpan(span, res, fmt.Errorf("decision evaluator panicked: %v", r))
			panic(r)
		}
		endDecisionSpan(span, res, err)
	}()

	res, err = e.inner.Evaluate(ctx, req)
	e.recordTokenUsage(model, res.Usage)
	return res, err
}

func startDecisionSpan(ctx context.Context, req decision.Request, model string) (context.Context, trace.Span) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	ctx, span := tracing.Tracer().Start(ctx, tracing.OperationChat+" "+model,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(tracing.AttrGenAIOperationName, tracing.OperationChat),
			attribute.String(tracing.AttrGenAIRequestModel, model),
		))
	if tracing.RecordsContent(span) {
		span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(decisionPrompt(req))))
	}
	return ctx, span
}

func endDecisionSpan(span trace.Span, res decision.Result, err error) {
	if span == nil {
		return
	}
	span.SetAttributes(
		attribute.Int("gen_ai.usage.input_tokens", res.Usage.InputTokens),
		attribute.Int("gen_ai.usage.output_tokens", res.Usage.OutputTokens),
		attribute.Int("gen_ai.usage.total_tokens", res.Usage.InputTokens+res.Usage.OutputTokens),
	)
	if tracing.RecordsContent(span) && len(res.Answers) > 0 {
		span.SetAttributes(attribute.String(tracing.AttrOutputValue, tracing.Truncate(decisionAnswers(res))))
	}
	if err != nil {
		tracing.RecordError(span, err)
		tracing.SetError(span, decisionErrorType(err), err.Error())
	}
	span.End()
}

func decisionErrorType(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return classifyError(err)
}

func decisionPrompt(req decision.Request) string {
	parts := make([]string, 0, len(req.Questions))
	for _, q := range req.Questions {
		parts = append(parts, q.Instructions)
	}
	return strings.Join(parts, "\n")
}

func decisionAnswers(res decision.Result) string {
	out := make(map[string]map[string]any, len(res.Answers))
	for key, a := range res.Answers {
		out[key] = a.Output()
	}
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(b)
}

func (e *InstrumentedEvaluator) recordTokenUsage(model string, usage decision.Usage) {
	recordTokenBuckets(e.mp(), model, e.componentName, "",
		[]tokenBucket{{tokenTypeInput, usage.InputTokens}, {tokenTypeOutput, usage.OutputTokens}})
}
