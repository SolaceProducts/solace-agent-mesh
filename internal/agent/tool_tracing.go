// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tooltrace"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	errorTypeArtifactSaveFailed = "artifact_save_failed"
	errorTypeTaskError          = "task_error"
	errorTypeTaskFailed         = "task_failed"
)

type toolSpanEnd = tooltrace.End

func toolMetricName(name string, registered bool) string {
	if registered {
		return name
	}
	return tooltrace.UnknownToolName
}

func (a *Agent) toolCategory(name string) string {
	provenance, _ := a.ToolProvenanceFor(name)
	return provenance.Category
}

func startToolSpan(ctx context.Context, name string, registered tool.Tool, category, callID, argsJSON string) (context.Context, toolSpanEnd) {
	return tooltrace.Start(ctx, name, registered, category, callID, func() string { return argsJSON })
}

func (a *Agent) startReplayToolSpan(ctx context.Context, state *TaskExecutionState, pc *PendingToolCall) (context.Context, toolSpanEnd) {
	ctx = tracing.ExtractTraceParent(ctx, state.UserProps.TraceParent, state.UserProps.TraceState)
	ctx = a.withTurnIdentity(ctx, turnInfo{
		taskID:     state.TaskID,
		contextID:  cmp.Or(state.ContextID, state.EffectiveSessionID),
		userID:     state.UserProps.UserID,
		samTraceID: state.UserProps.TraceID,
	})
	return tooltrace.Start(ctx, pc.ToolName, a.registeredTool(pc.ToolName), a.toolCategory(pc.ToolName), pc.ToolCallID, func() string {
		b, err := json.Marshal(pc.OriginalArgs)
		if err != nil {
			return ""
		}
		return string(b)
	})
}

func (a *Agent) registeredTool(name string) tool.Tool {
	if a.tools == nil {
		return nil
	}
	return a.tools.GetTool(name)
}

func endToolSpanOnPanic(end toolSpanEnd) {
	if r := recover(); r != nil {
		end(nil, fmt.Errorf("panic: %v", r))
		panic(r)
	}
}

func wrapPendingDelivery(result *tool.Result, end toolSpanEnd) bool {
	if result == nil || result.OnDelivery == nil {
		return false
	}
	orig := result.OnDelivery
	result.OnDelivery = func(deliver func(*tool.Result)) {
		orig(func(final *tool.Result) {
			end(final, nil)
			deliver(final)
		})
	}
	return true
}

const artifactSaveToolName = "save_artifact"

type artifactSaveInput struct {
	Filename    string `json:"filename"`
	MIMEType    string `json:"mime_type"`
	Description string `json:"description,omitempty"`
}

type artifactSaveOutput struct {
	Status   string `json:"status"`
	Filename string `json:"filename"`
	Version  int    `json:"version"`
	Error    string `json:"error,omitempty"`
}

func startArtifactSaveSpan(ctx context.Context, filename, mimeType, description string) (context.Context, func(*artifactCreationRecord)) {
	attrs := append([]attribute.KeyValue{
		attribute.String(tracing.AttrGenAIOperationName, tracing.OperationExecuteTool),
		attribute.String(tracing.AttrGenAIToolName, artifactSaveToolName),
	}, tooltrace.KindAttributes(tool.KindBuiltin)...)
	attrs = append(attrs, tooltrace.CategoryAttributes(taxonomy.ToolCategoryBuiltin)...)
	ctx, span := tracing.Tracer().Start(ctx, tracing.OperationExecuteTool+" "+artifactSaveToolName, trace.WithAttributes(attrs...))
	if tracing.RecordsContent(span) {
		span.SetAttributes(attribute.String("sam.artifact.filename", filename))
		if b, err := json.Marshal(artifactSaveInput{Filename: filename, MIMEType: mimeType, Description: description}); err == nil {
			span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(string(b))))
		}
	}

	var once sync.Once
	return ctx, func(record *artifactCreationRecord) {
		once.Do(func() { finishArtifactSaveSpan(span, record) })
	}
}

func finishArtifactSaveSpan(span trace.Span, record *artifactCreationRecord) {
	defer span.End()
	if record == nil {
		return
	}
	status := record.resolvedStatus()
	if tracing.RecordsContent(span) {
		out := artifactSaveOutput{Status: status, Filename: record.Filename, Version: record.Version, Error: record.ErrorMsg}
		if b, err := json.Marshal(out); err == nil {
			span.SetAttributes(attribute.String(tracing.AttrOutputValue, tracing.Truncate(string(b))))
		}
	}
	if status != "success" {
		tracing.SetError(span, errorTypeArtifactSaveFailed, record.ErrorMsg)
	}
}
