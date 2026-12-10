// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func pendingPeerStub(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
	return tool.Pending("waiting for peer", tool.WithData(map[string]any{"sub_task_id": "sub-1"})), nil
}

func processWithUser(t *testing.T, agent *Agent, taskID, prompt string) {
	t.Helper()
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", ClientID: "user-1", TraceID: idgen.New()})
	req, payload := turnRequest(t, taskID, prompt)
	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props}, req)
}

func requireOneTurnSpan(t *testing.T, exp *tracetest.InMemoryExporter, taskID string) tracetest.SpanStub {
	t.Helper()
	spans := turnSpansFor(exp, taskID)
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans for %s, want 1: %v", len(spans), taskID, exp.GetSpans().Snapshots())
	}
	return spans[0]
}

func hasTrueAttr(s tracetest.SpanStub, key string) bool {
	v, ok := turnAttr(s, key)
	return ok && v.AsBool()
}

func spansNamed(exp *tracetest.InMemoryExporter, name string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func TestProcessMessageMarksATurnThatPausesForAPendingToolAsPaused(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", pendingPeerStub)
	agent.svc.(*mockServices).llmMap[""] = newMockLLM(singleToolCallResponse("call-pp1", "stubtool"))

	processWithUser(t, agent, "task-wired-pause", "delegate this")

	turn := requireOneTurnSpan(t, exp, "task-wired-pause")
	if !hasTrueAttr(turn, tracing.AttrSAMPaused) {
		t.Errorf("%s not set on a turn that paused for a pending tool", tracing.AttrSAMPaused)
	}
}

func TestResumedTurnThatPausesAgainIsMarkedPaused(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", pendingPeerStub)
	agent.svc.(*mockServices).llmMap[""] = newMockLLM(singleToolCallResponse("call-r2", "stubtool"))
	agent.runCtx = t.Context()
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	state := resumeStateForSpanTest(agent, "task-resume-repause")
	state.EffectiveSessionID = "s-resume"

	agent.resumeTaskExecution(state)

	turn := requireOneTurnSpan(t, exp, "task-resume-repause")
	if !hasTrueAttr(turn, tracing.AttrSAMPaused) {
		t.Errorf("%s not set on a resumed turn that paused again", tracing.AttrSAMPaused)
	}
	if !hasTrueAttr(turn, tracing.AttrSAMTurnResumed) {
		t.Errorf("%s not set on the resumed turn", tracing.AttrSAMTurnResumed)
	}
}

func personRequestingResumeState(agent *Agent, taskID string) *TaskExecutionState {
	state := resumeStateForSpanTest(agent, taskID)
	state.EffectiveSessionID = "s-resume"
	state.SyncResults[0] = &tool.Result{
		Status:  tool.StatusPending,
		Message: "waiting for approval",
		Data:    map[string]any{"pending_kind": "hil_approval", "hil_request_id": "req-" + taskID},
	}
	return state
}

func seedResumeSession(t *testing.T, agent *Agent) {
	t.Helper()
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: agent.cfg.Name, UserID: "u-resume", SessionID: "s-resume", ContextID: "s-resume",
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func TestResumedTurnThatPausesAgainForAPersonsRequestIsMarkedPaused(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	agent.runCtx = t.Context()
	seedResumeSession(t, agent)
	state := personRequestingResumeState(agent, "task-resume-person")

	agent.resumeTaskExecution(state)

	turn := requireOneTurnSpan(t, exp, "task-resume-person")
	if !hasTrueAttr(turn, tracing.AttrSAMPaused) {
		t.Errorf("%s not set on a resumed turn that paused for a person's answer", tracing.AttrSAMPaused)
	}
}

func TestResumedTurnCancelledAtAPersonsRequestIsMarkedCancelled(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	runCtx, cancelRun := context.WithCancel(t.Context())
	agent.runCtx = runCtx
	cancelRun()
	seedResumeSession(t, agent)
	state := personRequestingResumeState(agent, "task-resume-person-cancel")

	agent.resumeTaskExecution(state)

	turn := requireOneTurnSpan(t, exp, "task-resume-person-cancel")
	if !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("%s not set on a resumed turn cancelled while it waited for a person", tracing.AttrSAMTurnCancelled)
	}
	if hasTrueAttr(turn, tracing.AttrSAMPaused) {
		t.Errorf("a cancelled turn is labelled %s", tracing.AttrSAMPaused)
	}
}

func TestPendingToolSpanEndsAtDeliveryNotAtDispatch(t *testing.T) {
	exp := installTurnTestTracing(t)
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	var deliver func(*tool.Result)
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		pending := tool.Pending("waiting for peer", tool.WithData(map[string]any{"sub_task_id": "sub-1"}))
		pending.OnDelivery = func(d func(*tool.Result)) { deliver = d }
		return pending, nil
	})
	ctx, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t-deferred", samTraceID: idgen.New()})
	state := newTestTaskState(agent)
	state.turn = turn
	pca := defaultPauseCallArgs(agent, state)

	if _, paused := agent.dispatchToolCallsMayPause(ctx, state, singleCall("stubtool", "call-d1", "{}"),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger); !paused {
		t.Fatal("expected the dispatch to report a pause")
	}
	if deliver == nil {
		t.Fatal("the pending tool's OnDelivery was never wired")
	}
	if got := spansNamed(exp, "execute_tool stubtool"); len(got) != 0 {
		t.Fatalf("the tool span ended at dispatch, %d exported before the result was delivered", len(got))
	}

	deliver(tool.OK("delivered output"))

	got := spansNamed(exp, "execute_tool stubtool")
	if len(got) != 1 {
		t.Fatalf("got %d tool spans after delivery, want 1", len(got))
	}
	if out, _ := turnAttr(got[0], tracing.AttrOutputValue); out.AsString() != "delivered output" {
		t.Errorf("tool span output = %q, want the delivered result", out.AsString())
	}
}

const (
	canaryPrompt   = "CANARY-PROMPT-7f3a91"
	canaryToolArgs = "CANARY-ARGS-2b8e44"
	canaryToolOut  = "CANARY-TOOLOUT-5d10c7"
	canaryDesc     = "CANARY-ARTIFACT-9e6a02"
	canaryAnswer   = "CANARY-ANSWER-c41b88"
)

func driveContentCanaryTurn(t *testing.T, taskID string, captureContent bool) *tracetest.InMemoryExporter {
	t.Helper()
	exp := installTurnTestTracing(t)
	tracing.SetContentCapture(captureContent, 0)
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		return tool.OK(canaryToolOut), nil
	})
	agent.svc.(*mockServices).llmMap[""] = newMockLLM(
		&llm.ChatResponse{
			FinishReason: "tool_calls",
			ToolCalls:    []llm.ToolCall{{ID: "call-canary", Name: "stubtool", Arguments: `{"q":"` + canaryToolArgs + `"}`}},
		},
		&llm.ChatResponse{
			FinishReason: "stop",
			Content: "«««save_artifact: filename=\"notes.md\" mime_type=\"text/markdown\" description=\"" + canaryDesc + "\"\nbody\n»»»\n" +
				canaryAnswer,
		},
	)
	processWithUser(t, agent, taskID, canaryPrompt)
	return exp
}

func spanLeaks(s tracetest.SpanStub, marker string) []string {
	var where []string
	if strings.Contains(s.Name, marker) {
		where = append(where, "name")
	}
	for _, kv := range s.Attributes {
		if strings.Contains(kv.Value.String(), marker) {
			where = append(where, "attribute "+string(kv.Key))
		}
	}
	if strings.Contains(s.Status.Description, marker) {
		where = append(where, "status description")
	}
	for _, ev := range s.Events {
		if strings.Contains(ev.Name, marker) {
			where = append(where, "event name "+ev.Name)
		}
		for _, kv := range ev.Attributes {
			if strings.Contains(kv.Value.String(), marker) {
				where = append(where, "event "+ev.Name+" attribute "+string(kv.Key))
			}
		}
	}
	return where
}

func TestTurnWithContentCaptureOffExportsNoPromptToolOrAnswerText(t *testing.T) {
	exp := driveContentCanaryTurn(t, "task-canary-off", false)

	spans := exp.GetSpans()
	if len(spansNamed(exp, "execute_tool stubtool")) != 1 || len(spansNamed(exp, "execute_tool save_artifact")) != 1 {
		t.Fatalf("the canary turn must reach the tool and artifact spans, got %v", spans.Snapshots())
	}
	for _, marker := range []string{canaryPrompt, canaryToolArgs, canaryToolOut, canaryDesc, canaryAnswer} {
		for _, s := range spans {
			if where := spanLeaks(s, marker); len(where) > 0 {
				t.Errorf("%q leaked into span %q at %v with content capture off", marker, s.Name, where)
			}
		}
	}
}

func TestTurnWithContentCaptureOnExportsPromptToolAndAnswerText(t *testing.T) {
	exp := driveContentCanaryTurn(t, "task-canary-on", true)

	cases := []struct {
		span, marker string
	}{
		{"invoke_agent test-agent", canaryPrompt},
		{"invoke_agent test-agent", canaryAnswer},
		{"execute_tool stubtool", canaryToolArgs},
		{"execute_tool stubtool", canaryToolOut},
		{"execute_tool save_artifact", canaryDesc},
	}
	for _, tc := range cases {
		spans := spansNamed(exp, tc.span)
		if len(spans) != 1 {
			t.Fatalf("got %d %q spans, want 1", len(spans), tc.span)
		}
		if len(spanLeaks(spans[0], tc.marker)) == 0 {
			t.Errorf("%q is missing from span %q with content capture on", tc.marker, tc.span)
		}
	}
}

func TestProcessMessageEndsATurnWhoseToolFailedWithAnErrorStatus(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		return tool.Failed("process crashed", &tool.ToolFailedDetail{Code: "TOOL_EXIT_NONZERO", Message: "exited with code 2"}), nil
	})
	agent.svc.(*mockServices).llmMap[""] = newMockLLM(
		singleToolCallResponse("call-fail", "stubtool"),
		&llm.ChatResponse{Content: "The tool crashed.", FinishReason: "stop"},
	)

	processWithUser(t, agent, "task-tool-failed", "run it")

	turn := requireOneTurnSpan(t, exp, "task-tool-failed")
	if turn.Status.Code != codes.Error || turn.Status.Description != "task failed" {
		t.Errorf("turn status = %v %q, want error \"task failed\"", turn.Status.Code, turn.Status.Description)
	}
}

func TestRedeliveryDroppedAtTheContinuationDecisionMarksItsTurnSpan(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, store := newContinuingAgent(t, &llm.ChatResponse{Content: "x", FinishReason: "stop"})
	seedTaskRows(t, agent, store,
		session.Message{Role: "user", Content: "make me a report"},
		session.Message{Role: "assistant", Content: cancellationMarkerContent},
	)
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", ClientID: "user-1", TraceID: idgen.New()})
	req, payload := turnRequest(t, continuedTaskID, "make me a report")

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props, Redelivered: true}, req)

	turn := requireOneTurnSpan(t, exp, continuedTaskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnDroppedRedelivery) {
		t.Errorf("%s not set on a turn whose redelivery was dropped", tracing.AttrSAMTurnDroppedRedelivery)
	}
	if _, ok := turnAttr(turn, tracing.AttrOutputValue); ok {
		t.Errorf("a dropped redelivery recorded an output")
	}
}

func TestAnAnsweredTurnIsNotMarkedAsADroppedRedelivery(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})

	processWithUser(t, agent, "task-not-dropped", "hi")

	turn := requireOneTurnSpan(t, exp, "task-not-dropped")
	if hasTrueAttr(turn, tracing.AttrSAMTurnDroppedRedelivery) {
		t.Errorf("a normal turn is marked %s", tracing.AttrSAMTurnDroppedRedelivery)
	}
}

func resumedTaskCutMidTurn(t *testing.T, exiting bool) (*tracetest.InMemoryExporter, string) {
	t.Helper()
	exp := installTurnTestTracing(t)
	store := session.NewMemoryStore()
	agent, model, _ := replicaOf(t, store, "cut")
	taskID, subTaskID := idgen.New(), idgen.New()
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	if err := agent.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save: %v", err)
	}
	state.SyncResults[0] = tool.OK("the peer answered")
	state.PendingCalls = map[string]*PendingToolCall{}
	state.TotalPending = 0
	agent.pausedTasks.Store(state)
	running, cutRun := context.WithCancel(t.Context())
	agent.runCtx = running
	model.preCallHook = func(int) {
		agent.exitingProcess.Store(exiting)
		cutRun()
	}

	agent.resumeTaskExecution(state)

	if len(model.getCalls()) == 0 {
		t.Fatal("the turn never reached the model, so the cut was not mid-turn")
	}
	return exp, taskID
}

func TestResumedTurnCutMidTurnByProcessExitIsMarkedHandedOffNotCancelled(t *testing.T) {
	exp, taskID := resumedTaskCutMidTurn(t, true)

	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("%s not set on a turn handed to another replica at process exit", tracing.AttrSAMTurnHandedOff)
	}
	if hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("a handoff at process exit is labelled %s", tracing.AttrSAMTurnCancelled)
	}
}

func TestResumedTurnCutMidTurnWithoutAProcessExitIsMarkedCancelled(t *testing.T) {
	exp, taskID := resumedTaskCutMidTurn(t, false)

	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("%s not set on a turn cut off by a cancel", tracing.AttrSAMTurnCancelled)
	}
	if hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("a cancel is labelled %s", tracing.AttrSAMTurnHandedOff)
	}
}

func TestResumedTurnStoppedByProcessExitBeforeItRanIsMarkedHandedOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	store := session.NewMemoryStore()
	agent, _, _ := replicaOf(t, store, "exiting")
	taskID, subTaskID := idgen.New(), idgen.New()
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	if err := agent.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save: %v", err)
	}
	state.SyncResults[0] = tool.OK("the peer answered")
	state.PendingCalls = map[string]*PendingToolCall{}
	state.TotalPending = 0
	agent.pausedTasks.Store(state)
	agent.exitingProcess.Store(true)
	stopped, cancelRun := context.WithCancel(t.Context())
	agent.runCtx = stopped
	cancelRun()

	agent.resumeTaskExecution(state)

	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) || hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("handed_off=%v cancelled=%v, want a handoff and no cancel", hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff), hasTrueAttr(turn, tracing.AttrSAMTurnCancelled))
	}
}

func TestFirstTurnCutByProcessExitIsMarkedHandedOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, model, _ := newTestAgent(&llm.ChatResponse{Content: "never sent", FinishReason: "stop"})
	runCtx, cutRun := context.WithCancel(t.Context())
	model.preCallHook = func(int) {
		agent.exitingProcess.Store(true)
		cutRun()
	}
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", ClientID: "user-1", TraceID: idgen.New()})
	req, payload := turnRequest(t, "task-first-exit", "hello")

	agent.processMessage(runCtx, &broker.Message{Payload: payload, UserProperties: props}, req)

	turn := requireOneTurnSpan(t, exp, "task-first-exit")
	if !hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("%s not set on a first turn cut by process exit", tracing.AttrSAMTurnHandedOff)
	}
	if hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("a first turn cut by process exit is labelled %s", tracing.AttrSAMTurnCancelled)
	}
}

func TestResumedTurnStoppedBeforeItRanWithoutAProcessExitIsMarkedCancelledNotHandedOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	store := session.NewMemoryStore()
	agent, _, _ := replicaOf(t, store, "stopping")
	taskID, subTaskID := idgen.New(), idgen.New()
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	if err := agent.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save: %v", err)
	}
	state.SyncResults[0] = tool.OK("the peer answered")
	state.PendingCalls = map[string]*PendingToolCall{}
	state.TotalPending = 0
	agent.pausedTasks.Store(state)
	stopped, cancelRun := context.WithCancel(t.Context())
	agent.runCtx = stopped
	cancelRun()

	agent.resumeTaskExecution(state)

	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("cancelled=%v handed_off=%v, want a cancel and no handoff when no process is exiting",
			hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff))
	}
}

func TestFirstTurnCancelledByTheUserWhileTheProcessExitsIsMarkedCancelledNotHandedOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, model, _ := newTestAgent(&llm.ChatResponse{Content: "never sent", FinishReason: "stop"})
	runCtx, cutRun := context.WithCancel(t.Context())
	const taskID = "task-first-cancel-exit"
	model.preCallHook = func(int) {
		agent.activeTasksMu.Lock()
		entry := agent.activeTasks[taskID]
		agent.activeTasksMu.Unlock()
		entry.cancel()
		agent.exitingProcess.Store(true)
		cutRun()
	}
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", ClientID: "user-1", TraceID: idgen.New()})
	req, payload := turnRequest(t, taskID, "hello")

	agent.processMessage(runCtx, &broker.Message{Payload: payload, UserProperties: props}, req)

	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("cancelled=%v handed_off=%v, want a user cancel to stay a cancel",
			hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff))
	}
}
