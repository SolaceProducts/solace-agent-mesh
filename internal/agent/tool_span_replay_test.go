// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth/toolauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func pausedOnLoginThenReplayed(t *testing.T, replay func() (*tool.Result, error)) (caller tracetest.SpanStub, spans []tracetest.SpanStub) {
	t.Helper()
	exp := installTurnTestTracing(t)
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	var attempts atomic.Int32
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, args map[string]any, _ *tool.Context) (*tool.Result, error) {
		if attempts.Add(1) == 1 {
			return toolauth.NewPendingAuthResult("call-login", args, "test-key"), nil
		}
		return replay()
	})
	registerStubAuthHandler(t, agent, "test-key")

	callerCtx, callerSpan := tracing.Tracer().Start(tracing.WithSAMTraceID(t.Context(), idgen.New()), "caller")
	inbound := map[string]string{}
	tracing.Inject(callerCtx, inbound)

	state := newTestTaskState(agent)
	state.TaskID = "task-login-replay"
	state.UserProps.UserID = "u1"
	state.UserProps.TraceParent = inbound[tracing.PropTraceParent]
	ctx, turn := agent.beginTurn(t.Context(), turnInfo{taskID: state.TaskID, samTraceID: idgen.New()})
	state.turn = turn
	pca := defaultPauseCallArgs(agent, state)

	if _, paused := agent.dispatchToolCallsMayPause(ctx, state, singleCall("stubtool", "call-login", `{"q":"x"}`),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger); !paused {
		t.Fatal("expected the first attempt to pause for sign-in")
	}

	if _, err := agent.handleAuthResponse(t.Context(), state.TaskID, authResp(state.TaskID, "call-login", "test-key"), a2a.UserProperties{UserID: "u1"}); err != nil {
		t.Fatalf("handleAuthResponse: %v", err)
	}
	callerSpan.End()

	spans = spansNamed(exp, "execute_tool stubtool")
	for _, s := range exp.GetSpans() {
		if s.Name == "caller" {
			caller = s
		}
	}
	return caller, spans
}

func TestToolRunAfterSignInGetsItsOwnSpanUnderTheStoredTraceparent(t *testing.T) {
	caller, spans := pausedOnLoginThenReplayed(t, func() (*tool.Result, error) {
		return tool.OK("signed-in output"), nil
	})

	if len(spans) != 2 {
		t.Fatalf("got %d execute_tool spans, want the pending first attempt and the replay", len(spans))
	}
	first, replay := spans[0], spans[1]
	if !hasTrueAttr(first, tracing.AttrSAMToolPendingAuth) {
		t.Errorf("the first attempt is not marked %s", tracing.AttrSAMToolPendingAuth)
	}
	if hasTrueAttr(replay, tracing.AttrSAMToolPendingAuth) {
		t.Errorf("the replay is marked %s", tracing.AttrSAMToolPendingAuth)
	}
	if replay.Status.Code == codes.Error {
		t.Errorf("successful replay has error status %q", replay.Status.Description)
	}
	if replay.Parent.SpanID() != caller.SpanContext.SpanID() {
		t.Errorf("replay parent = %s, want the stored caller span %s", replay.Parent.SpanID(), caller.SpanContext.SpanID())
	}
}

func TestToolRunAfterSignInRecordsItsOutputWhenContentCaptureIsOn(t *testing.T) {
	_, spans := pausedOnLoginThenReplayed(t, func() (*tool.Result, error) {
		return tool.OK("signed-in output"), nil
	})

	if len(spans) != 2 {
		t.Fatalf("got %d execute_tool spans, want 2", len(spans))
	}
	if out, _ := turnAttr(spans[1], tracing.AttrOutputValue); out.AsString() != "signed-in output" {
		t.Errorf("replay output = %q, want the tool's output", out.AsString())
	}
	if in, _ := turnAttr(spans[1], tracing.AttrInputValue); in.AsString() != `{"q":"x"}` {
		t.Errorf("replay input = %q, want the stored arguments", in.AsString())
	}
}

func TestToolRunAfterSignInThatFailsEndsItsSpanWithAnError(t *testing.T) {
	_, spans := pausedOnLoginThenReplayed(t, func() (*tool.Result, error) {
		return tool.Error("backend refused"), nil
	})

	if len(spans) != 2 {
		t.Fatalf("got %d execute_tool spans, want 2", len(spans))
	}
	if spans[1].Status.Code != codes.Error || spans[1].Status.Description != "backend refused" {
		t.Errorf("replay status = %v %q, want error \"backend refused\"", spans[1].Status.Code, spans[1].Status.Description)
	}
}

func TestToolRunAfterSignInWithoutATraceparentStaysInTheSAMTraceWithItsMetadata(t *testing.T) {
	exp := installTurnTestTracing(t)
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	var attempts atomic.Int32
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, args map[string]any, _ *tool.Context) (*tool.Result, error) {
		if attempts.Add(1) == 1 {
			return toolauth.NewPendingAuthResult("call-login", args, "test-key"), nil
		}
		return tool.OK("signed-in output"), nil
	})
	registerStubAuthHandler(t, agent, "test-key")
	samTraceID := idgen.New()
	state := newTestTaskState(agent)
	state.TaskID = "task-login-notrace"
	state.ContextID = "ctx-login"
	state.UserProps.UserID = "u1"
	state.UserProps.TraceID = samTraceID
	ctx, turn := agent.beginTurn(t.Context(), turnInfo{taskID: state.TaskID, samTraceID: samTraceID})
	state.turn = turn
	pca := defaultPauseCallArgs(agent, state)
	if _, paused := agent.dispatchToolCallsMayPause(ctx, state, singleCall("stubtool", "call-login", `{"q":"x"}`),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger); !paused {
		t.Fatal("expected the first attempt to pause for sign-in")
	}

	if _, err := agent.handleAuthResponse(t.Context(), state.TaskID, authResp(state.TaskID, "call-login", "test-key"), a2a.UserProperties{UserID: "u1"}); err != nil {
		t.Fatalf("handleAuthResponse: %v", err)
	}

	spans := spansNamed(exp, "execute_tool stubtool")
	if len(spans) != 2 {
		t.Fatalf("got %d execute_tool spans, want 2", len(spans))
	}
	replay := spans[1]
	if got, want := replay.SpanContext.TraceID().String(), strings.ReplaceAll(samTraceID, "-", ""); got != want {
		t.Errorf("replay trace id = %s, want the SAM trace id %s", got, want)
	}
	for key, want := range map[string]string{
		tracing.AttrLSMetaPrefix + "thread_id":    "ctx-login",
		tracing.AttrLSMetaPrefix + "user_id":      "u1",
		tracing.AttrLSMetaPrefix + "agent_name":   "test-agent",
		tracing.AttrLSMetaPrefix + "task_id":      state.TaskID,
		tracing.AttrLSMetaPrefix + "sam_trace_id": samTraceID,
	} {
		if got, ok := turnAttr(replay, key); !ok || got.AsString() != want {
			t.Errorf("replay %s = %q (present=%v), want %q", key, got.AsString(), ok, want)
		}
	}
}

func TestReplayInputIsNotMarshalledWhenContentCaptureIsOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	tracing.SetContentCapture(false, 0)
	agent := newTestAgentWithStubTool(t, "stubtool", func(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
		return tool.OK("ok"), nil
	})
	state := newTestTaskState(agent)
	marshalled := false
	args := map[string]any{"q": marshalProbe{hit: &marshalled}}

	_, _ = agent.dispatchToolSingle(t.Context(), state, &PendingToolCall{ToolCallID: "c", ToolName: "stubtool", OriginalArgs: args})

	if marshalled {
		t.Error("the replay arguments were marshalled with content capture off")
	}
	if got := spansNamed(exp, "execute_tool stubtool"); len(got) != 1 {
		t.Fatalf("got %d replay spans, want 1", len(got))
	}
}

type marshalProbe struct{ hit *bool }

func (p marshalProbe) MarshalJSON() ([]byte, error) {
	*p.hit = true
	return []byte(`"x"`), nil
}

func TestPanickingToolRunAfterSignInEndsItsSpanWithAnErrorAndStillSurfacesThePanic(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", func(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
		panic("replay blew up")
	})
	state := newTestTaskState(agent)

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = agent.dispatchToolSingle(t.Context(), state, &PendingToolCall{ToolCallID: "c", ToolName: "stubtool", OriginalArgs: map[string]any{}})
	}()

	if recovered == nil {
		t.Fatal("the panic was swallowed")
	}
	spans := spansNamed(exp, "execute_tool stubtool")
	if len(spans) != 1 {
		t.Fatalf("got %d replay spans, want the panicking replay's span ended", len(spans))
	}
	if spans[0].Status.Code != codes.Error || !strings.Contains(spans[0].Status.Description, "replay blew up") {
		t.Errorf("status = %v %q, want an error naming the panic", spans[0].Status.Code, spans[0].Status.Description)
	}
}
