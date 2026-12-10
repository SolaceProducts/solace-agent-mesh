// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func installTurnTestTracing(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(exp), true)),
	)
	counting := tracingtest.CountEnds(tp)
	t.Cleanup(tracing.Install(counting))
	tracing.SetContentCapture(true, 0)
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		_ = tp.Shutdown(context.Background())
		if n := counting.SpansEndedMoreThanOnce(); n != 0 {
			t.Errorf("%d spans were ended more than once", n)
		}
	})
	return exp
}

func turnSpansFor(exp *tracetest.InMemoryExporter, taskID string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if !strings.HasPrefix(s.Name, "invoke_agent ") {
			continue
		}
		if v, ok := turnAttr(s, tracing.AttrSAMTaskID); ok && v.AsString() == taskID {
			out = append(out, s)
		}
	}
	return out
}

func turnAttr(s tracetest.SpanStub, key string) (attribute.Value, bool) {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func turnRequest(t *testing.T, taskID, text string) (*a2a.Request, []byte) {
	t.Helper()
	payload, err := json.Marshal(a2a.NewRequest(taskID, "message/send", map[string]any{"message": newUserMessage(text)}))
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	return &req, payload
}

func TestProcessMessageStartsATurnSpanUnderTheInboundTraceparent(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "Hello back", FinishReason: "stop"})

	samTraceID := idgen.New()
	callerCtx, caller := tracing.Tracer().Start(tracing.WithSAMTraceID(t.Context(), samTraceID), "caller")
	inbound := map[string]string{}
	tracing.Inject(callerCtx, inbound)

	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", TraceID: samTraceID})
	props[tracing.PropTraceParent] = inbound[tracing.PropTraceParent]
	req, payload := turnRequest(t, "task-turn-1", "Hi there")

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props}, req)
	caller.End()

	var turn tracetest.SpanStub
	var found int
	for _, s := range exp.GetSpans() {
		if s.Name == "invoke_agent test-agent" {
			turn, found = s, found+1
		}
	}
	if found != 1 {
		t.Fatalf("got %d agent turn spans, want 1: %v", found, exp.GetSpans().Snapshots())
	}
	if turn.Parent.SpanID() != caller.SpanContext().SpanID() || turn.SpanContext.TraceID() != caller.SpanContext().TraceID() {
		t.Errorf("turn parent = %s/%s, want the caller span %s/%s",
			turn.SpanContext.TraceID(), turn.Parent.SpanID(), caller.SpanContext().TraceID(), caller.SpanContext().SpanID())
	}
	want := map[string]string{
		tracing.AttrLSSpanKind:                    tracing.KindChain,
		tracing.AttrLSMetaPrefix + "thread_id":    "ctx-1",
		tracing.AttrLSMetaPrefix + "user_id":      "user-1",
		tracing.AttrLSMetaPrefix + "agent_name":   "test-agent",
		tracing.AttrLSMetaPrefix + "sam_trace_id": samTraceID,
		tracing.AttrInputValue:                    "Hi there",
		tracing.AttrOutputValue:                   "Hello back",
		tracing.AttrGenAIOperationName:            "invoke_agent",
		tracing.AttrGenAIAgentName:                "test-agent",
		tracing.AttrGenAIAgentID:                  "test-agent",
		tracing.AttrGenAIAgentVersion:             "1.0.0",
		tracing.AttrGenAIConversationID:           "ctx-1",
	}
	for key, val := range want {
		got, ok := turnAttr(turn, key)
		if !ok || got.AsString() != val {
			t.Errorf("attribute %s = %q (present=%v), want %q", key, got.AsString(), ok, val)
		}
	}
	if _, ok := turnAttr(turn, tracing.AttrSAMTurnResumed); ok {
		t.Errorf("first turn must not carry %s", tracing.AttrSAMTurnResumed)
	}
	if turn.Status.Code == codes.Error {
		t.Errorf("successful turn has error status %q", turn.Status.Description)
	}
}

func TestProcessMessageWithoutATraceparentStillLandsInTheSAMTrace(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "ok", FinishReason: "stop"})
	samTraceID := idgen.New()
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", TraceID: samTraceID})
	req, payload := turnRequest(t, "task-turn-2", "Hi")

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props}, req)

	spans := exp.GetSpans()
	if len(spans) == 0 {
		t.Fatal("no spans exported")
	}
	if got, want := spans[0].SpanContext.TraceID().String(), strings.ReplaceAll(samTraceID, "-", ""); got != want {
		t.Errorf("trace id = %s, want the SAM trace id %s", got, want)
	}
}

func TestRedeliveredCopyOfATaskAlreadyRunningHereStartsNoTurnSpan(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newContinuingAgent(t, &llm.ChatResponse{Content: "x", FinishReason: "stop"})
	agent.activeTasksMu.Lock()
	agent.activeTasks[continuedTaskID] = &activeTaskEntry{}
	agent.activeTasksMu.Unlock()
	req, payload := turnRequest(t, continuedTaskID, "again")

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, Redelivered: true}, req)

	if n := len(turnSpansFor(exp, continuedTaskID)); n != 0 {
		t.Fatalf("a dropped duplicate exported %d turn spans, want 0", n)
	}
}

func TestTurnSpanPauseEndsTheSpanOnceAndMarksIt(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()

	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1", contextID: "c1", samTraceID: idgen.New(), resumed: true})
	turn.pause()
	turn.finish(&a2a.Response{}, nil, false)
	turn.end()

	spans := turnSpansFor(exp, "t1")
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want exactly one", len(spans))
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMPaused); !ok || !v.AsBool() {
		t.Errorf("%s not set on a paused turn", tracing.AttrSAMPaused)
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMTurnResumed); !ok || !v.AsBool() {
		t.Errorf("%s not set on a resumed turn", tracing.AttrSAMTurnResumed)
	}
}

func TestTurnSpanIsNamedForTheAgentDisplayName(t *testing.T) {
	cases := []struct {
		name        string
		displayName string
		want        string
	}{
		{name: "display name set", displayName: "Orchestrator", want: "Orchestrator"},
		{name: "no display name", want: "test-agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			agent, _, _ := newTestAgent()
			agent.cfg.DisplayName = tc.displayName
			_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
			turn.end()

			spans := turnSpansFor(exp, "t1")
			if len(spans) != 1 {
				t.Fatalf("got %d spans, want 1", len(spans))
			}
			if got := spans[0].Name; got != "invoke_agent "+tc.want {
				t.Errorf("span name = %q, want %q", got, "invoke_agent "+tc.want)
			}
			if v, _ := turnAttr(spans[0], tracing.AttrGenAIAgentName); v.AsString() != tc.want {
				t.Errorf("%s = %q, want %q", tracing.AttrGenAIAgentName, v.AsString(), tc.want)
			}
			if v, _ := turnAttr(spans[0], tracing.AttrLSMetaPrefix+"agent_name"); v.AsString() != tc.want {
				t.Errorf("agent_name metadata = %q, want %q", v.AsString(), tc.want)
			}
			if v, _ := turnAttr(spans[0], tracing.AttrSAMAgent); v.AsString() != "test-agent" {
				t.Errorf("%s = %q, want the internal name test-agent", tracing.AttrSAMAgent, v.AsString())
			}
		})
	}
}

func TestTurnSpanCarriesThePlatformAgentIDAndConfiguredVersion(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	agent.cfg.Name = a2a.InstanceName(a2a.KindAgent, "0b5c8a9e-7d1f-4c2a-9e3b-5a6d7c8e9f01")
	agent.cfg.Version = "2026-11-30"
	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t-id"})
	turn.end()

	spans := turnSpansFor(exp, "t-id")
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	for key, want := range map[string]string{
		tracing.AttrGenAIAgentID:      "0b5c8a9e-7d1f-4c2a-9e3b-5a6d7c8e9f01",
		tracing.AttrGenAIAgentVersion: "2026-11-30",
	} {
		if v, _ := turnAttr(spans[0], key); v.AsString() != want {
			t.Errorf("%s = %q, want %q", key, v.AsString(), want)
		}
	}
}

func TestTurnSpanNamesTheWorkflowThatDispatchedIt(t *testing.T) {
	cases := []struct {
		name       string
		origin     SpendOrigin
		wantID     string
		wantNodeID string
	}{
		{name: "platform workflow", origin: SpendOrigin{WorkflowID: "9f8e7d6c-5b4a-4321-8fed-cba987654321", WorkflowNodeID: "summarize"}, wantID: "9f8e7d6c-5b4a-4321-8fed-cba987654321", wantNodeID: "summarize"},
		{name: "yaml workflow", origin: SpendOrigin{WorkflowName: "nightly_report"}, wantID: "nightly_report"},
		{name: "not in a workflow"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			agent, _, _ := newTestAgent()
			_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t-wf", origin: tc.origin})
			turn.end()

			span := turnSpansFor(exp, "t-wf")[0]
			for key, want := range map[string]string{tracing.AttrSAMWorkflowID: tc.wantID, tracing.AttrSAMWorkflowNodeID: tc.wantNodeID} {
				got, ok := turnAttr(span, key)
				if want == "" && ok {
					t.Errorf("%s = %q, want it absent", key, got.AsString())
				}
				if want != "" && got.AsString() != want {
					t.Errorf("%s = %q, want %q", key, got.AsString(), want)
				}
			}
		})
	}
}

func TestProcessMessageFromAWorkflowNodeNamesTheWorkflow(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "done", FinishReason: "stop"})

	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", TraceID: idgen.New(), DelegatingAgentName: "nightly_report"})
	msg := newUserMessage("Summarize")
	msg.Metadata = map[string]any{metaKeyWorkflowName: "nightly_report", metaKeyWorkflowNodeID: "summarize"}
	payload, err := json.Marshal(a2a.NewRequest("task-wf-1", "message/send", map[string]any{"message": msg}))
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props}, &req)

	spans := turnSpansFor(exp, "task-wf-1")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	for key, want := range map[string]string{tracing.AttrSAMWorkflowID: "nightly_report", tracing.AttrSAMWorkflowNodeID: "summarize"} {
		if v, _ := turnAttr(spans[0], key); v.AsString() != want {
			t.Errorf("%s = %q, want %q", key, v.AsString(), want)
		}
	}
}

func TestTurnSpanFinishRecordsFailures(t *testing.T) {
	cases := []struct {
		name string
		resp *a2a.Response
		err  error
	}{
		{name: "handler error", err: errors.New("boom")},
		{name: "error response", resp: a2a.NewErrorResponse("t1", -32603, "internal error")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			agent, _, _ := newTestAgent()
			_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
			turn.finish(tc.resp, tc.err, false)
			spans := exp.GetSpans()
			if len(spans) != 1 || spans[0].Status.Code != codes.Error {
				t.Fatalf("spans = %v, want one span with error status", spans)
			}
		})
	}
}

func TestTurnSpanFinishMarksCancellationWithoutAnErrorStatus(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
	turn.finish(nil, context.Canceled, true)
	spans := exp.GetSpans()
	if len(spans) != 1 || spans[0].Status.Code == codes.Error {
		t.Fatalf("spans = %v, want one span without error status", spans)
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMTurnCancelled); !ok || !v.AsBool() {
		t.Errorf("%s not set", tracing.AttrSAMTurnCancelled)
	}
}

func TestNilTurnSpanIsSafe(t *testing.T) {
	var turn *turnSpan
	turn.pause()
	turn.end()
	turn.finish(nil, nil, false)
}

func TestTurnSpanErrorTextIsTruncated(t *testing.T) {
	exp := installTurnTestTracing(t)
	tracing.SetContentCapture(true, 16)
	agent, _, _ := newTestAgent()
	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
	turn.finish(nil, errors.New(strings.Repeat("x", 200)), false)
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	if got := spans[0].Status.Description; len(got) >= 200 || !strings.Contains(got, "truncated") {
		t.Errorf("status description = %q, want it truncated", got)
	}
}

func TestTaskCancelledWhilePausingEndsItsTurnAsCancelledNotPaused(t *testing.T) {
	exp := installTurnTestTracing(t)
	var cancelTask context.CancelFunc
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		cancelTask()
		return tool.Pending("waiting for peer", tool.WithData(map[string]any{"sub_task_id": "sub-1"})), nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancelTask = cancel
	ctx, turn := agent.beginTurn(ctx, turnInfo{taskID: "t-cancel-pause", samTraceID: idgen.New()})

	state := newTestTaskState(agent)
	state.turn = turn
	pca := defaultPauseCallArgs(agent, state)
	if _, paused := agent.dispatchToolCallsMayPause(ctx, state, singleCall("stubtool", "call-p1", "{}"),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger); !paused {
		t.Fatal("expected the dispatch to report a pause")
	}

	spans := turnSpansFor(exp, "t-cancel-pause")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMPaused); ok && v.AsBool() {
		t.Errorf("a task cancelled while pausing is labelled %s", tracing.AttrSAMPaused)
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMTurnCancelled); !ok || !v.AsBool() {
		t.Errorf("%s not set", tracing.AttrSAMTurnCancelled)
	}
}

func TestTaskPausingForAPendingToolMarksItsTurnSpanPaused(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent := newTestAgentWithStubTool(t, "stubtool", func(_ context.Context, _ map[string]any, _ *tool.Context) (*tool.Result, error) {
		return tool.Pending("waiting for peer", tool.WithData(map[string]any{"sub_task_id": "sub-1"})), nil
	})
	ctx, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t-pause", samTraceID: idgen.New()})
	state := newTestTaskState(agent)
	state.turn = turn
	pca := defaultPauseCallArgs(agent, state)

	if _, paused := agent.dispatchToolCallsMayPause(ctx, state, singleCall("stubtool", "call-p1", "{}"),
		pca.toolCtx, pca.sp, pca.parallelGroupID, pca.sanitizeErrors, agent.logger); !paused {
		t.Fatal("expected the dispatch to report a pause")
	}

	spans := turnSpansFor(exp, "t-pause")
	if len(spans) != 1 {
		t.Fatalf("got %d turn spans, want 1", len(spans))
	}
	if v, ok := turnAttr(spans[0], tracing.AttrSAMPaused); !ok || !v.AsBool() {
		t.Errorf("%s not set on a turn whose task paused for a pending tool", tracing.AttrSAMPaused)
	}
}

func TestTurnInputIsNotReadWhenTheTurnSpanIsNotRecording(t *testing.T) {
	installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	unsampled := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, Remote: true,
	})
	ctx := trace.ContextWithRemoteSpanContext(t.Context(), unsampled)
	read := false

	_, turn := agent.beginTurn(ctx, turnInfo{taskID: "t-unsampled", input: func() string {
		read = true
		return "prompt"
	}})
	turn.end()

	if read {
		t.Error("the turn input was extracted although the span is not recording")
	}
}
