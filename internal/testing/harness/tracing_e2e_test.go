// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
)

func waitForSpanEnds(t *testing.T, notifier *tracingtest.EndNotifier, prefixes ...string) {
	t.Helper()
	pending := map[string]bool{}
	for _, prefix := range prefixes {
		pending[prefix] = true
	}
	deadline := time.After(30 * time.Second)
	for len(pending) > 0 {
		select {
		case <-notifier.Signal():
			for _, name := range notifier.Take() {
				for prefix := range pending {
					if strings.HasPrefix(name, prefix) {
						delete(pending, prefix)
					}
				}
			}
		case <-deadline:
			t.Fatalf("spans %v never ended", slices.Sorted(maps.Keys(pending)))
		}
	}
}

func spansNamed(spans tracetest.SpanStubs, prefix string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range spans {
		if strings.HasPrefix(s.Name, prefix) {
			out = append(out, s)
		}
	}
	return out
}

func spanBoolAttr(s tracetest.SpanStub, key string) bool {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value.AsBool()
		}
	}
	return false
}

func spanStringAttr(s tracetest.SpanStub, key string) string {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value.AsString()
		}
	}
	return ""
}

func spansByID(spans tracetest.SpanStubs) map[trace.SpanID]tracetest.SpanStub {
	byID := map[trace.SpanID]tracetest.SpanStub{}
	for _, s := range spans {
		byID[s.SpanContext.SpanID()] = s
	}
	return byID
}

func senderOf(t *testing.T, byID map[trace.SpanID]tracetest.SpanStub, s tracetest.SpanStub) tracetest.SpanStub {
	t.Helper()
	publish, ok := byID[s.Parent.SpanID()]
	if !ok || publish.SpanKind != trace.SpanKindProducer || !strings.HasPrefix(publish.Name, "publish ") {
		t.Fatalf("span %q parent %q is not a publish span", s.Name, publish.Name)
	}
	return byID[publish.Parent.SpanID()]
}

func TestTracing_PeerDelegationExportsOneNestedTrace(t *testing.T) {
	notifier := tracingtest.NewEndNotifier()
	exp := tracingtest.Install(t, sdktrace.WithSyncer(notifier))

	scenario, err := LoadScenario("testdata/tracing_peer_delegation.yaml")
	if err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	h := New(t, scenario)
	t.Cleanup(h.Cleanup)
	h.InstrumentBroker = true
	if err = h.Setup(t.Context()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	threadID := scenario.GatewayInput.ExternalContext.A2ASessionID

	core := entrypoint.NewGatewayCore(entrypoint.NewLoggingAdapter(h.logger), map[string]any{"namespace": "test-ns", "gateway_id": "test-gw"})
	core.SetServices(runtime.NewRuntime(h.broker, nil).Services())
	if err = core.Init(t.Context(), nil); err != nil {
		t.Fatalf("gateway init: %v", err)
	}
	if err = core.Start(t.Context()); err != nil {
		t.Fatalf("gateway start: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(context.Background()) }) //nolint:contextcheck

	message := a2a.Message{
		Kind: "message", MessageID: "m-trace", Role: a2a.RoleUser, ContextID: threadID,
		Parts: []a2a.Part{a2a.NewTextPart("Ask TestPeerAgentB to greet.")},
	}
	if err = core.SubmitTask(t.Context(), "TestAgent", idgen.New(), message,
		auth.NewTestSubject(auth.SubjectFields{UserID: "trace_user@example.com"})); err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitForSpanEnds(t, notifier, "sam.request ")

	spans := exp.GetSpans()
	const wantSpans = 12
	if len(spans) != wantSpans {
		for _, s := range spans {
			t.Logf("span %q id=%s parent=%s", s.Name, s.SpanContext.SpanID(), s.Parent.SpanID())
		}
		t.Fatalf("exported %d spans, want exactly %d", len(spans), wantSpans)
	}

	requests := spansNamed(spans, "sam.request ")
	if len(requests) != 1 {
		t.Fatalf("got %d gateway request spans, want 1", len(requests))
	}
	wantTrace := requests[0].SpanContext.TraceID().String()
	if requests[0].Status.Code == codes.Error {
		t.Errorf("the request span ended in error %q, want a successful run", requests[0].Status.Description)
	}
	if got := spanStringAttr(requests[0], tracing.AttrOutputValue); got != "B said hello." {
		t.Errorf("request span %s = %q, want the final answer", tracing.AttrOutputValue, got)
	}
	for _, s := range spans {
		if got := s.SpanContext.TraceID().String(); got != wantTrace {
			t.Errorf("span %q is in trace %s, want the gateway request span's trace %s", s.Name, got, wantTrace)
		}
		if got := spanStringAttr(s, tracing.AttrLSMetaPrefix+"thread_id"); got != threadID {
			t.Errorf("span %q thread_id = %q, want %q", s.Name, got, threadID)
		}
	}

	agentA := spansNamed(spans, "invoke_agent TestAgent")
	agentB := spansNamed(spans, "invoke_agent TestPeerAgentB")
	peerCalls := spansNamed(spans, "execute_tool peer_TestPeerAgentB")
	chats := spansNamed(spans, "chat ")
	if len(requests) != 1 || len(agentA) != 2 || len(agentB) != 1 || len(peerCalls) != 1 || len(chats) != 3 {
		t.Fatalf("span counts request/agentA/agentB/peerCall/chat = %d/%d/%d/%d/%d, want 1/2/1/1/3",
			len(requests), len(agentA), len(agentB), len(peerCalls), len(chats))
	}

	var first, resumed tracetest.SpanStub
	for _, s := range agentA {
		if spanBoolAttr(s, "sam.turn.resumed") {
			resumed = s
		} else {
			first = s
		}
	}
	if first.Name == "" || resumed.Name == "" {
		t.Fatalf("want one first and one resumed turn for agent A, got %+v", agentA)
	}

	byID := spansByID(spans)
	rootID := requests[0].SpanContext.SpanID()
	if got := senderOf(t, byID, first).SpanContext.SpanID(); got != rootID {
		t.Errorf("agent A first turn was published under %s, want the request span %s", got, rootID)
	}
	if resumed.Parent.SpanID() != first.Parent.SpanID() {
		t.Errorf("agent A resumed turn parent = %s, want the first turn's parent %s", resumed.Parent.SpanID(), first.Parent.SpanID())
	}
	if !spanBoolAttr(first, tracing.AttrSAMPaused) {
		t.Errorf("agent A first turn should end paused while B works")
	}
	if spanBoolAttr(resumed, tracing.AttrSAMPaused) {
		t.Errorf("agent A resumed turn answered; it must not be marked paused")
	}
	if got := peerCalls[0].Parent.SpanID(); got != first.SpanContext.SpanID() {
		t.Errorf("peer tool span parent = %s, want agent A's first turn %s", got, first.SpanContext.SpanID())
	}
	if got := senderOf(t, byID, agentB[0]).SpanContext.SpanID(); got != peerCalls[0].SpanContext.SpanID() {
		t.Errorf("agent B turn was published under %s, want the peer tool span %s", got, peerCalls[0].SpanContext.SpanID())
	}
	responsesUnder := map[trace.SpanID]int{}
	for _, p := range spansNamed(spans, "publish ") {
		if strings.Contains(p.Name, "/response/") {
			responsesUnder[p.Parent.SpanID()]++
		}
	}
	for name, turn := range map[string]tracetest.SpanStub{"A resumed turn": resumed, "B turn": agentB[0]} {
		if n := responsesUnder[turn.SpanContext.SpanID()]; n != 1 {
			t.Errorf("%d response publish spans under %s, want 1 (parents seen: %v)", n, name, responsesUnder)
		}
	}

	chatsUnder := map[trace.SpanID]int{}
	for _, c := range chats {
		chatsUnder[c.Parent.SpanID()]++
	}
	for name, parent := range map[string]tracetest.SpanStub{"A first turn": first, "A resumed turn": resumed, "B turn": agentB[0]} {
		if n := chatsUnder[parent.SpanContext.SpanID()]; n != 1 {
			t.Errorf("%d chat spans under %s, want 1 (parents seen: %v)", n, name, chatsUnder)
		}
	}
}

func TestTracing_WorkflowExportsOneNestedTrace(t *testing.T) {
	notifier := tracingtest.NewEndNotifier()
	exp := tracingtest.Install(t, sdktrace.WithSyncer(notifier))

	scenario, err := LoadScenario("testdata/tracing_workflow.yaml")
	if err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	h := New(t, scenario)
	t.Cleanup(h.Cleanup)
	h.InstrumentBroker = true
	if err = h.Setup(t.Context()); err != nil {
		t.Fatalf("setup: %v", err)
	}

	core := entrypoint.NewGatewayCore(entrypoint.NewLoggingAdapter(h.logger), map[string]any{"namespace": "test-ns", "gateway_id": "test-gw"})
	core.SetServices(runtime.NewRuntime(h.broker, nil).Services())
	if err = core.Init(t.Context(), nil); err != nil {
		t.Fatalf("gateway init: %v", err)
	}
	if err = core.Start(t.Context()); err != nil {
		t.Fatalf("gateway start: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(context.Background()) }) //nolint:contextcheck

	message := a2a.Message{
		Kind: "message", MessageID: "m-trace-wf", Role: a2a.RoleUser,
		ContextID: scenario.GatewayInput.ExternalContext.A2ASessionID,
		Parts:     []a2a.Part{a2a.NewDataPart(map[string]any{"input_text": "I was charged twice"})},
	}
	if err = core.SubmitTask(t.Context(), "TracingTestWorkflow", idgen.New(), message,
		auth.NewTestSubject(auth.SubjectFields{UserID: "trace_user@example.com"})); err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitForSpanEnds(t, notifier, "sam.request ", "invoke_workflow TracingTestWorkflow")

	spans := exp.GetSpans()
	byID := spansByID(spans)
	parentName := func(s tracetest.SpanStub) string { return byID[s.Parent.SpanID()].Name }
	one := func(name string) tracetest.SpanStub {
		t.Helper()
		got := spansExactly(spans, name)
		if len(got) != 1 {
			for _, s := range spans {
				t.Logf("span %q parent %q", s.Name, parentName(s))
			}
			t.Fatalf("got %d spans named %q, want 1", len(got), name)
		}
		return got[0]
	}

	request := one("sam.request test-gw")
	if request.Status.Code == codes.Error {
		t.Fatalf("request span ended in error %q", request.Status.Description)
	}
	run := one("invoke_workflow TracingTestWorkflow")
	wantTrace := request.SpanContext.TraceID()
	threadID := scenario.GatewayInput.ExternalContext.A2ASessionID
	for _, s := range spans {
		if got := spanStringAttr(s, tracing.AttrGenAIConversationID); got != threadID {
			t.Errorf("span %q gen_ai.conversation.id = %q, want %q", s.Name, got, threadID)
		}
		if got := spanStringAttr(s, tracing.AttrSAMTraceID); got == "" {
			t.Errorf("span %q has no sam.trace_id", s.Name)
		}
		if s.SpanContext.TraceID() != wantTrace {
			t.Errorf("span %q is in trace %s, want the request's trace %s", s.Name, s.SpanContext.TraceID(), wantTrace)
		}
		if s.SpanContext.SpanID() != request.SpanContext.SpanID() {
			if _, ok := byID[s.Parent.SpanID()]; !ok {
				t.Errorf("span %q has parent %s, which was not exported", s.Name, s.Parent.SpanID())
			}
		}
	}
	if got := senderOf(t, byID, run).Name; got != request.Name {
		t.Errorf("run span was published under %q, want the request span", got)
	}
	for _, id := range []string{"clock", "triage", "step", "fan", "again"} {
		if got := parentName(one("sam.workflow.node " + id)); got != run.Name {
			t.Errorf("node %s parent = %q, want the run span", id, got)
		}
	}
	if got := parentName(one("execute_tool get_current_time")); got != "sam.workflow.node clock" {
		t.Errorf("tool span parent = %q, want the clock node", got)
	}
	if got := parentName(one("chat jev-1.13.0")); got != "sam.workflow.node triage" {
		t.Errorf("decision chat span parent = %q, want the triage node", got)
	}
	if got := spanStringAttr(one("execute_tool get_current_time"), tracing.AttrSAMToolCategory); got != taxonomy.ToolCategoryBuiltin {
		t.Errorf("workflow tool span sam.tool.category = %q, want %q", got, taxonomy.ToolCategoryBuiltin)
	}
	items := spansExactly(spans, "sam.workflow.map_item fan")
	iterations := spansExactly(spans, "sam.workflow.loop_iteration again")
	workflowOwned := []tracetest.SpanStub{run, one("execute_tool get_current_time"), one("chat jev-1.13.0")}
	for _, id := range []string{"clock", "triage", "step", "fan", "again"} {
		workflowOwned = append(workflowOwned, one("sam.workflow.node "+id))
	}
	for _, s := range append(append(workflowOwned, items...), iterations...) {
		if got := spanStringAttr(s, tracing.AttrGenAIAgentName); got != "TracingTestWorkflow" {
			t.Errorf("span %q gen_ai.agent.name = %q, want the Workflow's name", s.Name, got)
		}
	}
	if len(items) != 2 || len(iterations) != 2 {
		t.Fatalf("map items/loop iterations = %d/%d, want 2/2", len(items), len(iterations))
	}
	agentTurns := spansExactly(spans, "invoke_agent TestPeerAgentA")
	agentTurns = append(agentTurns, spansExactly(spans, "invoke_agent TestPeerAgentB")...)
	parents := map[string]int{}
	for _, turn := range agentTurns {
		parents[senderOf(t, byID, turn).Name]++
	}
	want := map[string]int{"sam.workflow.node step": 1, "sam.workflow.map_item fan": 2, "sam.workflow.loop_iteration again": 2}
	for name, n := range want {
		if parents[name] != n {
			t.Errorf("%d agent turns under %q, want %d (parents seen: %v)", parents[name], name, n, parents)
		}
	}
	if len(agentTurns) != 5 {
		t.Errorf("got %d agent turns, want 5", len(agentTurns))
	}
}

func spansExactly(spans tracetest.SpanStubs, name string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range spans {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func TestTracing_RemoteRuntimeSpansJoinTheAgentsTrace(t *testing.T) {
	notifier := tracingtest.NewEndNotifier()
	exp := tracingtest.Install(t, sdktrace.WithSyncer(notifier))

	scenario, err := LoadScenario("testdata/tracing_str_tool.yaml")
	if err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	h := New(t, scenario)
	t.Cleanup(h.Cleanup)
	h.InstrumentBroker = true
	if err = h.Setup(t.Context()); err != nil {
		t.Fatalf("setup: %v", err)
	}

	core := entrypoint.NewGatewayCore(entrypoint.NewLoggingAdapter(h.logger), map[string]any{"namespace": "test-ns", "gateway_id": "test-gw"})
	core.SetServices(runtime.NewRuntime(h.broker, nil).Services())
	if err = core.Init(t.Context(), nil); err != nil {
		t.Fatalf("gateway init: %v", err)
	}
	if err = core.Start(t.Context()); err != nil {
		t.Fatalf("gateway start: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(context.Background()) }) //nolint:contextcheck

	message := a2a.Message{
		Kind: "message", MessageID: "m-trace-str", Role: a2a.RoleUser,
		ContextID: scenario.GatewayInput.ExternalContext.A2ASessionID,
		Parts:     []a2a.Part{a2a.NewTextPart("Echo the message 'hello world'")},
	}
	if err = core.SubmitTask(t.Context(), "GoToolEchoAgent", idgen.New(), message,
		auth.NewTestSubject(auth.SubjectFields{UserID: "trace_user@example.com"})); err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitForSpanEnds(t, notifier, "sam.request ", "sam.str.invoke ")

	spans := exp.GetSpans()
	one := func(name string) tracetest.SpanStub {
		t.Helper()
		got := spansExactly(spans, name)
		if len(got) != 1 {
			for _, s := range spans {
				t.Logf("span %q id=%s parent=%s", s.Name, s.SpanContext.SpanID(), s.Parent.SpanID())
			}
			t.Fatalf("got %d spans named %q, want 1", len(got), name)
		}
		return got[0]
	}
	toolCall := one("execute_tool echo")
	publish := one("publish {namespace}/a2a/v1/sam_remote_tool/invoke/{tool_name}")
	invoke := one("sam.str.invoke echo")
	sandbox := one("sam.str.sandbox echo")

	if invoke.SpanKind != trace.SpanKindServer {
		t.Errorf("STR span kind = %v, want server", invoke.SpanKind)
	}
	if invoke.SpanContext.TraceID() != toolCall.SpanContext.TraceID() {
		t.Errorf("STR span trace = %s, want the tool call's trace %s", invoke.SpanContext.TraceID(), toolCall.SpanContext.TraceID())
	}
	if publish.Parent.SpanID() != toolCall.SpanContext.SpanID() {
		t.Errorf("tool request publish span parent = %s, want the execute_tool span %s", publish.Parent.SpanID(), toolCall.SpanContext.SpanID())
	}
	if invoke.Parent.SpanID() != publish.SpanContext.SpanID() {
		t.Errorf("STR span parent = %s, want the tool request's publish span %s", invoke.Parent.SpanID(), publish.SpanContext.SpanID())
	}
	if sandbox.Parent.SpanID() != invoke.SpanContext.SpanID() {
		t.Errorf("sandbox span parent = %s, want the STR span %s", sandbox.Parent.SpanID(), invoke.SpanContext.SpanID())
	}
	if got := spanStringAttr(invoke, "sam.str.outcome"); got != "ok" {
		t.Errorf("STR span outcome = %q, want ok", got)
	}
}
