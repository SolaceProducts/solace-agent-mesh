// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tooltrace

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth/toolauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	errorTypeValidation = "validation_error"
	ErrorTypeTool       = "tool_error"

	UnknownToolName = "unknown_tool"

	genAIToolTypeFunction  = "function"
	genAIToolTypeExtension = "extension"
)

type End func(result *tool.Result, dispatchErr error)

func (end End) Finish(result *tool.Result, dispatchErr error) {
	if end != nil {
		end(result, dispatchErr)
	}
}

var genAIToolTypes = map[tool.Kind]string{
	tool.KindBuiltin:   genAIToolTypeFunction,
	tool.KindFunction:  genAIToolTypeFunction,
	tool.KindMCP:       genAIToolTypeExtension,
	tool.KindOpenAPI:   genAIToolTypeExtension,
	tool.KindPeerAgent: genAIToolTypeExtension,
	tool.KindWorkflow:  genAIToolTypeExtension,
}

func SpanName(name string, registered bool) string {
	if registered || tracing.CaptureContent() {
		return name
	}
	return UnknownToolName
}

func KindAttributes(kind tool.Kind) []attribute.KeyValue {
	toolType, ok := genAIToolTypes[kind]
	if !ok {
		return nil
	}
	return []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIToolType, toolType),
		attribute.String(tracing.AttrSAMToolKind, string(kind)),
	}
}

func CategoryAttributes(category string) []attribute.KeyValue {
	if category == "" {
		return nil
	}
	return []attribute.KeyValue{attribute.String(tracing.AttrSAMToolCategory, category)}
}

func Start(ctx context.Context, name string, registered tool.Tool, category, callID string, args func() string) (context.Context, End) {
	name = SpanName(name, registered != nil)
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIOperationName, tracing.OperationExecuteTool),
		attribute.String(tracing.AttrGenAIToolName, name),
		attribute.String(tracing.AttrGenAIToolCallID, callID),
	}
	if registered != nil {
		attrs = append(attrs, KindAttributes(tool.KindOf(registered))...)
		attrs = append(attrs, CategoryAttributes(category)...)
	}
	ctx, span := tracing.Tracer().Start(ctx, tracing.OperationExecuteTool+" "+name, trace.WithAttributes(attrs...))
	if tracing.RecordsContent(span) {
		span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(args())))
	}

	var once sync.Once
	return ctx, func(result *tool.Result, dispatchErr error) {
		once.Do(func() { finish(span, result, dispatchErr) })
	}
}

func finish(span trace.Span, result *tool.Result, dispatchErr error) {
	if tracing.RecordsContent(span) && result != nil {
		span.SetAttributes(attribute.String(tracing.AttrOutputValue, outputValue(result)))
	}
	switch {
	case dispatchErr != nil:
		tracing.RecordError(span, dispatchErr)
		tracing.SetError(span, tool.ClassifyDispatchError(dispatchErr), dispatchErr.Error())
	case result != nil && (result.Status == tool.StatusError || result.Status == tool.StatusFailed):
		tracing.SetError(span, ErrorType(result, tracing.RecordsContent(span)), ResultMessage(result))
	case toolauth.IsPendingAuthResult(result):
		span.SetAttributes(attribute.Bool(tracing.AttrSAMToolPendingAuth, true))
	}
	span.End()
}

func ErrorType(result *tool.Result, recordsContent bool) string {
	code := result.ErrorCode
	if code == "" && result.FailedDetail != nil {
		code = result.FailedDetail.Code
	}
	switch {
	case tool.IsKnownErrorCode(code), recordsContent && tracing.ValidErrorType(code):
		return code
	case result.ValidationError != "":
		return errorTypeValidation
	}
	return ErrorTypeTool
}

func ResultMessage(result *tool.Result) string {
	if result == nil {
		return ""
	}
	if result.Message != "" {
		return result.Message
	}
	if result.Data != nil {
		return fmt.Sprintf("%v", result.Data)
	}
	return ""
}

func outputValue(result *tool.Result) string {
	data := tool.PublishedResultData(result)
	if s, ok := data.(string); ok {
		return tracing.Truncate(s)
	}
	b, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	return tracing.Truncate(string(b))
}
