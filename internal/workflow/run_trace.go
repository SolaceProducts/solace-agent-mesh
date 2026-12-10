// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent"
	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	itemSpanLimit = 100

	nodeSpanPrefix          = "sam.workflow.node "
	mapItemSpanPrefix       = "sam.workflow.map_item "
	loopIterationSpanPrefix = "sam.workflow.loop_iteration "

	defaultWorkflowVersion = "1.0.0"

	errorTypeWorkflowFailed   = "workflow_failed"
	errorTypeWorkflowRejected = "workflow_rejected"
	errorTypeNodeError        = "node_error"
	errorTypeNodeFailed       = "node_failed"
	errorTypeNodeTimeout      = "node_timeout"
	errorTypeBudgetExhausted  = "budget_exhausted"
	errorTypePublishFailed    = "publish_failed"

	topLevelStep = -1
)

type spanEnding int

const (
	endingFinished spanEnding = iota
	endingPaused
	endingHandedOff
)

type stepKey struct {
	nodeID string
	index  int
}

type runTrace struct {
	ctx            context.Context
	run            trace.Span
	resumed        bool
	pendingAtStart map[string]bool
	nodes          map[string]trace.Span
	steps          map[stepKey]trace.Span
	endedSteps     map[stepKey]bool
	errTypes       map[stepKey]string
}

func (r *runTrace) open() bool { return r != nil && r.run != nil }

func (e *DAGExecutor) openFirstTraceSegment() {
	if e.spans == nil {
		e.beginRunSpan(false, "")
	}
}

func (e *DAGExecutor) openTraceSegmentFor(event Event) {
	if e.spans != nil || e.execCtx == nil {
		return
	}
	if _, first := event.(*EventStart); first {
		e.beginRunSpan(false, "")
		return
	}
	e.beginRunSpan(true, resumeReasonOf(event))
}

func resumeReasonOf(event Event) string {
	switch event.(type) {
	case *EventRestore:
		return "restore"
	case *EventNodeApproved:
		return "hil_answer"
	case *EventNodeComplete, *EventNodeFailed:
		return "node_result"
	case *EventNodePaused:
		return "node_paused"
	case *EventWake, *EventLoopDelayElapsed:
		return "timer"
	case *EventSignal:
		return "wait_signal"
	case *EventRetryDue:
		return "retry"
	case *EventNodeTimeout:
		return "node_timeout"
	case *EventWorkflowTimeout:
		return "deadline"
	case *EventCancel:
		return "cancel"
	case *EventInstanceStopping:
		return "instance_stopping"
	case *EventDefinitionChanged:
		return "definition_changed"
	case *EventUndeployed:
		return "undeployed"
	}
	return "other"
}

func (e *DAGExecutor) traceMetadata() tracing.Metadata {
	props := e.execCtx.UserProps
	return tracing.Metadata{
		ThreadID:   e.execCtx.ContextID,
		UserID:     props.UserID,
		AgentName:  e.workflowDisplayName(),
		TaskID:     e.execCtx.TaskID,
		SAMTraceID: props.TraceID,
	}
}

func (e *DAGExecutor) traceBase() context.Context {
	ctx := tracing.WithSAMTraceID(context.Background(), e.execCtx.UserProps.TraceID)
	return tracing.WithMetadata(ctx, e.traceMetadata())
}

func workflowSpanID(name string) string {
	id, plain := agent.ComponentIdentity(name)
	return cmp.Or(id, plain)
}

func (e *DAGExecutor) beginRunSpan(resumed bool, reason string) {
	props := e.execCtx.UserProps
	base := e.traceBase()
	parent := tracing.ExtractTraceParent(base, props.TraceParent, props.TraceState)
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIOperationName, tracing.OperationInvokeWorkflow),
		attribute.String(tracing.AttrGenAIAgentName, e.workflowDisplayName()),
		attribute.String(tracing.AttrGenAIWorkflowName, e.workflowDisplayName()),
		attribute.String(tracing.AttrGenAIAgentID, a2a.CanonicalComponentID(e.cfg.Name)),
		attribute.String(tracing.AttrGenAIAgentVersion, cmp.Or(e.cfg.Version, defaultWorkflowVersion)),
		attribute.String(tracing.AttrSAMWorkflowID, workflowSpanID(e.cfg.Name)),
		attribute.String(tracing.AttrSAMWorkflowExecutionID, e.state.ExecutionID),
	}
	var opts []trace.SpanStartOption
	if resumed {
		attrs = append(attrs,
			attribute.Bool(tracing.AttrSAMWorkflowResumed, true),
			attribute.String(tracing.AttrSAMWorkflowResumeReason, reason))
		if first := segmentSpanContext(e.execCtx.TraceSegment); first.IsValid() {
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: first}))
			if !trace.SpanContextFromContext(parent).IsValid() {
				parent = trace.ContextWithRemoteSpanContext(parent, first)
			}
		}
	}
	if !resumed {
		attrs = append(attrs, e.requestMessagingAttributes()...)
	}
	opts = append(opts, trace.WithAttributes(attrs...))
	ctx, span := tracing.Tracer().Start(parent, tracing.OperationInvokeWorkflow+" "+e.workflowDisplayName(), opts...)
	if !resumed {
		if span.SpanContext().IsValid() {
			e.execCtx.TraceSegment = traceParentOf(ctx)
		}
		if tracing.RecordsContent(span) {
			if input := jsonText(e.state.NodeOutputs["workflow_input"]["output"]); input != "" {
				span.SetAttributes(attribute.String(tracing.AttrInputValue, tracing.Truncate(input)))
			}
		}
	}
	pending := make(map[string]bool, len(e.state.PendingNodes))
	for id := range e.state.PendingNodes {
		pending[id] = true
	}
	e.spans = &runTrace{
		ctx:            ctx,
		run:            span,
		resumed:        resumed,
		pendingAtStart: pending,
		nodes:          map[string]trace.Span{},
		steps:          map[stepKey]trace.Span{},
		endedSteps:     map[stepKey]bool{},
		errTypes:       map[stepKey]string{},
	}
}

func segmentSpanContext(traceparent string) trace.SpanContext {
	if traceparent == "" {
		return trace.SpanContext{}
	}
	return trace.SpanContextFromContext(tracing.ExtractTraceParent(context.Background(), traceparent, ""))
}

func traceParentOf(ctx context.Context) string {
	props := map[string]string{}
	tracing.Inject(ctx, props)
	return props[tracing.PropTraceParent]
}

func jsonText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func (e *DAGExecutor) rejectTraceSegment() {
	r := e.spans
	if !r.open() {
		return
	}
	tracing.SetError(r.run, errorTypeWorkflowRejected, "")
	r.run.End()
	r.run = nil
}

func (e *DAGExecutor) closeTraceSegment() {
	switch {
	case e.state.Finalized:
		e.endTraceSegment(endingFinished)
	case e.parkWritten:
		e.endTraceSegment(endingPaused)
	case e.lost:
		e.endTraceSegment(endingHandedOff)
	}
}

func (e *DAGExecutor) endTraceSegment(how spanEnding) {
	r := e.spans
	if !r.open() {
		return
	}
	for nodeID := range r.nodes {
		e.endOpenNodeSpan(nodeID, how)
	}
	for key := range r.steps {
		if how == endingFinished {
			e.cancelStepSpan(key)
			continue
		}
		e.endStepSpan(key, how, "", "")
	}
	span := r.run
	span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowNodesSkipped, e.nodesNeverStarted()))
	switch how {
	case endingPaused:
		span.SetAttributes(attribute.Bool(tracing.AttrSAMWorkflowPaused, true))
	case endingHandedOff:
		span.SetAttributes(attribute.Bool(tracing.AttrSAMWorkflowHandedOff, true))
	default:
		e.recordRunOutcome(span)
	}
	span.End()
	r.run = nil
}

func (e *DAGExecutor) nodesNeverStarted() int {
	n := 0
	for nodeID := range e.state.SkippedNodes {
		if e.state.SkipCause(nodeID) != SkipCauseFailed {
			n++
		}
	}
	return n
}

func (e *DAGExecutor) recordRunOutcome(span trace.Span) {
	s := e.state
	switch {
	case s.TerminationReason == a2a.TerminationWorkflowTimeout:
		tracing.SetError(span, a2a.TerminationWorkflowTimeout, "")
	case s.PendingOutcome == "failure":
		tracing.SetError(span, e.runFailureType(), s.PendingErrorMsg)
	case s.PendingOutcome == "cancelled" || s.Cancelled:
		span.SetAttributes(attribute.Bool(tracing.AttrSAMWorkflowCancelled, true))
	default:
		if tracing.RecordsContent(span) {
			if out := jsonText(s.Metadata[finalKeyOutputMap]); out != "" {
				span.SetAttributes(attribute.String(tracing.AttrOutputValue, tracing.Truncate(out)))
			}
		}
	}
}

func (e *DAGExecutor) runFailureType() string {
	if failed := e.state.ErrorState; failed != nil {
		if t, ok := e.spans.errTypes[stepKey{failed.FailedNodeID, topLevelStep}]; ok {
			return t
		}
	}
	if reason := e.state.TerminationReason; reason != "" && tracing.ValidErrorType(reason) {
		return reason
	}
	return errorTypeWorkflowFailed
}

func (e *DAGExecutor) startNodeSpan(node *NodeConfig) {
	r := e.spans
	if !r.open() {
		return
	}
	if _, already := r.nodes[node.ID]; already {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrSAMWorkflowID, workflowSpanID(e.cfg.Name)),
		attribute.String(tracing.AttrSAMWorkflowNodeID, node.ID),
		attribute.String(tracing.AttrSAMWorkflowNodeType, node.Type),
	}
	if e.isExitHandlerNode(node.ID) {
		attrs = append(attrs, attribute.Bool(tracing.AttrSAMWorkflowNodeExitHandler, true))
	}
	if r.resumed && r.pendingAtStart[node.ID] {
		attrs = append(attrs, attribute.Bool(tracing.AttrSAMWorkflowNodeResumed, true))
	}
	_, span := tracing.Tracer().Start(r.ctx, nodeSpanPrefix+node.ID, trace.WithAttributes(attrs...))
	r.nodes[node.ID] = span
}

func (e *DAGExecutor) ensureNodeSpan(nodeID string) trace.Span {
	r := e.spans
	if !r.open() {
		return nil
	}
	if span, ok := r.nodes[nodeID]; ok {
		return span
	}
	node := e.dag.Nodes[nodeID]
	if node == nil {
		return nil
	}
	e.startNodeSpan(node)
	return r.nodes[nodeID]
}

func (e *DAGExecutor) noteNodeTarget(nodeID, target string) {
	if r := e.spans; r.open() {
		if span, ok := r.nodes[nodeID]; ok {
			span.SetAttributes(attribute.String(tracing.AttrSAMWorkflowNodeTarget, target))
		}
	}
}

func (e *DAGExecutor) noteStepErrorType(key stepKey, errType string) {
	if r := e.spans; r != nil {
		r.errTypes[key] = errType
	}
}

func (e *DAGExecutor) takeStepErrorType(key stepKey, fallback string) string {
	r := e.spans
	if r == nil {
		return fallback
	}
	noted, ok := r.errTypes[key]
	delete(r.errTypes, key)
	if ok {
		return noted
	}
	return fallback
}

func (e *DAGExecutor) noteAcceptedTimeout(nc NodeCompletion, key stepKey) {
	if nc.TimedOut {
		e.noteStepErrorType(key, errorTypeNodeTimeout)
	}
}

func nodeErrorType(err error, kind ErrorKind) string {
	if _, exhausted := errors.AsType[*budget.ExhaustedError](err); exhausted {
		return errorTypeBudgetExhausted
	}
	if errors.Is(err, errNoHumanInEvalRun) {
		return a2a.FailureReasonPausedForInput
	}
	if kind == ErrorKindFailure {
		return errorTypeNodeFailed
	}
	return errorTypeNodeError
}

func (e *DAGExecutor) endNodeSpan(nodeID, status string, errMsg *string, metadata map[string]any) {
	r := e.spans
	if r == nil {
		return
	}
	span, ok := r.nodes[nodeID]
	if !ok && r.resumed && r.pendingAtStart[nodeID] {
		span = e.ensureNodeSpan(nodeID)
		ok = span != nil
	}
	if !ok {
		return
	}
	delete(r.nodes, nodeID)
	e.endChildSteps(nodeID, endingFinished)
	e.recordNodeDetail(span, nodeID, metadata)
	if status == "error" {
		key := stepKey{nodeID, topLevelStep}
		errType := cmp.Or(r.errTypes[key], errorTypeNodeError)
		r.errTypes[key] = errType
		var text string
		if errMsg != nil {
			text = *errMsg
		}
		tracing.SetError(span, errType, text)
	}
	span.End()
}

func (e *DAGExecutor) endOpenNodeSpan(nodeID string, how spanEnding) {
	r := e.spans
	span, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	delete(r.nodes, nodeID)
	e.endChildSteps(nodeID, how)
	e.recordNodeDetail(span, nodeID, nil)
	span.SetAttributes(attribute.Bool(endingNodeAttr(how), true))
	span.End()
}

func endingNodeAttr(how spanEnding) string {
	switch how {
	case endingPaused:
		return tracing.AttrSAMWorkflowNodePaused
	case endingHandedOff:
		return tracing.AttrSAMWorkflowNodeHandedOff
	}
	return tracing.AttrSAMWorkflowNodeCancelled
}

func (e *DAGExecutor) recordNodeDetail(span trace.Span, nodeID string, metadata map[string]any) {
	if n := e.state.RetryCounts[nodeID]; n > 0 {
		span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowNodeAttempts, n+1))
	}
	node := e.dag.Nodes[nodeID]
	if node == nil {
		return
	}
	switch node.Type {
	case "map":
		if total, ok := e.state.Metadata[nodeID+"_total"].(int); ok {
			span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowMapItemCount, total))
			if total > itemSpanLimit {
				span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowMapItemsOmitted, total-itemSpanLimit))
			}
		}
	case "loop":
		iterations := e.loopPassesRun(nodeID)
		span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowLoopIterations, iterations))
		if iterations > itemSpanLimit {
			span.SetAttributes(attribute.Int(tracing.AttrSAMWorkflowLoopOmitted, iterations-itemSpanLimit))
		}
		if reason, ok := metadata["stopped_reason"].(string); ok {
			span.SetAttributes(attribute.String(tracing.AttrSAMWorkflowLoopStopReason, reason))
		}
	case "switch":
		if branch, ok := metadata["selected_branch"].(string); ok {
			span.SetAttributes(attribute.String(tracing.AttrSAMWorkflowSwitchSelected, branch))
		}
	}
}

func (e *DAGExecutor) loopPassesRun(nodeID string) int {
	passes := e.state.LoopIterations[nodeID]
	if branches := e.state.ActiveBranches[nodeID]; len(branches) > 0 && branches[len(branches)-1].Iteration == passes {
		passes++
	}
	return passes
}

func (e *DAGExecutor) startStepSpan(nodeID string, index int) {
	e.openStepSpan(nodeID, index, false)
}

func (e *DAGExecutor) openStepSpan(nodeID string, index int, resumed bool) {
	r := e.spans
	if !r.open() || index >= itemSpanLimit {
		return
	}
	key := stepKey{nodeID, index}
	if _, already := r.steps[key]; already {
		return
	}
	parent := e.ensureNodeSpan(nodeID)
	if parent == nil {
		return
	}
	name, indexAttr := loopIterationSpanPrefix+nodeID, tracing.AttrSAMWorkflowLoopIteration
	if node := e.dag.Nodes[nodeID]; node != nil && node.Type == "map" {
		name, indexAttr = mapItemSpanPrefix+nodeID, tracing.AttrSAMWorkflowMapIndex
	}
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrSAMWorkflowID, workflowSpanID(e.cfg.Name)),
		attribute.String(tracing.AttrSAMWorkflowNodeID, nodeID),
		attribute.Int(indexAttr, index),
	}
	if resumed {
		attrs = append(attrs, attribute.Bool(tracing.AttrSAMWorkflowNodeResumed, true))
	}
	_, span := tracing.Tracer().Start(trace.ContextWithSpan(r.ctx, parent), name, trace.WithAttributes(attrs...))
	r.steps[key] = span
}

func (e *DAGExecutor) resumeStepSpan(nodeID string, index int) {
	if r := e.spans; r.open() && r.resumed && r.pendingAtStart[nodeID] && !r.endedSteps[stepKey{nodeID, index}] {
		e.openStepSpan(nodeID, index, true)
	}
}

func (e *DAGExecutor) finishStepSpan(nodeID string, index int, err error, kind ErrorKind) {
	e.resumeStepSpan(nodeID, index)
	if err == nil {
		e.endStepSpan(stepKey{nodeID, index}, endingFinished, "", "")
		return
	}
	key := stepKey{nodeID, index}
	e.endStepSpan(key, endingFinished, e.takeStepErrorType(key, nodeErrorType(err, kind)), err.Error())
}

func (e *DAGExecutor) endStepSpan(key stepKey, how spanEnding, errType, text string) {
	r := e.spans
	if r == nil {
		return
	}
	span, ok := r.steps[key]
	if !ok {
		return
	}
	delete(r.steps, key)
	r.endedSteps[key] = true
	switch {
	case errType != "":
		tracing.SetError(span, errType, text)
	case how != endingFinished:
		span.SetAttributes(attribute.Bool(endingNodeAttr(how), true))
	}
	span.End()
}

func (e *DAGExecutor) endChildSteps(nodeID string, how spanEnding) {
	r := e.spans
	ending := how
	for key := range r.steps {
		if key.nodeID != nodeID {
			continue
		}
		if ending == endingFinished {
			e.cancelStepSpan(key)
			continue
		}
		e.endStepSpan(key, ending, "", "")
	}
}

func (e *DAGExecutor) cancelStepSpan(key stepKey) {
	span, ok := e.spans.steps[key]
	if !ok {
		return
	}
	delete(e.spans.steps, key)
	e.spans.endedSteps[key] = true
	span.SetAttributes(attribute.Bool(tracing.AttrSAMWorkflowNodeCancelled, true))
	span.End()
}

func (e *DAGExecutor) stepSpan(nodeID string, index int) trace.Span {
	r := e.spans
	if !r.open() {
		return nil
	}
	if index != topLevelStep {
		e.resumeStepSpan(nodeID, index)
		if span, ok := r.steps[stepKey{nodeID, index}]; ok {
			return span
		}
	}
	return e.ensureNodeSpan(nodeID)
}

func (e *DAGExecutor) routedStepSpan(routing NodeCompletion) trace.Span {
	switch {
	case routing.MapNodeID != "":
		return e.stepSpan(routing.MapNodeID, routing.ItemIndex)
	case routing.LoopNodeID != "":
		return e.stepSpan(routing.LoopNodeID, e.state.LoopIterations[routing.LoopNodeID])
	}
	return e.stepSpan(routing.NodeID, topLevelStep)
}

func (e *DAGExecutor) withStepSpan(ctx context.Context, span trace.Span) context.Context {
	if span == nil {
		return ctx
	}
	props := e.execCtx.UserProps
	ctx = tracing.WithSAMTraceID(ctx, props.TraceID)
	ctx = tracing.WithMetadata(ctx, e.traceMetadata())
	return trace.ContextWithSpan(ctx, span)
}

func (w *WorkflowInstance) handOffOpenTraces(runsKeepGoing bool) {
	w.executionsMu.Lock()
	execs := make([]*WorkflowExecution, 0, len(w.executions))
	for _, exec := range w.executions {
		execs = append(execs, exec)
	}
	w.executionsMu.Unlock()
	for _, exec := range execs {
		e := exec.Executor
		e.mu.Lock()
		if e.spans.open() {
			e.endTraceSegment(endingHandedOff)
			if runsKeepGoing {
				e.spans = nil
			}
		}
		e.mu.Unlock()
	}
}

func (e *DAGExecutor) handOffTraceSegment() {
	e.mu.Lock()
	e.endTraceSegment(endingHandedOff)
	e.mu.Unlock()
}

func (e *DAGExecutor) requestMessagingAttributes() []attribute.KeyValue {
	if e.instance == nil || e.instance.svc == nil {
		return nil
	}
	return observability.ProcessAttributes(e.instance.svc.Broker(), a2a.AgentRequestTopic(e.cfg.Namespace, e.cfg.Name))
}
