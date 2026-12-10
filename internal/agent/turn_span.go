// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type turnInfo struct {
	taskID     string
	contextID  string
	userID     string
	samTraceID string
	origin     SpendOrigin
	input      func() string
	resumed    bool
	messaging  []attribute.KeyValue
}

type turnSpan struct {
	span trace.Span
	once sync.Once
}

func (a *Agent) withTurnIdentity(ctx context.Context, in turnInfo) context.Context {
	ctx = tracing.WithSAMTraceID(ctx, in.samTraceID)
	return tracing.WithMetadata(ctx, tracing.Metadata{
		ThreadID:   in.contextID,
		UserID:     in.userID,
		AgentName:  agentDisplayName(&a.cfg),
		TaskID:     in.taskID,
		SAMTraceID: in.samTraceID,
	})
}

func (a *Agent) beginTurn(ctx context.Context, in turnInfo) (context.Context, *turnSpan) {
	ctx = a.withTurnIdentity(ctx, in)
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIOperationName, tracing.OperationInvokeAgent),
		attribute.String(tracing.AttrGenAIAgentName, agentDisplayName(&a.cfg)),
		attribute.String(tracing.AttrGenAIAgentID, a2a.CanonicalComponentID(a.cfg.Name)),
		attribute.String(tracing.AttrGenAIAgentVersion, agentCardVersion(&a.cfg)),
		attribute.String(tracing.AttrSAMAgent, a.cfg.Name),
		attribute.String(tracing.AttrSAMTaskID, in.taskID),
	}
	if in.samTraceID != "" {
		attrs = append(attrs, attribute.String(tracing.AttrSAMTraceID, in.samTraceID))
	}
	attrs = append(attrs, workflowAttributes(in.origin)...)
	if in.resumed {
		attrs = append(attrs, attribute.Bool(tracing.AttrSAMTurnResumed, true))
	}
	attrs = append(attrs, in.messaging...)
	ctx, span := tracing.Tracer().Start(ctx, tracing.OperationInvokeAgent+" "+agentDisplayName(&a.cfg), trace.WithAttributes(attrs...))
	if in.input != nil && tracing.RecordsContent(span) {
		if input := in.input(); input != "" {
			span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(input)))
		}
	}
	return ctx, &turnSpan{span: span}
}

func workflowAttributes(origin SpendOrigin) []attribute.KeyValue {
	id := cmp.Or(origin.WorkflowID, origin.WorkflowName)
	if id == "" {
		return nil
	}
	attrs := []attribute.KeyValue{attribute.String(tracing.AttrSAMWorkflowID, id)}
	if origin.WorkflowNodeID != "" {
		attrs = append(attrs, attribute.String(tracing.AttrSAMWorkflowNodeID, origin.WorkflowNodeID))
	}
	return attrs
}

func endTurnSpanOnPanic(turn *turnSpan) {
	if r := recover(); r != nil {
		turn.finish(nil, fmt.Errorf("panic: %v", r), false)
		panic(r)
	}
	turn.end()
}

func (t *turnSpan) pause() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.span.SetAttributes(attribute.Bool(tracing.AttrSAMPaused, true))
		t.span.End()
	})
}

func (t *turnSpan) pauseUnlessCancelled(ctx context.Context) {
	if ctx.Err() != nil {
		t.finish(nil, nil, true)
		return
	}
	t.pause()
}

func (t *turnSpan) handOff() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.span.SetAttributes(attribute.Bool(tracing.AttrSAMTurnHandedOff, true))
		t.span.End()
	})
}

func (t *turnSpan) markDroppedRedelivery() {
	if t == nil {
		return
	}
	t.span.SetAttributes(attribute.Bool(tracing.AttrSAMTurnDroppedRedelivery, true))
}

func (t *turnSpan) markCancelled() {
	if t == nil {
		return
	}
	t.span.SetAttributes(attribute.Bool(tracing.AttrSAMTurnCancelled, true))
}

func (t *turnSpan) end() {
	if t == nil {
		return
	}
	t.once.Do(func() { t.span.End() })
}

func (t *turnSpan) finish(resp *a2a.Response, err error, cancelled bool) {
	if t == nil {
		return
	}
	t.once.Do(func() {
		switch {
		case cancelled:
			t.span.SetAttributes(attribute.Bool(tracing.AttrSAMTurnCancelled, true))
		case err != nil:
			tracing.RecordError(t.span, err)
			tracing.SetError(t.span, errorTypeTaskError, err.Error())
		case resp != nil && resp.Error != nil:
			tracing.SetError(t.span, tracing.ErrorTypeFromCode(resp.Error.Code, errorTypeTaskError), resp.Error.Message)
		case turnTaskFailed(resp):
			tracing.SetError(t.span, errorTypeTaskFailed, "task failed")
		}
		if tracing.RecordsContent(t.span) {
			if out := turnResponseText(resp); out != "" {
				t.span.SetAttributes(attribute.String(tracing.AttrOutputValue, tracing.Truncate(out)))
			}
		}
		t.span.End()
	})
}

func turnTask(resp *a2a.Response) (a2a.Task, bool) {
	if resp == nil {
		return a2a.Task{}, false
	}
	switch r := resp.Result.(type) {
	case a2a.Task:
		return r, true
	case *a2a.Task:
		if r != nil {
			return *r, true
		}
	}
	return a2a.Task{}, false
}

func turnTaskFailed(resp *a2a.Response) bool {
	task, ok := turnTask(resp)
	return ok && task.Status.State == a2a.TaskStateFailed
}

func turnResponseText(resp *a2a.Response) string {
	task, ok := turnTask(resp)
	if !ok || task.Status.Message == nil {
		return ""
	}
	return extractText(*task.Status.Message)
}
