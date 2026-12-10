// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	spanNameAIAssistant        = "sam.platform.ai_assistant"
	errorTypeBudgetExhausted   = "budget_exhausted"
	errorTypeExternalService   = "external_service"
	errorTypeAssistantInternal = "internal"
)

var errAssistantPanicked = errors.New("ai assistant panicked")

func beginAIAssistantSpan(ctx context.Context, userID string) (context.Context, trace.Span) {
	ctx = tracing.WithMetadata(ctx, tracing.Metadata{UserID: userID})
	return tracing.Tracer().Start(ctx, spanNameAIAssistant, trace.WithSpanKind(trace.SpanKindInternal))
}

func endAIAssistantSpan(span trace.Span, err error) {
	if err != nil {
		tracing.SetError(span, aiAssistantErrorType(err), err.Error())
		tracing.RecordError(span, err)
	}
	span.End()
}

func aiAssistantErrorType(err error) string {
	if errors.Is(err, budget.ErrExhausted) {
		return errorTypeBudgetExhausted
	}
	if _, ok := errors.AsType[*ExternalServiceError](err); ok {
		return errorTypeExternalService
	}
	return errorTypeAssistantInternal
}
