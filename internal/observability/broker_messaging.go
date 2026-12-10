// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type messagingSystemReporter interface {
	MessagingSystem() string
}

func MessagingSystemOf(b broker.Broker) string {
	switch v := b.(type) {
	case messagingSystemReporter:
		return v.MessagingSystem()
	case *broker.SolaceBroker:
		return tracing.MessagingSystemSolace
	default:
		return tracing.MessagingSystemDevBroker
	}
}

func ProcessAttributes(b broker.Broker, topic string) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrMessagingSystem, MessagingSystemOf(b)),
		attribute.String(tracing.AttrMessagingOperationType, tracing.MessagingOperationTypeProcess),
		attribute.String(tracing.AttrMessagingOperationName, tracing.MessagingOperationProcess),
	}
	tmpl, known := a2a.MatchTopicTemplate(topic)
	if !known {
		return attrs
	}
	attrs = append(attrs, attribute.String(tracing.AttrMessagingDestinationTemplate, tmpl.Template))
	if !tmpl.CarriesUserData {
		attrs = append(attrs, attribute.String(tracing.AttrMessagingDestinationName, topic))
	}
	return attrs
}

type publishSpan struct {
	span trace.Span
}

func (p *publishSpan) end(err error) {
	if p == nil {
		return
	}
	if err != nil {
		tracing.SetError(p.span, classifyRemoteError(err), err.Error())
		tracing.RecordError(p.span, err)
	}
	p.span.End()
}

func recordsDestinationName(tmpl a2a.TopicTemplate, known bool, span trace.Span) bool {
	switch {
	case !known:
		return tracing.RecordsContent(span)
	case tmpl.CarriesUserData:
		return tracing.RecordsRawUserID(span)
	default:
		return true
	}
}

func (b *InstrumentedBroker) startPublish(ctx context.Context, topic string, msg *broker.Message, guaranteed bool) (context.Context, *publishSpan) {
	if msg == nil || !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	tmpl, known := a2a.MatchTopicTemplate(topic)
	if known && tmpl.StatusUpdate {
		injectTraceContext(ctx, msg)
		return ctx, nil
	}
	name := tracing.MessagingOperationPublish
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrMessagingSystem, b.system),
		attribute.String(tracing.AttrMessagingOperationType, tracing.MessagingOperationTypeSend),
		attribute.String(tracing.AttrMessagingOperationName, tracing.MessagingOperationPublish),
		attribute.Int(tracing.AttrMessagingMessageBodySize, len(msg.Payload)),
		attribute.Bool(tracing.AttrSAMMessagingGuaranteed, guaranteed),
	}
	if known {
		name += " " + tmpl.Template
		attrs = append(attrs, attribute.String(tracing.AttrMessagingDestinationTemplate, tmpl.Template))
	}
	ctx, span := tracing.Tracer().Start(ctx, name, trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(attrs...))
	if recordsDestinationName(tmpl, known, span) {
		span.SetAttributes(attribute.String(tracing.AttrMessagingDestinationName, topic))
	}
	injectTraceContext(ctx, msg)
	return ctx, &publishSpan{span: span}
}
