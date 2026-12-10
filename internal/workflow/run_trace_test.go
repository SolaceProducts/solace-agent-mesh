// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/toolinit"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const traceTestSAMTraceID = "019e0000-0000-7000-8000-0000000a11ce"

type instrumentedServices struct {
	*capturingServices
	brk broker.Broker
}

func (s *instrumentedServices) Broker() broker.Broker { return s.brk }

type tracedRun struct {
	e   *DAGExecutor
	brk *capturingBroker
	exp *tracetest.InMemoryExporter
}

func newTracedRun(t *testing.T, cfg *WorkflowConfig) *tracedRun {
	t.Helper()
	exp := tracingtest.Install(t)
	dag, err := BuildDependencyGraph(cfg.Nodes)
	if err != nil {
		t.Fatalf("BuildDependencyGraph: %v", err)
	}
	if cfg.Namespace == "" {
		cfg.Namespace = "ns"
	}
	e, brk := newCapturingExecutor(t, cfg, dag, NewExecutionState(cfg.Name, "exec-1"))
	svc := e.instance.svc.(*capturingServices)
	e.instance.svc = &instrumentedServices{capturingServices: svc, brk: observability.NewInstrumentedBroker(brk)}
	e.execCtx.UserProps.TraceID = traceTestSAMTraceID
	return &tracedRun{e: e, brk: brk, exp: exp}
}

func (r *tracedRun) withCaller(t *testing.T) trace.SpanContext {
	t.Helper()
	ctx, caller := tracing.Tracer().Start(tracing.WithSAMTraceID(context.Background(), traceTestSAMTraceID), "caller")
	props := map[string]string{}
	tracing.Inject(ctx, props)
	caller.End()
	r.e.execCtx.UserProps.TraceParent = props[tracing.PropTraceParent]
	return caller.SpanContext()
}

func (r *tracedRun) start(t *testing.T, input map[string]any) {
	t.Helper()
	r.e.state.NodeOutputs["workflow_input"] = map[string]any{"output": input}
	if err := r.e.Advance(r.e.execCtx.Ctx, &EventStart{TaskID: "test-task", ContextID: "test-ctx", Input: input}); err != nil {
		t.Fatal(err)
	}
}

func (r *tracedRun) advance(t *testing.T, event Event) {
	t.Helper()
	if err := r.e.Advance(r.e.execCtx.Ctx, event); err != nil {
		t.Fatal(err)
	}
}

type tracedRequest struct {
	ID          string
	TraceParent string
}

func (r *tracedRun) requests(t *testing.T, agentName string, want int) []tracedRequest {
	t.Helper()
	topic := a2a.AgentRequestTopic(r.e.cfg.Namespace, agentName)
	reqs := waitForAgentRequests(t, r.brk, topic, want)
	parents := map[string]string{}
	for _, m := range r.brk.snapshot() {
		if m.Topic != topic {
			continue
		}
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(m.Payload, &req); err != nil {
			t.Fatal(err)
		}
		parents[req.ID] = m.UserProperties[tracing.PropTraceParent]
	}
	out := make([]tracedRequest, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, tracedRequest{ID: req.ID, TraceParent: parents[req.ID]})
	}
	return out
}

func (r *tracedRun) mapIndexOf(mapNodeID, subTaskID string) int {
	for _, b := range r.e.state.ActiveBranches[mapNodeID] {
		if b.SubTaskID == subTaskID {
			return b.Index
		}
	}
	return -1
}

func spanIDOfTraceParent(t *testing.T, traceparent string) string {
	t.Helper()
	parts := strings.Split(traceparent, "-")
	if len(parts) != 4 {
		t.Fatalf("traceparent %q is not a W3C traceparent", traceparent)
	}
	return parts[2]
}

func publisherOfTraceParent(t *testing.T, spans tracetest.SpanStubs, traceparent string) string {
	t.Helper()
	id := spanIDOfTraceParent(t, traceparent)
	for _, s := range spans {
		if s.SpanContext.SpanID().String() == id {
			if s.SpanKind != trace.SpanKindProducer {
				t.Fatalf("traceparent %q names span %q, want a PRODUCER span", traceparent, s.Name)
			}
			return s.Parent.SpanID().String()
		}
	}
	t.Fatalf("traceparent %q names no exported span", traceparent)
	return ""
}

func spansNamed(spans tracetest.SpanStubs, name string) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range spans {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func oneSpan(t *testing.T, spans tracetest.SpanStubs, name string) tracetest.SpanStub {
	t.Helper()
	got := spansNamed(spans, name)
	if len(got) != 1 {
		names := make([]string, 0, len(spans))
		for _, s := range spans {
			names = append(names, s.Name)
		}
		t.Fatalf("got %d spans named %q, want 1 (exported: %v)", len(got), name, names)
	}
	return got[0]
}

func spanAttr(s tracetest.SpanStub, key string) (attribute.Value, bool) {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func spanString(s tracetest.SpanStub, key string) string {
	v, _ := spanAttr(s, key)
	return v.AsString()
}

func spanInt(s tracetest.SpanStub, key string) int64 {
	v, _ := spanAttr(s, key)
	return v.AsInt64()
}

func spanBool(s tracetest.SpanStub, key string) bool {
	v, _ := spanAttr(s, key)
	return v.AsBool()
}

func assertParent(t *testing.T, child, parent tracetest.SpanStub) {
	t.Helper()
	if child.Parent.SpanID() != parent.SpanContext.SpanID() {
		t.Errorf("span %q parent = %s, want %q (%s)", child.Name, child.Parent.SpanID(), parent.Name, parent.SpanContext.SpanID())
	}
}

func chainedAgentNodes(ids ...string) []*NodeConfig {
	nodes := make([]*NodeConfig, 0, len(ids))
	for i, id := range ids {
		n := &NodeConfig{ID: id, Type: "agent", AgentName: "agent_" + id}
		if i > 0 {
			n.DependsOn = []string{ids[i-1]}
		}
		nodes = append(nodes, n)
	}
	return nodes
}

func TestWorkflowTrace_AgentNodesNestUnderTheRunSpanAndCarryTheirSpanToTheAgent(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", DisplayName: "Order Flow", Version: "2.1.0",
		Nodes: chainedAgentNodes("a", "b"), OutputMapping: map[string]any{"done": "yes"}})
	caller := r.withCaller(t)
	r.start(t, map[string]any{"order": "o-1"})

	first := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: first.ID, Output: map[string]any{"text": "a done"}})
	second := r.requests(t, "agent_b", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "b", SubTaskID: second.ID, Output: map[string]any{"text": "b done"}})

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow Order Flow")
	if run.Parent.SpanID() != caller.SpanID() {
		t.Errorf("run span parent = %s, want the caller %s", run.Parent.SpanID(), caller.SpanID())
	}
	if run.SpanKind != trace.SpanKindInternal {
		t.Errorf("run span kind = %v, want internal", run.SpanKind)
	}
	for key, want := range map[string]string{
		tracing.AttrGenAIOperationName:     tracing.OperationInvokeWorkflow,
		tracing.AttrGenAIAgentName:         "Order Flow",
		tracing.AttrGenAIWorkflowName:      "Order Flow",
		tracing.AttrGenAIAgentID:           "wf",
		tracing.AttrGenAIAgentVersion:      "2.1.0",
		tracing.AttrSAMWorkflowID:          "wf",
		tracing.AttrSAMWorkflowExecutionID: "exec-1",
		tracing.AttrSAMTraceID:             traceTestSAMTraceID,
	} {
		if got := spanString(run, key); got != want {
			t.Errorf("run span %s = %q, want %q", key, got, want)
		}
	}
	if run.Status.Code == codes.Error {
		t.Errorf("run span ended in error %q", run.Status.Description)
	}

	nodeA := oneSpan(t, spans, "sam.workflow.node a")
	nodeB := oneSpan(t, spans, "sam.workflow.node b")
	assertParent(t, nodeA, run)
	assertParent(t, nodeB, run)
	for _, n := range []tracetest.SpanStub{nodeA, nodeB} {
		if got := spanString(n, tracing.AttrSAMWorkflowNodeType); got != "agent" {
			t.Errorf("%s node.type = %q, want agent", n.Name, got)
		}
		if _, ok := spanAttr(n, tracing.AttrGenAIOperationName); ok {
			t.Errorf("%s carries gen_ai.operation.name; node spans must not", n.Name)
		}
	}
	if got := spanString(nodeA, tracing.AttrSAMWorkflowNodeTarget); got != "agent_a" {
		t.Errorf("node a target = %q, want agent_a", got)
	}
	if got := publisherOfTraceParent(t, spans, first.TraceParent); got != nodeA.SpanContext.SpanID().String() {
		t.Errorf("agent a request traceparent span = %s, want node a span %s", got, nodeA.SpanContext.SpanID())
	}
	if got := publisherOfTraceParent(t, spans, second.TraceParent); got != nodeB.SpanContext.SpanID().String() {
		t.Errorf("agent b request traceparent span = %s, want node b span %s", got, nodeB.SpanContext.SpanID())
	}
	if !strings.Contains(spanString(run, tracing.AttrInputValue), "o-1") {
		t.Errorf("run span input.value = %q, want the workflow input with capture on", spanString(run, tracing.AttrInputValue))
	}
	if !strings.Contains(spanString(run, tracing.AttrOutputValue), "yes") {
		t.Errorf("run span output.value = %q, want the workflow output with capture on", spanString(run, tracing.AttrOutputValue))
	}
	if len(spans) != 6 {
		t.Errorf("exported %d spans, want 6 (caller, run, two nodes, two publishes)", len(spans))
	}
}

func TestWorkflowTrace_WithoutACallerTheRunIsARootInTheSAMTrace(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	req := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: req.ID, Output: map[string]any{}})

	run := oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf")
	if run.Parent.IsValid() {
		t.Errorf("run span has parent %s, want a root", run.Parent.SpanID())
	}
	if got, want := run.SpanContext.TraceID().String(), strings.ReplaceAll(traceTestSAMTraceID, "-", ""); got != want {
		t.Errorf("trace ID = %s, want the SAM trace ID %s", got, want)
	}
}

func TestWorkflowTrace_MapItemsNestUnderTheMapNodeAndCarryTheirSpanToTheAgent(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "fan", Type: "map", ItemsExpression: []any{"x", "y", "z"}, TemplateNode: "each"},
		{ID: "each", Type: "agent", AgentName: "worker"},
	}})
	r.start(t, nil)
	reqs := r.requests(t, "worker", 3)
	for _, req := range reqs {
		r.advance(t, &EventNodeComplete{NodeID: "fan", SubTaskID: req.ID, MapNodeID: "fan",
			ItemIndex: r.mapIndexOf("fan", req.ID), Output: map[string]any{}})
	}

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow wf")
	mapNode := oneSpan(t, spans, "sam.workflow.node fan")
	assertParent(t, mapNode, run)
	if got := spanInt(mapNode, tracing.AttrSAMWorkflowMapItemCount); got != 3 {
		t.Errorf("map item_count = %d, want 3", got)
	}
	items := spansNamed(spans, "sam.workflow.map_item fan")
	if len(items) != 3 {
		t.Fatalf("got %d map item spans, want 3", len(items))
	}
	byIndex := map[int64]tracetest.SpanStub{}
	for _, item := range items {
		assertParent(t, item, mapNode)
		byIndex[spanInt(item, tracing.AttrSAMWorkflowMapIndex)] = item
	}
	for _, req := range reqs {
		idx := int64(r.mapIndexOf("fan", req.ID))
		item, ok := byIndex[idx]
		if !ok {
			t.Fatalf("no item span for index %d", idx)
		}
		if got := publisherOfTraceParent(t, spans, req.TraceParent); got != item.SpanContext.SpanID().String() {
			t.Errorf("item %d request traceparent span = %s, want its item span %s", idx, got, item.SpanContext.SpanID())
		}
	}
	if len(spansNamed(spans, "sam.workflow.node each")) != 0 {
		t.Errorf("the map template got a node span of its own; its work belongs to the item spans")
	}
}

func TestWorkflowTrace_MapItemSpansStopAtTheCap(t *testing.T) {
	const items = itemSpanLimit + 3
	list := make([]any, items)
	for i := range list {
		list[i] = i
	}
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "fan", Type: "map", ItemsExpression: list, TemplateNode: "each", MaxItems: items},
		{ID: "each", Type: "agent", AgentName: "worker"},
	}})
	r.start(t, nil)
	mapSpan := func() tracetest.SpanStub { return oneSpan(t, r.exp.GetSpans(), "sam.workflow.node fan") }
	for _, req := range r.requests(t, "worker", items) {
		r.advance(t, &EventNodeComplete{NodeID: "fan", SubTaskID: req.ID, MapNodeID: "fan",
			ItemIndex: r.mapIndexOf("fan", req.ID), Output: map[string]any{}})
	}

	if got := len(spansNamed(r.exp.GetSpans(), "sam.workflow.map_item fan")); got != itemSpanLimit {
		t.Errorf("got %d map item spans, want the cap %d", got, itemSpanLimit)
	}
	if got := spanInt(mapSpan(), tracing.AttrSAMWorkflowMapItemsOmitted); got != 3 {
		t.Errorf("item_spans_omitted = %d, want 3", got)
	}
}

func TestWorkflowTrace_LoopIterationsNestUnderTheLoopNode(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "again", Type: "loop", BodyNode: "body", Condition: "1 == 1", MaxIterations: 3},
		{ID: "body", Type: "agent", AgentName: "looper"},
	}})
	r.start(t, nil)
	var reqs []tracedRequest
	for i := 1; i <= 3; i++ {
		reqs = r.requests(t, "looper", i)
		r.advance(t, &EventNodeComplete{NodeID: "again", SubTaskID: reqs[i-1].ID, LoopNodeID: "again", Output: map[string]any{}})
	}

	spans := r.exp.GetSpans()
	loop := oneSpan(t, spans, "sam.workflow.node again")
	iterations := spansNamed(spans, "sam.workflow.loop_iteration again")
	if len(iterations) != 3 {
		t.Fatalf("got %d loop iteration spans, want 3", len(iterations))
	}
	seen := map[int64]string{}
	for _, it := range iterations {
		assertParent(t, it, loop)
		seen[spanInt(it, tracing.AttrSAMWorkflowLoopIteration)] = it.SpanContext.SpanID().String()
	}
	for i, req := range reqs {
		if got := publisherOfTraceParent(t, spans, req.TraceParent); got != seen[int64(i)] {
			t.Errorf("iteration %d request traceparent span = %s, want its iteration span %s", i, got, seen[int64(i)])
		}
	}
	if got := spanInt(loop, tracing.AttrSAMWorkflowLoopIterations); got != 3 {
		t.Errorf("loop iterations = %d, want 3", got)
	}
	if got := spanString(loop, tracing.AttrSAMWorkflowLoopStopReason); got != "max_iterations" {
		t.Errorf("loop stop_reason = %q, want max_iterations", got)
	}
}

func TestWorkflowTrace_SwitchNodeRecordsTheBranchItChose(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "pick", Type: "switch", Cases: []SwitchCase{{Condition: "1 == 1", Node: "yes"}}, DefaultCase: "no"},
		{ID: "yes", Type: "agent", AgentName: "agent_yes", DependsOn: []string{"pick"}},
		{ID: "no", Type: "agent", AgentName: "agent_no", DependsOn: []string{"pick"}},
	}})
	r.start(t, nil)
	req := r.requests(t, "agent_yes", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "yes", SubTaskID: req.ID, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	pick := oneSpan(t, spans, "sam.workflow.node pick")
	if got := spanString(pick, tracing.AttrSAMWorkflowSwitchSelected); got != "yes" {
		t.Errorf("switch selected = %q, want yes", got)
	}
	if got := spanString(pick, tracing.AttrSAMWorkflowNodeType); got != "switch" {
		t.Errorf("switch node.type = %q", got)
	}
	if len(spansNamed(spans, "sam.workflow.node no")) != 0 {
		t.Errorf("the unselected branch got a span; skipped nodes get none")
	}
	if got := spanInt(oneSpan(t, spans, "invoke_workflow wf"), tracing.AttrSAMWorkflowNodesSkipped); got != 1 {
		t.Errorf("run nodes_skipped = %d, want 1", got)
	}
}

func TestWorkflowTrace_FailFastFailureMarksTheNodeTheRunAndCancelsTheSibling(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", FailFast: true, Nodes: []*NodeConfig{
		{ID: "a", Type: "agent", AgentName: "agent_a"},
		{ID: "b", Type: "agent", AgentName: "agent_b"},
	}})
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	r.requests(t, "agent_b", 1)
	r.advance(t, &EventNodeFailed{NodeID: "a", SubTaskID: a.ID, Err: errors.New("agent said no"), ErrKind: ErrorKindFailure})

	spans := r.exp.GetSpans()
	nodeA := oneSpan(t, spans, "sam.workflow.node a")
	if nodeA.Status.Code != codes.Error || spanString(nodeA, tracing.AttrErrorType) != "node_failed" {
		t.Errorf("node a status = %v error.type = %q, want error node_failed", nodeA.Status.Code, spanString(nodeA, tracing.AttrErrorType))
	}
	nodeB := oneSpan(t, spans, "sam.workflow.node b")
	if !spanBool(nodeB, tracing.AttrSAMWorkflowNodeCancelled) {
		t.Errorf("node b, still in flight when the run failed, is not marked cancelled")
	}
	run := oneSpan(t, spans, "invoke_workflow wf")
	if run.Status.Code != codes.Error || spanString(run, tracing.AttrErrorType) != "node_failed" {
		t.Errorf("run status = %v error.type = %q, want error node_failed", run.Status.Code, spanString(run, tracing.AttrErrorType))
	}
}

func TestWorkflowTrace_WithCaptureOffNoUserContentReachesAnySpan(t *testing.T) {
	const marker = "SECRET-MARKER-7f3a"
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "fan", Type: "map", ItemsExpression: []any{marker}, TemplateNode: "each"},
		{ID: "each", Type: "agent", AgentName: "worker"},
		{ID: "last", Type: "agent", AgentName: "agent_last", DependsOn: []string{"fan"}},
	}, OutputMapping: map[string]any{"out": marker}})
	tracing.SetContentCapture(false, 0)
	r.start(t, map[string]any{"prompt": marker})
	item := r.requests(t, "worker", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "fan", SubTaskID: item.ID, MapNodeID: "fan", ItemIndex: 0,
		Err: fmt.Errorf("agent echoed %s", marker), ErrKind: ErrorKindError})
	last := r.requests(t, "agent_last", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "last", SubTaskID: last.ID, Err: fmt.Errorf("failed on %s", marker), ErrKind: ErrorKindError})

	spans := r.exp.GetSpans()
	if len(spans) == 0 {
		t.Fatal("no spans exported")
	}
	for _, s := range spans {
		if strings.Contains(s.Status.Description, marker) {
			t.Errorf("span %q status carries user content: %q", s.Name, s.Status.Description)
		}
		for _, kv := range s.Attributes {
			if strings.Contains(kv.Value.String(), marker) {
				t.Errorf("span %q attribute %s carries user content", s.Name, kv.Key)
			}
		}
		for _, ev := range s.Events {
			for _, kv := range ev.Attributes {
				if strings.Contains(kv.Value.String(), marker) {
					t.Errorf("span %q event %q carries user content", s.Name, ev.Name)
				}
			}
		}
	}
}

func TestWorkflowTrace_NodeTimeoutIsRecordedAsTheNodesErrorType(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	req := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeTimeout{NodeID: "a", SubTaskID: req.ID})

	node := oneSpan(t, r.exp.GetSpans(), "sam.workflow.node a")
	if got := spanString(node, tracing.AttrErrorType); got != "node_timeout" {
		t.Errorf("node error.type = %q, want node_timeout", got)
	}
}

func TestWorkflowTrace_RetriedNodeKeepsOneSpanAndCountsAttempts(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a"),
		RetryStrategy: &RetryStrategy{Limit: 1, RetryPolicy: "Always"}})
	r.start(t, nil)
	first := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "a", SubTaskID: first.ID, Err: errors.New("flaky"), ErrKind: ErrorKindFailure})
	r.advance(t, &EventRetryDue{NodeID: "a"})
	reqs := r.requests(t, "agent_a", 2)
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: reqs[1].ID, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	node := oneSpan(t, spans, "sam.workflow.node a")
	if got := spanInt(node, tracing.AttrSAMWorkflowNodeAttempts); got != 2 {
		t.Errorf("node attempts = %d, want 2", got)
	}
	for _, req := range reqs {
		if got := publisherOfTraceParent(t, spans, req.TraceParent); got != node.SpanContext.SpanID().String() {
			t.Errorf("attempt %s traceparent span = %s, want the one node span %s", req.ID, got, node.SpanContext.SpanID())
		}
	}
	if node.Status.Code == codes.Error {
		t.Errorf("node span ended in error after a successful retry")
	}
}

func TestWorkflowTrace_CancelEndsTheRunAndOpenNodesCancelled(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	r.advance(t, &EventCancel{})

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow wf")
	if !spanBool(run, tracing.AttrSAMWorkflowCancelled) || run.Status.Code == codes.Error {
		t.Errorf("run cancelled = %v status = %v, want cancelled without error", spanBool(run, tracing.AttrSAMWorkflowCancelled), run.Status.Code)
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeCancelled) {
		t.Errorf("open node span not marked cancelled")
	}
}

func TestWorkflowTrace_WorkflowTimeoutIsAnError(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	r.advance(t, &EventWorkflowTimeout{})

	run := oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf")
	if run.Status.Code != codes.Error || spanString(run, tracing.AttrErrorType) != "workflow_timeout" {
		t.Errorf("run status = %v error.type = %q, want error workflow_timeout", run.Status.Code, spanString(run, tracing.AttrErrorType))
	}
}

func TestWorkflowTrace_InstanceStopHandsOpenSpansOff(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	exec := &WorkflowExecution{State: r.e.state, Context: r.e.execCtx, Executor: r.e}
	r.e.instance.executions[r.e.execCtx.TaskID] = exec

	req := r.requests(t, "agent_a", 1)[0]
	r.e.instance.handOffOpenTraces(false)
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: req.ID, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	if !spanBool(oneSpan(t, spans, "invoke_workflow wf"), tracing.AttrSAMWorkflowHandedOff) {
		t.Errorf("run span not marked handed_off, or a stopped instance opened another segment")
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeHandedOff) {
		t.Errorf("node span not marked handed_off")
	}
}

func TestWorkflowTrace_StopFailsAnInFlightRunAsInstanceStopped(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	exec := &WorkflowExecution{State: r.e.state, Context: r.e.execCtx, Executor: r.e}
	r.e.instance.executions[r.e.execCtx.TaskID] = exec

	if err := r.e.instance.Stop(t.Context()); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow wf")
	if run.Status.Code != codes.Error || spanString(run, tracing.AttrErrorType) != "instance_stopped" {
		t.Errorf("run status = %v error.type = %q, want error instance_stopped", run.Status.Code, spanString(run, tracing.AttrErrorType))
	}
	if spanBool(run, tracing.AttrSAMWorkflowCancelled) {
		t.Errorf("run marked cancelled on instance stop")
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeCancelled) {
		t.Errorf("open node span not marked cancelled")
	}
}

func TestWorkflowTrace_AnUnversionedWorkflowReportsTheSameVersionOnItsRunSpanAndCard(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.advance(t, &EventCancel{})

	run := oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf")
	if got := spanString(run, tracing.AttrGenAIAgentVersion); got != defaultWorkflowVersion {
		t.Errorf("run span version = %q, want %q", got, defaultWorkflowVersion)
	}
	if got := r.e.instance.BuildAgentCard().Version; got != defaultWorkflowVersion {
		t.Errorf("card version = %q, want %q", got, defaultWorkflowVersion)
	}
}

func startParkedWithCaller(t *testing.T, w *WorkflowInstance, taskID, traceparent string) string {
	t.Helper()
	var acks ackCounter
	req, msg := deliveredRequest(taskID, &acks, false)
	msg.UserProperties[a2a.PropTraceID] = traceTestSAMTraceID
	if traceparent != "" {
		msg.UserProperties[tracing.PropTraceParent] = traceparent
	}
	w.handleTaskRequest(t.Context(), *req, msg)
	w.wg.Wait()
	run, err := w.runStore().LiveRunForTask(t.Context(), w.cfg.Name, taskID)
	if err != nil || run == nil {
		t.Fatalf("live run of %s = %v, %v", taskID, run, err)
	}
	return run.ExecutionID
}

func TestWorkflowTrace_AParkedRunEndsItsSegmentPausedAndResumesAsASiblingLinkedToIt(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newDurableWaitWorkflow(t, map[string]any{"at": "{{cool.output.scheduled_for}}"}, timerNode())
	callerCtx, caller := tracing.Tracer().Start(tracing.WithSAMTraceID(context.Background(), traceTestSAMTraceID), "caller")
	caller.End()

	executionID := startParkedWithCaller(t, w, "task-trace-park", traceParentOf(callerCtx))
	first := oneSpan(t, exp.GetSpans(), "invoke_workflow wf")
	if !spanBool(first, tracing.AttrSAMWorkflowPaused) {
		t.Fatalf("first segment not marked paused: %v", first.Attributes)
	}
	if !spanBool(oneSpan(t, exp.GetSpans(), "sam.workflow.node cool"), tracing.AttrSAMWorkflowNodePaused) {
		t.Errorf("timer node span not marked paused when the run parked")
	}

	makeWakesDue(t, w, executionID)
	deliverWake(t, w, executionID, "m1")

	segments := spansNamed(exp.GetSpans(), "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want 2", len(segments))
	}
	resumed := segments[1]
	if got := spanString(resumed, tracing.AttrMessagingSystem); got != "" {
		t.Errorf("resumed segment %s = %q, want messaging attributes only on the run the request started", tracing.AttrMessagingSystem, got)
	}
	if !spanBool(resumed, tracing.AttrSAMWorkflowResumed) || spanString(resumed, tracing.AttrSAMWorkflowResumeReason) != "timer" {
		t.Errorf("second segment resumed=%v reason=%q, want resumed by timer", spanBool(resumed, tracing.AttrSAMWorkflowResumed),
			spanString(resumed, tracing.AttrSAMWorkflowResumeReason))
	}
	if resumed.Parent.SpanID() != caller.SpanContext().SpanID() || first.Parent.SpanID() != caller.SpanContext().SpanID() {
		t.Errorf("segment parents = %s and %s, want both the caller %s", first.Parent.SpanID(), resumed.Parent.SpanID(), caller.SpanContext().SpanID())
	}
	if len(resumed.Links) != 1 || resumed.Links[0].SpanContext.SpanID() != first.SpanContext.SpanID() {
		t.Errorf("resumed segment links = %v, want one link to the first segment %s", resumed.Links, first.SpanContext.SpanID())
	}
	if resumed.Status.Code == codes.Error {
		t.Errorf("resumed segment ended in error: %s", resumed.Status.Description)
	}
	timers := spansNamed(exp.GetSpans(), "sam.workflow.node cool")
	if len(timers) != 2 {
		t.Fatalf("got %d timer node spans, want the paused one and the one that records its completion", len(timers))
	}
	assertParent(t, timers[1], resumed)
	if !spanBool(timers[1], tracing.AttrSAMWorkflowNodeResumed) {
		t.Errorf("the timer node span in the resumed segment is not marked resumed")
	}
}

func TestWorkflowTrace_WithoutACallerAResumedSegmentIsParentedToTheFirst(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newDurableWaitWorkflow(t, map[string]any{"at": "{{cool.output.scheduled_for}}"}, timerNode())

	executionID := startParkedWithCaller(t, w, "task-trace-park-root", "")
	makeWakesDue(t, w, executionID)
	deliverWake(t, w, executionID, "m1")

	segments := spansNamed(exp.GetSpans(), "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want 2", len(segments))
	}
	if segments[0].Parent.IsValid() {
		t.Errorf("first segment has a parent; with no caller it is the root")
	}
	if segments[1].Parent.SpanID() != segments[0].SpanContext.SpanID() {
		t.Errorf("resumed segment parent = %s, want the first segment %s so the run keeps one root",
			segments[1].Parent.SpanID(), segments[0].SpanContext.SpanID())
	}
	if segments[0].SpanContext.TraceID() != segments[1].SpanContext.TraceID() {
		t.Errorf("segments are in different traces")
	}
}

func TestWorkflowTrace_ARefusedRequestRecordsARejectedRunSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newDurableWaitWorkflow(t, nil, timerNode())
	w.executionsMu.Lock()
	w.stopping = true
	w.executionsMu.Unlock()
	var acks ackCounter
	req, msg := deliveredRequest("task-trace-refused", &acks, false)
	w.handleTaskRequest(t.Context(), *req, msg)

	run := oneSpan(t, exp.GetSpans(), "invoke_workflow wf")
	if run.Status.Code != codes.Error || spanString(run, tracing.AttrErrorType) != errorTypeWorkflowRejected {
		t.Errorf("refused run status = %v error.type = %q, want error %s", run.Status.Code, spanString(run, tracing.AttrErrorType), errorTypeWorkflowRejected)
	}
}

func TestWorkflowTrace_ExitHandlerIsFlaggedAndAStragglerDuringTheExitChainStillEnds(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", FailFast: true, OnExit: &ExitHandler{Always: "cleanup"}, Nodes: []*NodeConfig{
		{ID: "a", Type: "agent", AgentName: "agent_a"},
		{ID: "b", Type: "agent", AgentName: "agent_b"},
		{ID: "cleanup", Type: "agent", AgentName: "agent_cleanup"},
	}})
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	b := r.requests(t, "agent_b", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "a", SubTaskID: a.ID, Err: errors.New("no"), ErrKind: ErrorKindFailure})
	cleanup := r.requests(t, "agent_cleanup", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "b", SubTaskID: b.ID, Output: map[string]any{}})
	r.advance(t, &EventNodeComplete{NodeID: "cleanup", SubTaskID: cleanup.ID, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow wf")
	exitSpan := oneSpan(t, spans, "sam.workflow.node cleanup")
	assertParent(t, exitSpan, run)
	if !spanBool(exitSpan, tracing.AttrSAMWorkflowNodeExitHandler) {
		t.Errorf("on_exit node span not flagged exit_handler")
	}
	if got := publisherOfTraceParent(t, spans, cleanup.TraceParent); got != exitSpan.SpanContext.SpanID().String() {
		t.Errorf("exit handler request traceparent span = %s, want its node span", got)
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node b"), tracing.AttrSAMWorkflowNodeCancelled) {
		t.Errorf("node b, whose answer arrived during the exit chain, is not marked cancelled")
	}
	if run.Status.Code != codes.Error {
		t.Errorf("run status = %v, want error after the fail-fast failure", run.Status.Code)
	}
}

func TestWorkflowTrace_EmptyMapEndsItsNodeSpanWithNoItems(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "fan", Type: "map", ItemsExpression: []any{}, TemplateNode: "each"},
		{ID: "each", Type: "agent", AgentName: "worker"},
	}})
	r.start(t, nil)

	spans := r.exp.GetSpans()
	mapNode := oneSpan(t, spans, "sam.workflow.node fan")
	assertParent(t, mapNode, oneSpan(t, spans, "invoke_workflow wf"))
	if n := len(spansNamed(spans, "sam.workflow.map_item fan")); n != 0 {
		t.Errorf("an empty map produced %d item spans", n)
	}
}

func withTool(t *testing.T, r *tracedRun) {
	t.Helper()
	ts := tool.NewSet()
	if err := ts.Register(newApprovalArgTool()); err != nil {
		t.Fatalf("register: %v", err)
	}
	r.e.instance.tools = ts
}

func TestWorkflowTrace_ToolCallsNestAsExecuteToolUnderTheirNodeOrItem(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "direct", Type: "tool", ToolName: "gated_call"},
		{ID: "fan", Type: "map", ItemsExpression: []any{"x", "y"}, TemplateNode: "each"},
		{ID: "each", Type: "tool", ToolName: "gated_call"},
	}})
	withTool(t, r)
	r.start(t, nil)
	r.e.instance.wg.Wait()

	spans := r.exp.GetSpans()
	calls := spansNamed(spans, "execute_tool gated_call")
	if len(calls) != 3 {
		t.Fatalf("got %d execute_tool spans, want 3", len(calls))
	}
	byID := map[trace.SpanID]tracetest.SpanStub{}
	for _, s := range spans {
		byID[s.SpanContext.SpanID()] = s
	}
	parents := map[string]int{}
	for _, c := range calls {
		parents[byID[c.Parent.SpanID()].Name]++
		if got := spanString(c, tracing.AttrGenAIOperationName); got != tracing.OperationExecuteTool {
			t.Errorf("tool span gen_ai.operation.name = %q", got)
		}
		if spanString(c, tracing.AttrGenAIToolCallID) == "" {
			t.Errorf("tool span has no gen_ai.tool.call.id")
		}
	}
	if parents["sam.workflow.node direct"] != 1 || parents["sam.workflow.map_item fan"] != 2 {
		t.Errorf("tool span parents = %v, want 1 under the direct node and 2 under map items", parents)
	}
	run := oneSpan(t, spans, "invoke_workflow wf")
	if run.Status.Code == codes.Error {
		t.Errorf("run ended in error %q", run.Status.Description)
	}
}

func TestWorkflowTrace_ToolSpanCarriesTheCategoryTheWorkflowRecordedForTheTool(t *testing.T) {
	tests := []struct {
		name       string
		provenance *toolinit.Provenance
		want       string
	}{
		{"classified tool", &toolinit.Provenance{Category: taxonomy.ToolCategoryConnector}, taxonomy.ToolCategoryConnector},
		{"unclassified tool", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
				{ID: "call", Type: "tool", ToolName: "gated_call"},
			}})
			withTool(t, r)
			if tc.provenance != nil {
				r.e.instance.recordToolProvenance("gated_call", *tc.provenance)
			}
			r.start(t, nil)
			r.e.instance.wg.Wait()

			got, ok := spanAttr(oneSpan(t, r.exp.GetSpans(), "execute_tool gated_call"), tracing.AttrSAMToolCategory)
			if ok != (tc.want != "") || got.AsString() != tc.want {
				t.Errorf("sam.tool.category = %q (set %v), want %q", got.AsString(), ok, tc.want)
			}
		})
	}
}

func TestWorkflowTrace_AnUnknownToolIsAnErroredUnknownToolSpanWithCaptureOff(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "call", Type: "tool", ToolName: "secret_tool_name"},
	}})
	withTool(t, r)
	tracing.SetContentCapture(false, 0)
	r.start(t, nil)
	r.e.instance.wg.Wait()

	spans := r.exp.GetSpans()
	call := oneSpan(t, spans, "execute_tool unknown_tool")
	if call.Status.Code != codes.Error {
		t.Errorf("unknown tool span status = %v, want error", call.Status.Code)
	}
	if got := spanString(call, tracing.AttrErrorType); got != tool.ErrorCodeDispatchError {
		t.Errorf("unknown tool span error.type = %q, want %q", got, tool.ErrorCodeDispatchError)
	}
	assertParent(t, call, oneSpan(t, spans, "sam.workflow.node call"))
}

func TestWorkflowTrace_ARefusalBeforeDispatchIsAToolSpanWithADispatchErrorType(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "call", Type: "tool", ToolName: "gated_call", Input: map[string]any{"not_a_parameter": "x"}},
	}})
	withTool(t, r)
	r.start(t, nil)
	r.e.instance.wg.Wait()

	call := oneSpan(t, r.exp.GetSpans(), "execute_tool gated_call")
	if call.Status.Code != codes.Error {
		t.Errorf("refused tool span status = %v, want error", call.Status.Code)
	}
	if got := spanString(call, tracing.AttrErrorType); got != tool.ErrorCodeDispatchError {
		t.Errorf("refused tool span error.type = %q, want %q", got, tool.ErrorCodeDispatchError)
	}
}

type pendingTool struct{ *schemaTool }

func (pendingTool) Execute(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
	return tool.Pending("waiting"), nil
}

func TestWorkflowTrace_APendingResultThatCannotPauseIsAToolSpanInError(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "call", Type: "tool", ToolName: "pending_call"},
	}})
	ts := tool.NewSet()
	if err := ts.Register(pendingTool{&schemaTool{name: "pending_call"}}); err != nil {
		t.Fatalf("register: %v", err)
	}
	r.e.instance.tools = ts
	r.start(t, nil)
	r.e.instance.wg.Wait()

	call := oneSpan(t, r.exp.GetSpans(), "execute_tool pending_call")
	if call.Status.Code != codes.Error {
		t.Errorf("pending tool span status = %v, want error", call.Status.Code)
	}
	got := spanString(call, tracing.AttrErrorType)
	if got != taxonomy.ErrorCodePendingNotSupported || !tool.IsKnownErrorCode(got) {
		t.Errorf("pending tool span error.type = %q, want known code %q", got, taxonomy.ErrorCodePendingNotSupported)
	}
}

func TestWorkflowTrace_AnApprovedToolRunsUnderAResumedNodeInTheResumedSegment(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newHILWorkflow(t, gatedCallNode())
	const taskID = "task-trace-approval"
	startParkedWithCaller(t, w, taskID, "")
	if n := len(spansNamed(exp.GetSpans(), "execute_tool gated_call")); n != 0 {
		t.Fatalf("%d tool spans before approval; the gate holds the call until someone approves", n)
	}
	first := oneSpan(t, exp.GetSpans(), "invoke_workflow wf")
	if !spanBool(first, tracing.AttrSAMWorkflowPaused) {
		t.Fatalf("first segment not paused at the approval gate")
	}

	w.answer(t.Context(), onlyPausedRow(t, w, taskID).RequestID, "resumed", "answered", map[string]any{"approved": true})
	w.wg.Wait()

	spans := exp.GetSpans()
	segments := spansNamed(spans, "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want 2", len(segments))
	}
	resumed := segments[1]
	if got := spanString(resumed, tracing.AttrSAMWorkflowResumeReason); got != "hil_answer" {
		t.Errorf("resume_reason = %q, want hil_answer", got)
	}
	nodes := spansNamed(spans, "sam.workflow.node call_gated")
	if len(nodes) != 2 {
		t.Fatalf("got %d node spans for the gated call, want one per segment", len(nodes))
	}
	resumedNode := nodes[1]
	assertParent(t, resumedNode, resumed)
	if !spanBool(nodes[0], tracing.AttrSAMWorkflowNodePaused) || !spanBool(resumedNode, tracing.AttrSAMWorkflowNodeResumed) {
		t.Errorf("node spans paused=%v resumed=%v, want the first paused and the second resumed",
			spanBool(nodes[0], tracing.AttrSAMWorkflowNodePaused), spanBool(resumedNode, tracing.AttrSAMWorkflowNodeResumed))
	}
	assertParent(t, oneSpan(t, spans, "execute_tool gated_call"), resumedNode)
}

func TestWorkflowTrace_ADeniedApprovalFailsAResumedNodeSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newHILWorkflow(t, gatedCallNode())
	const taskID = "task-trace-denied"
	startParkedWithCaller(t, w, taskID, "")

	w.answer(t.Context(), onlyPausedRow(t, w, taskID).RequestID, "resumed", "answered", map[string]any{"approved": false})
	w.wg.Wait()

	spans := exp.GetSpans()
	segments := spansNamed(spans, "invoke_workflow wf")
	nodes := spansNamed(spans, "sam.workflow.node call_gated")
	if len(segments) != 2 || len(nodes) != 2 {
		t.Fatalf("segments/node spans = %d/%d, want 2/2", len(segments), len(nodes))
	}
	assertParent(t, nodes[1], segments[1])
	if nodes[1].Status.Code != codes.Error || !spanBool(nodes[1], tracing.AttrSAMWorkflowNodeResumed) {
		t.Errorf("resumed node span status = %v resumed = %v, want an error on a resumed span", nodes[1].Status.Code,
			spanBool(nodes[1], tracing.AttrSAMWorkflowNodeResumed))
	}
	if n := len(spansNamed(spans, "execute_tool gated_call")); n != 0 {
		t.Errorf("a denied call produced %d tool spans; the tool never ran", n)
	}
}

func TestWorkflowTrace_ARunLostToAnotherCopyHandsItsSpansOff(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)

	r.e.mu.Lock()
	r.e.loseRunLocked("test")
	r.e.mu.Unlock()

	spans := r.exp.GetSpans()
	if !spanBool(oneSpan(t, spans, "invoke_workflow wf"), tracing.AttrSAMWorkflowHandedOff) {
		t.Errorf("run span not marked handed_off when another copy took the run")
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeHandedOff) {
		t.Errorf("node span not marked handed_off when another copy took the run")
	}
}

func TestWorkflowTrace_StopForReplaceHandsOffARunStillWaitingOnAnAgent(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	r.e.instance.executions[r.e.execCtx.TaskID] = &WorkflowExecution{State: r.e.state, Context: r.e.execCtx, Executor: r.e}

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := r.e.instance.StopForReplace(ctx); err != nil {
		t.Fatal(err)
	}

	if !spanBool(oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf"), tracing.AttrSAMWorkflowHandedOff) {
		t.Errorf("run span not marked handed_off when the instance stopped for replacement")
	}
}

func workflowEventTypeNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list the package files: %v", err)
	}
	fset := token.NewFileSet()
	var names []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "isWorkflowEvent" {
				continue
			}
			recv := fn.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if ident, ok := recv.(*ast.Ident); ok {
				names = append(names, ident.Name)
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestResumeReasonOf_NamesEveryWorkflowEventTheRunCanContinueOn(t *testing.T) {
	t.Parallel()
	rows := []struct {
		event  Event
		reason string
	}{
		{&EventRestore{}, "restore"},
		{&EventStart{}, "other"},
		{&EventNodeComplete{}, "node_result"},
		{&EventNodeFailed{}, "node_result"},
		{&EventNodePaused{}, "node_paused"},
		{&EventNodeApproved{}, "hil_answer"},
		{&EventRetryDue{}, "retry"},
		{&EventNodeTimeout{}, "node_timeout"},
		{&EventWorkflowTimeout{}, "deadline"},
		{&EventCancel{}, "cancel"},
		{&EventInstanceStopping{}, "instance_stopping"},
		{&EventDefinitionChanged{}, "definition_changed"},
		{&EventUndeployed{}, "undeployed"},
		{&EventWake{}, "timer"},
		{&EventLoopDelayElapsed{}, "timer"},
		{&EventSignal{}, "wait_signal"},
		{&eventSettle{}, "other"},
	}
	covered := make(map[string]bool, len(rows))
	for _, row := range rows {
		name := reflect.TypeOf(row.event).Elem().Name()
		covered[name] = true
		if got := resumeReasonOf(row.event); got != row.reason {
			t.Errorf("resumeReasonOf(%s) = %q, want %q", name, got, row.reason)
		}
	}
	if declared, listed := workflowEventTypeNames(t), slices.Sorted(maps.Keys(covered)); !slices.Equal(declared, listed) {
		t.Errorf("workflow event types declared = %v, listed here = %v; give every new event type its resume reason and a row", declared, listed)
	}
}

func spanWithIndex(t *testing.T, spans tracetest.SpanStubs, name, key string, index int64) tracetest.SpanStub {
	t.Helper()
	for _, s := range spansNamed(spans, name) {
		if spanInt(s, key) == index {
			return s
		}
	}
	t.Fatalf("no %q span with %s=%d", name, key, index)
	return tracetest.SpanStub{}
}

func loopOfWorker(maxIterations int) []*NodeConfig {
	return []*NodeConfig{
		{ID: "again", Type: "loop", BodyNode: "body", Condition: "1 == 1", MaxIterations: maxIterations},
		{ID: "body", Type: "agent", AgentName: "worker"},
	}
}

func mapOfWorker(items ...any) []*NodeConfig {
	return []*NodeConfig{
		{ID: "fan", Type: "map", ItemsExpression: items, TemplateNode: "each"},
		{ID: "each", Type: "agent", AgentName: "worker"},
	}
}

func registerExecution(r *tracedRun) {
	exec := &WorkflowExecution{State: r.e.state, Context: r.e.execCtx, Executor: r.e}
	r.e.instance.executions[r.e.execCtx.TaskID] = exec
	r.e.instance.executionsByID[r.e.state.ExecutionID] = exec
}

func TestWorkflowTrace_ATimeoutNamesTheStepThatTimedOut(t *testing.T) {
	tests := []struct {
		name     string
		nodes    []*NodeConfig
		mapNode  string
		loopNode string
		wantSpan string
	}{
		{name: "map item", nodes: mapOfWorker("x"), mapNode: "fan", wantSpan: "sam.workflow.map_item fan"},
		{name: "loop pass", nodes: loopOfWorker(3), loopNode: "again", wantSpan: "sam.workflow.loop_iteration again"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: tc.nodes})
			r.start(t, nil)
			req := r.requests(t, "worker", 1)[0]
			r.advance(t, &EventNodeTimeout{NodeID: tc.mapNode + tc.loopNode, SubTaskID: req.ID, MapNodeID: tc.mapNode, LoopNodeID: tc.loopNode})

			if got := spanString(oneSpan(t, r.exp.GetSpans(), tc.wantSpan), tracing.AttrErrorType); got != errorTypeNodeTimeout {
				t.Errorf("%s error.type = %q, want %q", tc.wantSpan, got, errorTypeNodeTimeout)
			}
		})
	}
}

func TestWorkflowTrace_AnExitHandlerTimedOutDuringTheExitChainIsANodeTimeout(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", FailFast: true, OnExit: &ExitHandler{Always: "cleanup"}, Nodes: []*NodeConfig{
		{ID: "a", Type: "agent", AgentName: "agent_a"},
		{ID: "cleanup", Type: "agent", AgentName: "agent_cleanup"},
	}})
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "a", SubTaskID: a.ID, Err: errors.New("no"), ErrKind: ErrorKindFailure})
	cleanup := r.requests(t, "agent_cleanup", 1)[0]
	r.advance(t, &EventNodeTimeout{NodeID: "cleanup", SubTaskID: cleanup.ID})

	if got := spanString(oneSpan(t, r.exp.GetSpans(), "sam.workflow.node cleanup"), tracing.AttrErrorType); got != errorTypeNodeTimeout {
		t.Errorf("exit handler error.type = %q, want %q", got, errorTypeNodeTimeout)
	}
}

func TestWorkflowTrace_ATimeoutOfAFinishedLoopPassLeavesTheNextPasssErrorTypeAlone(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: loopOfWorker(3)})
	r.start(t, nil)
	first := r.requests(t, "worker", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "again", SubTaskID: first.ID, LoopNodeID: "again", Output: map[string]any{}})
	second := r.requests(t, "worker", 2)[1]
	r.advance(t, &EventNodeTimeout{NodeID: "again", SubTaskID: first.ID, LoopNodeID: "again"})
	r.advance(t, &EventNodeFailed{NodeID: "again", SubTaskID: second.ID, LoopNodeID: "again", Err: errors.New("no"), ErrKind: ErrorKindFailure})

	pass := spanWithIndex(t, r.exp.GetSpans(), "sam.workflow.loop_iteration again", tracing.AttrSAMWorkflowLoopIteration, 1)
	if got := spanString(pass, tracing.AttrErrorType); got != errorTypeNodeFailed {
		t.Errorf("second pass error.type = %q, want %q", got, errorTypeNodeFailed)
	}
}

func TestWorkflowTrace_ATimeoutOfASupersededMapAttemptLeavesTheCurrentAttemptsErrorTypeAlone(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: mapOfWorker("x")})
	r.start(t, nil)
	req := r.requests(t, "worker", 1)[0]
	r.advance(t, &EventNodeTimeout{NodeID: "fan", SubTaskID: "superseded-attempt", MapNodeID: "fan", ItemIndex: 0})
	r.advance(t, &EventNodeFailed{NodeID: "fan", SubTaskID: req.ID, MapNodeID: "fan", ItemIndex: 0, Err: errors.New("no"), ErrKind: ErrorKindFailure})

	if got := spanString(oneSpan(t, r.exp.GetSpans(), "sam.workflow.map_item fan"), tracing.AttrErrorType); got != errorTypeNodeFailed {
		t.Errorf("map item error.type = %q, want %q", got, errorTypeNodeFailed)
	}
}

func TestWorkflowTrace_LoopPassSpansStopAtTheCapAndCountThePassInProgress(t *testing.T) {
	const passes = itemSpanLimit + 2
	tests := []struct {
		name     string
		failLast bool
	}{
		{name: "every pass completes"},
		{name: "the last pass fails", failLast: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: loopOfWorker(passes)})
			r.start(t, nil)
			for i := 1; i <= passes; i++ {
				req := r.requests(t, "worker", i)[i-1]
				if tc.failLast && i == passes {
					r.advance(t, &EventNodeFailed{NodeID: "again", SubTaskID: req.ID, LoopNodeID: "again", Err: errors.New("no"), ErrKind: ErrorKindFailure})
					continue
				}
				r.advance(t, &EventNodeComplete{NodeID: "again", SubTaskID: req.ID, LoopNodeID: "again", Output: map[string]any{}})
			}

			spans := r.exp.GetSpans()
			loop := oneSpan(t, spans, "sam.workflow.node again")
			if got := len(spansNamed(spans, "sam.workflow.loop_iteration again")); got != itemSpanLimit {
				t.Errorf("got %d loop iteration spans, want the cap %d", got, itemSpanLimit)
			}
			if got := spanInt(loop, tracing.AttrSAMWorkflowLoopIterations); got != passes {
				t.Errorf("loop iterations = %d, want %d", got, passes)
			}
			if got := spanInt(loop, tracing.AttrSAMWorkflowLoopOmitted); got != passes-itemSpanLimit {
				t.Errorf("iteration_spans_omitted = %d, want %d", got, passes-itemSpanLimit)
			}
		})
	}
}

func TestWorkflowTrace_ARunThatKeepsGoingAfterTheProcessExitHandOffOpensAResumedSegment(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a", "b")})
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	registerExecution(r)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()
	if err := r.e.instance.StopForProcessExit(ctx); err != nil {
		t.Fatalf("StopForProcessExit() with an expired drain budget error = %v", err)
	}

	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: a.ID, Output: map[string]any{}})
	b := r.requests(t, "agent_b", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "b", SubTaskID: b.ID, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	segments := spansNamed(spans, "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want the handed-off one and the one that finished the run", len(segments))
	}
	if !spanBool(segments[0], tracing.AttrSAMWorkflowHandedOff) {
		t.Errorf("first segment not marked handed_off at process exit")
	}
	resumed := segments[1]
	if !spanBool(resumed, tracing.AttrSAMWorkflowResumed) || spanString(resumed, tracing.AttrSAMWorkflowResumeReason) != "node_result" {
		t.Errorf("second segment resumed=%v reason=%q, want resumed by node_result", spanBool(resumed, tracing.AttrSAMWorkflowResumed),
			spanString(resumed, tracing.AttrSAMWorkflowResumeReason))
	}
	if spanBool(resumed, tracing.AttrSAMWorkflowHandedOff) || resumed.Status.Code == codes.Error {
		t.Errorf("second segment handed_off=%v status=%v, want it to finish the run", spanBool(resumed, tracing.AttrSAMWorkflowHandedOff), resumed.Status.Code)
	}
	assertParent(t, oneSpan(t, spans, "sam.workflow.node b"), resumed)
}

func TestWorkflowTrace_EvictingARunStillWaitingOnAnAgentHandsItsSpansOff(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	registerExecution(r)

	r.e.instance.evictParked(r.e)

	spans := r.exp.GetSpans()
	if !spanBool(oneSpan(t, spans, "invoke_workflow wf"), tracing.AttrSAMWorkflowHandedOff) {
		t.Errorf("run span not marked handed_off when its copy was evicted")
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeHandedOff) {
		t.Errorf("node span not marked handed_off when its copy was evicted")
	}
}

func TestWorkflowTrace_AHandOffRacingANodeResultLeavesTheRunFinishedInItsLastSegment(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	req := r.requests(t, "agent_a", 1)[0]
	registerExecution(r)

	done := make(chan error, 1)
	go func() {
		done <- r.e.Advance(r.e.execCtx.Ctx, &EventNodeComplete{NodeID: "a", SubTaskID: req.ID, Output: map[string]any{}})
	}()
	r.e.instance.handOffOpenTraces(true)
	if err := <-done; err != nil {
		t.Fatalf("Advance(EventNodeComplete a) during the hand-off error = %v", err)
	}

	segments := spansNamed(r.exp.GetSpans(), "invoke_workflow wf")
	last := segments[len(segments)-1]
	if spanBool(last, tracing.AttrSAMWorkflowHandedOff) || last.Status.Code == codes.Error {
		t.Errorf("last of %d segments handed_off=%v status=%v, want it to finish the run", len(segments),
			spanBool(last, tracing.AttrSAMWorkflowHandedOff), last.Status.Code)
	}
}

func TestWorkflowTrace_AHandOffMarksAnOpenStepSpanHandedOff(t *testing.T) {
	tests := []struct {
		name     string
		nodes    []*NodeConfig
		wantSpan string
	}{
		{name: "map item", nodes: mapOfWorker("x"), wantSpan: "sam.workflow.map_item fan"},
		{name: "loop pass", nodes: loopOfWorker(3), wantSpan: "sam.workflow.loop_iteration again"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: tc.nodes})
			r.start(t, nil)
			r.requests(t, "worker", 1)
			registerExecution(r)

			r.e.instance.handOffOpenTraces(false)

			if !spanBool(oneSpan(t, r.exp.GetSpans(), tc.wantSpan), tracing.AttrSAMWorkflowNodeHandedOff) {
				t.Errorf("%s not marked handed_off", tc.wantSpan)
			}
		})
	}
}

func TestWorkflowTrace_AFailedNodesDependentsCountAsSkippedButTheFailedNodeDoesNot(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a", "b")})
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeFailed{NodeID: "a", SubTaskID: a.ID, Err: errors.New("no"), ErrKind: ErrorKindFailure})

	if got := spanInt(oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf"), tracing.AttrSAMWorkflowNodesSkipped); got != 1 {
		t.Errorf("run nodes_skipped = %d, want 1 (b, which never started)", got)
	}
}

func TestWorkflowTrace_ALoopPassWhosePublishFailedEndsAsPublishFailed(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: loopOfWorker(3)})
	workerTopic := a2a.AgentRequestTopic("ns", "worker")
	r.brk.publishHook = func(topic string) error {
		if topic == workerTopic {
			return errors.New("broker down")
		}
		return nil
	}
	r.start(t, nil)

	if got := spanString(oneSpan(t, r.exp.GetSpans(), "sam.workflow.loop_iteration again"), tracing.AttrErrorType); got != errorTypePublishFailed {
		t.Errorf("loop pass error.type = %q, want %q", got, errorTypePublishFailed)
	}
}

func TestWorkflowTrace_AToolWhoseInputCannotBeResolvedIsAToolSpanWithADispatchErrorType(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{
		{ID: "a", Type: "agent", AgentName: "agent_a"},
		{ID: "call", Type: "tool", ToolName: "gated_call", DependsOn: []string{"a"}, Input: map[string]any{"url": "see {{a.output.missing_field}}"}},
	}})
	withTool(t, r)
	r.start(t, nil)
	a := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: a.ID, Output: map[string]any{"text": "done"}})
	r.e.instance.wg.Wait()

	spans := r.exp.GetSpans()
	call := oneSpan(t, spans, "execute_tool gated_call")
	if call.Status.Code != codes.Error || spanString(call, tracing.AttrErrorType) != tool.ErrorCodeDispatchError {
		t.Errorf("refused tool span status = %v error.type = %q, want error %s", call.Status.Code, spanString(call, tracing.AttrErrorType), tool.ErrorCodeDispatchError)
	}
	assertParent(t, call, oneSpan(t, spans, "sam.workflow.node call"))
}

func TestWorkflowTrace_APanickingToolEndsItsSpanInError(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: []*NodeConfig{{ID: "boom_node", Type: "tool", ToolName: "boom"}}})
	ts := tool.NewSet()
	if err := ts.Register(panickingTool{&schemaTool{name: "boom", authored: true}}); err != nil {
		t.Fatalf("register: %v", err)
	}
	r.e.instance.tools = ts
	r.start(t, nil)
	r.e.instance.wg.Wait()

	call := oneSpan(t, r.exp.GetSpans(), "execute_tool boom")
	if call.Status.Code != codes.Error || !strings.Contains(call.Status.Description, "panicked") {
		t.Errorf("panicking tool span status = %v %q, want an error naming the panic", call.Status.Code, call.Status.Description)
	}
	if got := spanString(call, tracing.AttrErrorType); got != taxonomy.DispatchClassInternal {
		t.Errorf("panicking tool span error.type = %q, want %q", got, taxonomy.DispatchClassInternal)
	}
}

type questionTool struct{ *schemaTool }

func (questionTool) Execute(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
	return &tool.Result{Status: tool.StatusPending, Data: map[string]any{
		"hil_request_id": "req-question", "surface": map[string]any{"surfaceId": "s"},
	}}, nil
}

func TestWorkflowTrace_AToolThatAsksAPersonEndsItsSpanAwaitingApprovalUnderThePausedNode(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newHILWorkflow(t, &NodeConfig{ID: "ask_node", Type: "tool", ToolName: "ask"})
	if err := w.tools.Register(questionTool{&schemaTool{name: "ask"}}); err != nil {
		t.Fatalf("register: %v", err)
	}
	startParkedWithCaller(t, w, "task-trace-question", "")

	spans := exp.GetSpans()
	call := oneSpan(t, spans, "execute_tool ask")
	if !spanBool(call, tracing.AttrSAMToolAwaitingApproval) || call.Status.Code != codes.Unset {
		t.Errorf("tool span awaiting_approval=%v status=%v, want awaiting approval with an unset status",
			spanBool(call, tracing.AttrSAMToolAwaitingApproval), call.Status.Code)
	}
	node := oneSpan(t, spans, "sam.workflow.node ask_node")
	assertParent(t, call, node)
	if !spanBool(node, tracing.AttrSAMWorkflowNodePaused) {
		t.Errorf("the node span holding the question is not marked paused")
	}
}

func TestWorkflowTrace_AnApprovedMapItemGetsAResumedItemSpanInTheResumedSegment(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newHILWorkflow(t, &NodeConfig{ID: "fan", Type: "map", ItemsExpression: []any{"x"}, TemplateNode: "call_gated"}, gatedCallNode())
	const taskID = "task-trace-map-approval"
	startParkedWithCaller(t, w, taskID, "")
	firstItem := oneSpan(t, exp.GetSpans(), "sam.workflow.map_item fan")
	if !spanBool(firstItem, tracing.AttrSAMWorkflowNodePaused) {
		t.Errorf("map item span not marked paused when the run parked at the approval gate")
	}

	w.answer(t.Context(), onlyPausedRow(t, w, taskID).RequestID, "resumed", "answered", map[string]any{"approved": true})
	w.wg.Wait()

	spans := exp.GetSpans()
	segments := spansNamed(spans, "invoke_workflow wf")
	mapNodes := spansNamed(spans, "sam.workflow.node fan")
	items := spansNamed(spans, "sam.workflow.map_item fan")
	if len(segments) != 2 || len(mapNodes) != 2 || len(items) != 2 {
		t.Fatalf("segments/map node spans/item spans = %d/%d/%d, want 2/2/2", len(segments), len(mapNodes), len(items))
	}
	assertParent(t, mapNodes[1], segments[1])
	assertParent(t, items[1], mapNodes[1])
	if !spanBool(items[1], tracing.AttrSAMWorkflowNodeResumed) {
		t.Errorf("map item span in the resumed segment is not marked resumed")
	}
	assertParent(t, oneSpan(t, spans, "execute_tool gated_call"), items[1])
}

func TestWorkflowTrace_EverySegmentOfARunThatParksTwiceLinksToTheFirst(t *testing.T) {
	exp := tracingtest.Install(t)
	second := &NodeConfig{ID: "cool2", Type: NodeTypeTimer, WaitDuration: time.Hour, DependsOn: []string{"cool"}}
	w, _ := newDurableWaitWorkflow(t, nil, timerNode(), second)

	executionID := startParkedWithCaller(t, w, "task-trace-repark", "")
	makeWakesDue(t, w, executionID)
	deliverWake(t, w, executionID, "m1")
	makeWakesDue(t, w, executionID)
	deliverWake(t, w, executionID, "m2")

	segments := spansNamed(exp.GetSpans(), "invoke_workflow wf")
	if len(segments) != 3 {
		t.Fatalf("got %d run segments, want 3", len(segments))
	}
	first, third := segments[0].SpanContext.SpanID(), segments[2]
	if third.Parent.SpanID() != first {
		t.Errorf("third segment parent = %s, want the first segment %s", third.Parent.SpanID(), first)
	}
	if len(third.Links) != 1 || third.Links[0].SpanContext.SpanID() != first {
		t.Errorf("third segment links = %v, want one link to the first segment %s", third.Links, first)
	}
}

func TestWorkflowTrace_ASignalResumesTheRunWithTheWaitSignalReason(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newDurableWaitWorkflow(t, nil, waitNode(0))
	const taskID = "task-trace-signal"
	startParkedWithCaller(t, w, taskID, "")

	w.answer(t.Context(), "signal:"+taskID+":paid", "", "received", map[string]any{"payer": "payer-1"})
	w.wg.Wait()

	segments := spansNamed(exp.GetSpans(), "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want 2", len(segments))
	}
	if got := spanString(segments[1], tracing.AttrSAMWorkflowResumeReason); got != "wait_signal" {
		t.Errorf("resume_reason = %q, want wait_signal", got)
	}
}

func TestWorkflowTrace_ARedeliveredRequestRestoresTheRunWithTheRestoreReason(t *testing.T) {
	exp := tracingtest.Install(t)
	first, firstTool := newHILWorkflow(t, gatedCallNode())
	first.hilToolConfigs = nil
	first.tools.SetHILConfigs(nil)
	first.checkpointRepo = wfstore.NewRunRepo(first.pausedDB)
	firstTool.block = make(chan struct{})
	t.Cleanup(func() { close(firstTool.block) })
	firstCtx, killFirst := context.WithCancel(t.Context())
	first.ctx = firstCtx
	const taskID = "task-trace-restore"
	var firstAcks, secondAcks ackCounter
	req, msg := deliveredRequest(taskID, &firstAcks, false)
	first.handleTaskRequest(t.Context(), *req, msg)
	firstTool.waitUntilRunning(t)
	first.processStopping.Store(true)
	killFirst()

	second, _ := newHILWorkflow(t, gatedCallNode())
	second.hilToolConfigs = nil
	second.tools.SetHILConfigs(nil)
	second.pausedDB, second.pausedRepo = first.pausedDB, first.pausedRepo
	second.checkpointRepo = first.checkpointRepo
	req, msg = deliveredRequest(taskID, &secondAcks, true)
	second.handleTaskRequest(t.Context(), *req, msg)
	second.wg.Wait()

	run := oneSpan(t, exp.GetSpans(), "invoke_workflow wf")
	if !spanBool(run, tracing.AttrSAMWorkflowResumed) || spanString(run, tracing.AttrSAMWorkflowResumeReason) != "restore" {
		t.Errorf("restored segment resumed=%v reason=%q, want resumed by restore", spanBool(run, tracing.AttrSAMWorkflowResumed),
			spanString(run, tracing.AttrSAMWorkflowResumeReason))
	}
}

func TestWorkflowTrace_AMapItemWhoseResultLandsInAResumedSegmentGetsAResumedItemSpan(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: mapOfWorker("x")})
	r.start(t, nil)
	req := r.requests(t, "worker", 1)[0]
	registerExecution(r)
	r.e.instance.handOffOpenTraces(true)

	r.advance(t, &EventNodeComplete{NodeID: "fan", SubTaskID: req.ID, MapNodeID: "fan", ItemIndex: 0, Output: map[string]any{}})

	spans := r.exp.GetSpans()
	mapNodes := spansNamed(spans, "sam.workflow.node fan")
	items := spansNamed(spans, "sam.workflow.map_item fan")
	if len(mapNodes) != 2 || len(items) != 2 {
		t.Fatalf("map node spans/item spans = %d/%d, want one of each per segment", len(mapNodes), len(items))
	}
	assertParent(t, items[1], mapNodes[1])
	if !spanBool(items[1], tracing.AttrSAMWorkflowNodeResumed) || items[1].Status.Code == codes.Error {
		t.Errorf("item span in the resumed segment resumed=%v status=%v, want resumed and not in error",
			spanBool(items[1], tracing.AttrSAMWorkflowNodeResumed), items[1].Status.Code)
	}
}

func TestWorkflowTrace_ATimeoutOfALoopPassWhosePublishFailedInAResumedSegmentAddsNoSecondPassSpan(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: loopOfWorker(3)})
	r.start(t, nil)
	first := r.requests(t, "worker", 1)[0]
	registerExecution(r)
	r.e.instance.handOffOpenTraces(true)
	workerTopic := a2a.AgentRequestTopic("ns", "worker")
	r.brk.publishHook = func(topic string) error {
		if topic == workerTopic {
			return errors.New("broker down")
		}
		return nil
	}

	r.advance(t, &EventNodeComplete{NodeID: "again", SubTaskID: first.ID, LoopNodeID: "again", Output: map[string]any{}})
	branches := r.e.state.ActiveBranches["again"]
	second := branches[len(branches)-1].SubTaskID
	r.advance(t, &EventNodeTimeout{NodeID: "again", SubTaskID: second, LoopNodeID: "again"})

	var passOne []tracetest.SpanStub
	for _, s := range spansNamed(r.exp.GetSpans(), "sam.workflow.loop_iteration again") {
		if spanInt(s, tracing.AttrSAMWorkflowLoopIteration) == 1 {
			passOne = append(passOne, s)
		}
	}
	if len(passOne) != 1 || spanString(passOne[0], tracing.AttrErrorType) != errorTypePublishFailed {
		t.Fatalf("got %d spans for pass 1, want one that ended as %s", len(passOne), errorTypePublishFailed)
	}
}

func TestWorkflowTrace_StopForUndeployFailsARunThatIsNotWaitingAsInstanceStopped(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Nodes: chainedAgentNodes("a")})
	r.start(t, nil)
	r.requests(t, "agent_a", 1)
	exec := &WorkflowExecution{State: r.e.state, Context: r.e.execCtx, Executor: r.e}
	r.e.instance.executions[r.e.execCtx.TaskID] = exec

	if err := r.e.instance.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy() error = %v", err)
	}

	spans := r.exp.GetSpans()
	run := oneSpan(t, spans, "invoke_workflow wf")
	if run.Status.Code != codes.Error || spanString(run, tracing.AttrErrorType) != "instance_stopped" {
		t.Errorf("run status = %v error.type = %q, want error instance_stopped", run.Status.Code, spanString(run, tracing.AttrErrorType))
	}
	if !spanBool(oneSpan(t, spans, "sam.workflow.node a"), tracing.AttrSAMWorkflowNodeCancelled) {
		t.Errorf("open node span not marked cancelled")
	}
}

func TestWorkflowTrace_StopForUndeployEndsAParkedRunInAResumedSegmentThatFails(t *testing.T) {
	exp := tracingtest.Install(t)
	w, _ := newDurableWaitWorkflow(t, map[string]any{"at": "{{cool.output.scheduled_for}}"}, timerNode())
	startParkedWithCaller(t, w, "task-trace-undeploy", "")

	if err := w.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy() error = %v", err)
	}

	segments := spansNamed(exp.GetSpans(), "invoke_workflow wf")
	if len(segments) != 2 {
		t.Fatalf("got %d run segments, want the paused one and the one that ends the run", len(segments))
	}
	ended := segments[1]
	if !spanBool(ended, tracing.AttrSAMWorkflowResumed) || spanString(ended, tracing.AttrSAMWorkflowResumeReason) != "undeployed" {
		t.Errorf("second segment resumed=%v reason=%q, want resumed for undeployed", spanBool(ended, tracing.AttrSAMWorkflowResumed),
			spanString(ended, tracing.AttrSAMWorkflowResumeReason))
	}
	if ended.Status.Code != codes.Error || spanString(ended, tracing.AttrErrorType) != "workflow_failed" {
		t.Errorf("second segment status = %v error.type = %q, want error workflow_failed", ended.Status.Code, spanString(ended, tracing.AttrErrorType))
	}
}

func TestWorkflowTrace_RunSpanCarriesTheMessagingAttributesOfItsRequest(t *testing.T) {
	r := newTracedRun(t, &WorkflowConfig{Name: "wf", Namespace: "acme", Nodes: chainedAgentNodes("a"), OutputMapping: map[string]any{"done": "yes"}})
	r.start(t, map[string]any{"order": "o-1"})
	first := r.requests(t, "agent_a", 1)[0]
	r.advance(t, &EventNodeComplete{NodeID: "a", SubTaskID: first.ID, Output: map[string]any{"text": "a done"}})

	run := oneSpan(t, r.exp.GetSpans(), "invoke_workflow wf")
	for key, want := range map[string]string{
		tracing.AttrMessagingSystem:              tracing.MessagingSystemDevBroker,
		tracing.AttrMessagingOperationType:       tracing.MessagingOperationTypeProcess,
		tracing.AttrMessagingOperationName:       tracing.MessagingOperationProcess,
		tracing.AttrMessagingDestinationTemplate: "{namespace}/a2a/v1/agent/request/{agent_name}",
		tracing.AttrMessagingDestinationName:     a2a.AgentRequestTopic("acme", "wf"),
	} {
		if got := spanString(run, key); got != want {
			t.Errorf("run span %s = %q, want %q", key, got, want)
		}
	}
}
