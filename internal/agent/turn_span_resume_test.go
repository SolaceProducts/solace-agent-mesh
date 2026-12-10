// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestResumeTaskExecutionStartsAResumedTurnUnderTheStoredTraceparent(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, store := newTestAgent(&llm.ChatResponse{Content: "All done", FinishReason: "stop"})
	agent.runCtx = t.Context()
	if err := store.Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	samTraceID := idgen.New()
	callerCtx, caller := tracing.Tracer().Start(tracing.WithSAMTraceID(t.Context(), samTraceID), "caller")
	inbound := map[string]string{}
	tracing.Inject(callerCtx, inbound)

	state := newTestTaskState(agent)
	state.TaskID = "task-resume-span"
	state.ContextID = "ctx-resume"
	state.EffectiveSessionID = "s-resume"
	state.UserProps.UserID = "u-resume"
	state.UserProps.TraceID = samTraceID
	state.UserProps.TraceParent = inbound[tracing.PropTraceParent]
	state.SpendOrigin = SpendOrigin{WorkflowName: "nightly_report", WorkflowNodeID: "summarize"}
	state.PausedAssistantMsg = assistantMsgWithOneToolCall("call-r1", "peer", `{}`)
	state.SyncResults[0] = tool.OK("peer answered")
	state.Messages = []llm.ChatMessage{{Role: "user", Content: "ask peer"}, state.PausedAssistantMsg}
	agent.pausedTasks.Store(state)

	agent.resumeTaskExecution(state)
	caller.End()

	var turns int
	for _, s := range turnSpansFor(exp, "task-resume-span") {
		turns++
		if s.Parent.SpanID() != caller.SpanContext().SpanID() {
			t.Errorf("resumed turn parent = %s, want the stored caller span %s", s.Parent.SpanID(), caller.SpanContext().SpanID())
		}
		if v, ok := turnAttr(s, tracing.AttrSAMTurnResumed); !ok || !v.AsBool() {
			t.Errorf("%s not set on the resumed turn", tracing.AttrSAMTurnResumed)
		}
		if got, _ := turnAttr(s, tracing.AttrLSMetaPrefix+"thread_id"); got.AsString() != "ctx-resume" {
			t.Errorf("thread_id = %q, want ctx-resume", got.AsString())
		}
		for key, want := range map[string]string{tracing.AttrSAMWorkflowID: "nightly_report", tracing.AttrSAMWorkflowNodeID: "summarize"} {
			if got, _ := turnAttr(s, key); got.AsString() != want {
				t.Errorf("%s = %q on the resumed turn, want %q from the stored spend origin", key, got.AsString(), want)
			}
		}
		if got, _ := turnAttr(s, tracing.AttrOutputValue); got.AsString() != "All done" {
			t.Errorf("output.value = %q, want the resumed answer", got.AsString())
		}
		if s.Status.Code == codes.Error {
			t.Errorf("successful resumed turn has error status %q", s.Status.Description)
		}
	}
	if turns != 1 {
		t.Fatalf("got %d resumed turn spans, want 1", turns)
	}
}

func TestResumeTaskExecutionWithoutAStoredTraceparentStaysInTheSAMTrace(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, store := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	agent.runCtx = t.Context()
	if err := store.Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	samTraceID := idgen.New()
	state := newTestTaskState(agent)
	state.TaskID = "task-resume-noparent"
	state.EffectiveSessionID = "s-resume"
	state.UserProps.UserID = "u-resume"
	state.UserProps.TraceID = samTraceID
	state.PausedAssistantMsg = assistantMsgWithOneToolCall("call-r1", "peer", `{}`)
	state.SyncResults[0] = tool.OK("peer answered")
	state.Messages = []llm.ChatMessage{{Role: "user", Content: "ask peer"}, state.PausedAssistantMsg}
	agent.pausedTasks.Store(state)

	agent.resumeTaskExecution(state)

	spans := exp.GetSpans()
	if len(spans) == 0 {
		t.Fatal("no spans exported")
	}
	if got, want := spans[0].SpanContext.TraceID().String(), strings.ReplaceAll(samTraceID, "-", ""); got != want {
		t.Errorf("trace id = %s, want the SAM trace id %s", got, want)
	}
}

func resumeStateForSpanTest(agent *Agent, taskID string) *TaskExecutionState {
	state := newTestTaskState(agent)
	state.TaskID = taskID
	state.EffectiveSessionID = "s-missing"
	state.UserProps.UserID = "u-resume"
	state.UserProps.TraceID = idgen.New()
	state.PausedAssistantMsg = assistantMsgWithOneToolCall("call-r1", "peer", `{}`)
	state.SyncResults[0] = tool.OK("peer answered")
	state.Messages = []llm.ChatMessage{{Role: "user", Content: "ask peer"}, state.PausedAssistantMsg}
	agent.pausedTasks.Store(state)
	return state
}

func TestResumeThatCannotLoadItsSessionEndsTheTurnWithAnError(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	agent.runCtx = t.Context()
	state := resumeStateForSpanTest(agent, "task-resume-abandoned")

	agent.resumeTaskExecution(state)

	spans := turnSpansFor(exp, "task-resume-abandoned")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if spans[0].Status.Code != codes.Error {
		t.Errorf("abandoned resume has status %v, want error", spans[0].Status.Code)
	}
}

func TestResumeOfATaskCancelledBeforeItRegisteredEndsTheTurnAsCancelled(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	agent.runCtx = t.Context()
	state := resumeStateForSpanTest(agent, "task-resume-cancelled")
	state.Cancelled.Store(true)

	agent.resumeTaskExecution(state)

	spans := turnSpansFor(exp, "task-resume-cancelled")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMTurnCancelled); !ok || !v.AsBool() {
		t.Errorf("%s not set on a turn cancelled before it registered", tracing.AttrSAMTurnCancelled)
	}
}

func TestResumedTurnThreadIDFallsBackToTheSessionID(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, store := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	agent.runCtx = t.Context()
	if err := store.Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	state := resumeStateForSpanTest(agent, "task-resume-nocontext")
	state.EffectiveSessionID = "s-resume"
	state.ContextID = ""

	agent.resumeTaskExecution(state)

	spans := turnSpansFor(exp, "task-resume-nocontext")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if got, _ := turnAttr(spans[0], tracing.AttrLSMetaPrefix+"thread_id"); got.AsString() != "s-resume" {
		t.Errorf("thread_id = %q, want the session id s-resume", got.AsString())
	}
}

func TestAPanickingResumeEndsItsTurnSpanWithAnError(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, store := newTestAgent()
	agent.svc.(*mockServices).llmMap[""] = panicLLM{}
	agent.runCtx = t.Context()
	if err := store.Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	state := resumeStateForSpanTest(agent, "task-resume-panic-span")
	state.EffectiveSessionID = "s-resume"

	agent.resumeTaskExecution(state)

	spans := turnSpansFor(exp, "task-resume-panic-span")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if spans[0].Status.Code != codes.Error || !strings.Contains(spans[0].Status.Description, "panic") {
		t.Errorf("status = %v %q, want an error naming the panic", spans[0].Status.Code, spans[0].Status.Description)
	}
}
