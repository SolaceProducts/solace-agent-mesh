// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const (
	checkpointWriteTimeout = 2 * time.Second

	maxCheckpointBytes = 8 << 20

	checkpointDeadlineMargin = time.Hour

	checkpointMaxIdle = 7 * 24 * time.Hour

	settleRequestAttempts = 3

	defaultCheckpointPurgeEvery = time.Hour
	checkpointPurgeBatch        = 500

	defaultCheckpointPurgeFirstWithin = 5 * time.Minute

	checkpointBreakerFailures = 3
	checkpointBreakerCooldown = time.Minute
)

var mapCounterSuffixes = [...]string{"_completed", "_total", "_concurrency"}

type checkpointCursor struct {
	last       []byte
	lastOpen   string
	unwritable bool
	retired    bool
}

type breakerChange int

const (
	breakerUnchanged breakerChange = iota
	breakerOpened
	breakerReopened
	breakerClosed
)

type checkpointBreaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
	probing   bool
}

func (b *checkpointBreaker) admit(now time.Time) (admitted, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.failures < checkpointBreakerFailures:
		return true, false
	case b.probing || now.Before(b.openUntil):
		return false, false
	}
	b.probing = true
	return true, true
}

func (b *checkpointBreaker) record(failed, probe bool, now time.Time) breakerChange {
	b.mu.Lock()
	defer b.mu.Unlock()
	if probe {
		b.probing = false
	}
	if !failed {
		wasOpen := b.failures >= checkpointBreakerFailures
		b.failures, b.openUntil, b.probing = 0, time.Time{}, false
		if wasOpen {
			return breakerClosed
		}
		return breakerUnchanged
	}
	b.failures++
	if b.failures < checkpointBreakerFailures {
		return breakerUnchanged
	}
	b.openUntil = now.Add(checkpointBreakerCooldown)
	switch {
	case probe:
		return breakerReopened
	case b.failures == checkpointBreakerFailures:
		return breakerOpened
	}
	return breakerUnchanged
}

var (
	errStoredNumberOutOfRange = errors.New("a stored number is out of range")
	errDataAfterStoredJSON    = errors.New("unexpected data after the stored JSON value")
)

func decodeExactJSON(raw string, dst any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errDataAfterStoredJSON
	}
	return nil
}

func decodeStateSnapshot(snapshot string) (*WorkflowExecutionState, error) {
	state := &WorkflowExecutionState{}
	if err := decodeExactJSON(snapshot, state); err != nil {
		return nil, err
	}
	for id, out := range state.NodeOutputs {
		restored, err := storedNumbers(out)
		if err != nil {
			return nil, fmt.Errorf("output of node %q: %w", id, err)
		}
		state.NodeOutputs[id], _ = restored.(map[string]any)
	}
	restored, err := storedNumbers(state.Metadata)
	if err != nil {
		return nil, fmt.Errorf("metadata: %w", err)
	}
	state.Metadata, _ = restored.(map[string]any)
	return state, nil
}

func storedNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		return storedNumber(x)
	case map[string]any:
		for k, e := range x {
			n, err := storedNumbers(e)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
	case []any:
		for i, e := range x {
			n, err := storedNumbers(e)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
	}
	return v, nil
}

func storedNumber(n json.Number) (any, error) {
	text := n.String()
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		if i == 0 || reprintsAs(float64(i), text) {
			return n.Float64()
		}
		return i, nil
	}
	if u, err := strconv.ParseUint(text, 10, 64); err == nil {
		if reprintsAs(float64(u), text) {
			return float64(u), nil
		}
		return u, nil
	}
	f, err := n.Float64()
	if err != nil {
		return nil, errStoredNumberOutOfRange
	}
	return f, nil
}

func reprintsAs(f float64, text string) bool {
	return strconv.FormatFloat(f, 'f', -1, 64) == text
}

func asStoredItems(items []any) ([]any, error) {
	raw, encodeErr := json.Marshal(items)
	if encodeErr != nil {
		return items, encodeErr
	}
	var decoded []any
	if err := decodeExactJSON(string(raw), &decoded); err != nil {
		return items, err
	}
	restored, err := storedNumbers(decoded)
	if err != nil {
		return items, err
	}
	decoded, _ = restored.([]any)
	return decoded, nil
}

func restoreMetadataTypes(meta map[string]any, dag *DependencyGraph) {
	if meta == nil {
		return
	}
	if dag != nil {
		for id, node := range dag.Nodes {
			if node != nil && node.Type == "map" {
				restoreMapCounters(meta, id)
			}
		}
	}
	if f, ok := meta[finalKeyDurationNs].(float64); ok {
		meta[finalKeyDurationNs] = int64(f)
	}
}

func restoreMapCounters(meta map[string]any, mapNodeID string) {
	if v, ok := meta[mapNodeID+"_done"].([]any); ok {
		meta[mapNodeID+"_done"] = boolsOf(v)
	}
	for _, suffix := range mapCounterSuffixes {
		if f, ok := meta[mapNodeID+suffix].(float64); ok {
			meta[mapNodeID+suffix] = int(f)
		}
	}
}

func boolsOf(values []any) []bool {
	out := make([]bool, len(values))
	for i, v := range values {
		out[i], _ = v.(bool)
	}
	return out
}

type definitionShape struct {
	Shape  int         `json:"shape"`
	Nodes  []nodeShape `json:"nodes"`
	OnExit []string    `json:"on_exit"`
}

const definitionShapeVersion = 1

type nodeShape struct {
	ID             string   `json:"id"`
	Type           string   `json:"type"`
	DependsOn      []string `json:"depends_on"`
	BodyNode       string   `json:"body_node"`
	TemplateNode   string   `json:"template_node"`
	Branches       []string `json:"branches"`
	EscalationMode string   `json:"escalation_mode"`
	Signal         string   `json:"signal,omitempty"`
}

func workflowDefinitionHash(cfg *WorkflowConfig) string {
	shape := definitionShape{Shape: definitionShapeVersion, Nodes: make([]nodeShape, 0, len(cfg.Nodes))}
	for _, n := range cfg.Nodes {
		if n == nil {
			continue
		}
		shape.Nodes = append(shape.Nodes, nodeShape{
			ID:             n.ID,
			Type:           n.Type,
			DependsOn:      slices.Sorted(slices.Values(n.DependsOn)),
			BodyNode:       n.BodyNode,
			TemplateNode:   n.TemplateNode,
			Branches:       definitionBranches(n),
			EscalationMode: n.EscalationMode,
			Signal:         n.Signal,
		})
	}
	slices.SortFunc(shape.Nodes, func(a, b nodeShape) int { return strings.Compare(a.ID, b.ID) })
	if h := cfg.OnExit; h != nil {
		shape.OnExit = []string{h.Always, h.OnSuccess, h.OnFailure, h.OnCancel}
	}
	raw, _ := json.Marshal(shape)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func definitionBranches(n *NodeConfig) []string {
	targets := make([]string, 0, len(n.Cases)+3+len(n.Routes))
	for _, c := range n.Cases {
		targets = append(targets, c.Node)
	}
	targets = append(targets, n.DefaultCase, n.Escalate, n.Default)
	for _, option := range slices.Sorted(maps.Keys(n.Routes)) {
		targets = append(targets, option+"="+n.Routes[option])
	}
	return targets
}

func (e *DAGExecutor) checkpointStore() *wfstore.RunRepo {
	if e.instance == nil || e.execCtx == nil {
		return nil
	}
	return e.instance.checkpointStore()
}

func (e *DAGExecutor) writeCheckpointLocked() {
	c := &e.checkpoint
	if c.unwritable || c.retired {
		return
	}
	store := e.checkpointStore()
	if store == nil {
		return
	}
	snapshot, err := json.Marshal(e.state)
	if err != nil {
		e.stopCheckpointingLocked("the state does not encode", "error", err)
		return
	}
	if bytes.Equal(snapshot, c.last) && openPausesKey(e.parkedPauses) == c.lastOpen {
		return
	}
	if len(snapshot) > maxCheckpointBytes {
		e.stopCheckpointingLocked("the state is over the size cap",
			"snapshotBytes", len(snapshot), "maxBytes", maxCheckpointBytes)
		return
	}
	e.storeCheckpointLocked(store, snapshot)
}

func (e *DAGExecutor) stopCheckpointingLocked(reason string, attrs ...any) {
	e.checkpoint.unwritable = true
	e.logger.Warn("workflow checkpoint no longer written; a restart continues from the last state written",
		append([]any{"executionID", e.state.ExecutionID, "reason", reason}, attrs...)...)
}

func openPausesKey(pauses map[string]parkedStep) string {
	return strings.Join(slices.Sorted(maps.Keys(pauses)), ",")
}

func (e *DAGExecutor) runState(snapshot []byte, execContext string) wfstore.RunState {
	st := wfstore.RunState{
		TaskID:         e.execCtx.TaskID,
		WorkflowName:   e.cfg.Name,
		DefinitionHash: e.instance.definitionHash,
		StateSnapshot:  string(snapshot),
		ExecContext:    execContext,
		OpenPauses:     slices.Sorted(maps.Keys(e.parkedPauses)),
	}
	if !e.state.WorkflowDeadline.IsZero() {
		deadline := e.state.WorkflowDeadline.UnixMilli()
		st.DeadlineAt = &deadline
	}
	st.WakeAt = e.state.nextWakeAt()
	return st
}

func (e *DAGExecutor) storeCheckpointLocked(store *wfstore.RunRepo, snapshot []byte) bool {
	c := &e.checkpoint
	execContext, err := e.instance.runExecContext(e.execCtx)
	if err != nil {
		e.stopCheckpointingLocked("the exec context does not encode", "error", err)
		return false
	}
	admitted, probe := e.instance.checkpointBreaker.admit(time.Now())
	if !admitted {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), checkpointWriteTimeout)
	defer cancel()
	started := time.Now()
	h, err := store.WriteStep(ctx, e.state.ExecutionID, e.execCtx.holderOf(), e.runState(snapshot, execContext))
	if errors.Is(err, wfstore.ErrNotHolder) {
		e.instance.recordCheckpointWriteOutcome(nil, probe)
		e.loseRunLocked("write a step")
		return false
	}
	e.instance.recordCheckpointWriteOutcome(err, probe)
	if err != nil {
		e.logger.Warn("workflow checkpoint write failed; a restart repeats the work since the previous checkpoint",
			"executionID", e.state.ExecutionID, "error", err)
		return false
	}
	e.execCtx.setHolder(h)
	c.last, c.lastOpen = snapshot, openPausesKey(e.parkedPauses)
	e.logger.Debug("workflow checkpoint written",
		"executionID", e.state.ExecutionID,
		"snapshotBytes", len(snapshot), "durationMs", time.Since(started).Milliseconds())
	return true
}

func (w *WorkflowInstance) recordCheckpointWriteOutcome(err error, probe bool) {
	switch w.checkpointBreaker.record(err != nil, probe, time.Now()) {
	case breakerOpened:
		w.logger.Warn("workflow checkpoint writes paused after repeated failures",
			"failures", checkpointBreakerFailures, "pauseSeconds", int(checkpointBreakerCooldown.Seconds()), "error", err)
	case breakerReopened:
		w.logger.Warn("workflow checkpoint trial write after the pause failed; pausing writes again",
			"pauseSeconds", int(checkpointBreakerCooldown.Seconds()), "error", err)
	case breakerClosed:
		w.logger.Info("workflow checkpoint writes resumed")
	case breakerUnchanged:
	}
}

func (w *WorkflowInstance) recordStoredRunLookupOutcome(err error, probe bool) {
	switch w.storedRunLookupBreaker.record(err != nil, probe, time.Now()) {
	case breakerOpened:
		w.logger.Warn("workflow stored-run lookups for first deliveries paused after repeated failures",
			"failures", checkpointBreakerFailures, "pauseSeconds", int(checkpointBreakerCooldown.Seconds()), "error", err)
	case breakerReopened:
		w.logger.Warn("workflow stored-run trial lookup after the pause failed; pausing first-delivery lookups again",
			"pauseSeconds", int(checkpointBreakerCooldown.Seconds()), "error", err)
	case breakerClosed:
		w.logger.Info("workflow stored-run lookups for first deliveries resumed")
	case breakerUnchanged:
	}
}

func (e *DAGExecutor) commitResponseLocked() {
	e.checkpoint.retired = true
	if e.instance == nil || e.execCtx == nil || (e.instance.checkpointStore() == nil && !e.state.HasPausedRows) {
		return
	}
	runs := e.instance.runRepo()
	if runs == nil {
		return
	}
	var err error
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), checkpointWriteTimeout)
		err = runs.MarkAnswered(ctx, e.state.ExecutionID, e.execCtx.holderOf())
		cancel()
		if err == nil {
			return
		}
		if errors.Is(err, wfstore.ErrNotHolder) {
			e.logger.Warn("workflow final answer published by a copy that lost the run in the meantime; the caller may get a second answer",
				"executionID", e.state.ExecutionID)
			e.loseRunLocked("mark the final answer")
			return
		}
	}
	e.logger.Warn("workflow final-response mark not stored; a restart before the request is acknowledged answers the caller again",
		"executionID", e.state.ExecutionID, "error", err)
}

func (e *DAGExecutor) redispatchInFlightSteps() {
	if e.cancelRequested() && !e.state.InExitHandler {
		e.logger.Info("workflow run restored from its checkpoint after it was cancelled or timed out; ending it",
			"executionID", e.state.ExecutionID)
		return
	}
	retrying := map[string]bool{}
	delaying := map[string]bool{}
	timing := map[string]bool{}
	for _, t := range e.state.Timers {
		switch t.Kind {
		case TimerKindRetry:
			retrying[t.NodeID] = true
		case TimerKindLoopDelay:
			delaying[t.NodeID] = true
		case TimerKindWake:
			if n := e.dag.Nodes[t.NodeID]; n != nil && n.Type == NodeTypeTimer {
				timing[t.NodeID] = true
			}
		}
	}
	parkedNodes, parkedSubTasks := e.parkedStepSets()
	var restored restoredSteps
	for _, nodeID := range slices.Sorted(maps.Keys(e.state.PendingNodes)) {
		if e.state.Finalized {
			break
		}
		if !retrying[nodeID] && !delaying[nodeID] && !timing[nodeID] && !parkedNodes[nodeID] {
			restored.add(e.redispatchPendingNode(nodeID, parkedSubTasks))
		}
	}
	e.logger.Info("workflow run restored from its checkpoint",
		"executionID", e.state.ExecutionID,
		"completedNodes", len(e.state.CompletedNodes),
		"redispatchedSteps", restored.redispatched,
		"reattachedSteps", restored.reattached,
		"retryingNodes", len(retrying),
		"delayedLoops", len(delaying),
		"timerNodes", len(timing),
		"parkedSteps", len(parkedNodes)+len(parkedSubTasks))
}

type restoredSteps struct {
	redispatched int
	reattached   int
}

func (r *restoredSteps) add(other restoredSteps) {
	r.redispatched += other.redispatched
	r.reattached += other.reattached
}

var (
	oneRedispatched = restoredSteps{redispatched: 1}
	oneReattached   = restoredSteps{reattached: 1}
)

func (e *DAGExecutor) redispatchPendingNode(nodeID string, parkedSubTasks map[string]bool) restoredSteps {
	node := e.dag.Nodes[nodeID]
	switch {
	case node == nil:
		e.handleNodeError(nodeID, fmt.Errorf("node %q of the restored run is not in the workflow", nodeID))
		return restoredSteps{}
	case e.state.InExitHandler && e.isExitHandlerNode(nodeID):
		if e.reattachNodeStep(node.ID) {
			return oneReattached
		}
		e.redispatchExitHandler(node)
		return oneRedispatched
	case e.state.InExitHandler:
		return restoredSteps{}
	case node.Type == "map":
		return e.redispatchMapBranches(node, parkedSubTasks)
	case node.Type == "loop":
		return e.redispatchLoopIteration(node, parkedSubTasks)
	case e.reattachNodeStep(node.ID):
		return oneReattached
	default:
		e.redispatchTopLevelNode(node)
		return oneRedispatched
	}
}

func (e *DAGExecutor) reattachNodeStep(nodeID string) bool {
	subTaskID, ok := e.state.SubTaskForNode(nodeID)
	return ok && e.reattachSubTask(subTaskID)
}

func (e *DAGExecutor) reattachSubTask(subTaskID string) bool {
	target, ok := e.state.TargetForSubTask(subTaskID)
	if !ok || target == "" {
		return false
	}
	nodeID, tracked := e.state.NodeForSubTask(subTaskID)
	if !tracked {
		return false
	}
	e.instance.trackSubTask(subTaskID, e.execCtx.TaskID)
	e.reattachedSubTasks = append(e.reattachedSubTasks, subTaskID)
	e.logger.Debug("workflow step still running on its agent after a restore; waiting for its reply",
		"executionID", e.state.ExecutionID, "node", nodeID, "subTaskID", subTaskID, "target", target)
	return true
}

func (e *DAGExecutor) takeReattachedSubTasks() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	taken := e.reattachedSubTasks
	e.reattachedSubTasks = nil
	return taken
}

func (e *DAGExecutor) countRestoredAttempt(group string) {
	if e.state.RestoredAttempts == nil {
		e.state.RestoredAttempts = map[string]int{}
	}
	e.state.RestoredAttempts[group]++
}

func (e *DAGExecutor) dropSubTaskOfNode(nodeID string) {
	if old, ok := e.state.SubTaskForNode(nodeID); ok {
		e.supersedeSubTask(old)
	}
	e.state.RemoveSubTaskByNode(nodeID)
	e.state.RemovePending(nodeID)
}

func (e *DAGExecutor) supersedeSubTask(subTaskID string) {
	e.cancelNodeTimer(subTaskID)
	if target, ok := e.state.TargetForSubTask(subTaskID); ok && target != "" {
		e.instance.sendCancelToSubTask(subTaskID, target)
	}
	e.state.RemoveSubTask(subTaskID)
}

func (e *DAGExecutor) redispatchTopLevelNode(node *NodeConfig) {
	e.countRestoredAttempt(e.state.RetryGroupFor(node.ID))
	e.dropSubTaskOfNode(node.ID)
	subTaskID := idgen.New()
	e.publishNodeStart(node, e.parallelGroupOf(node.ID), subTaskID)
	dctx, dcancel := e.dispatchCtx()
	defer dcancel()
	switch node.Type {
	case "agent", "workflow":
		e.dispatchAgentNode(dctx, node, subTaskID)
	case "tool":
		e.dispatchToolNode(dctx, node, subTaskID)
	case "decision":
		e.dispatchDecisionNode(dctx, node, subTaskID)
	case NodeTypeWait:
		e.dispatchWaitNode(dctx, node)
	case NodeTypeTimer:
		e.dispatchTimerNode(node)
	default:
		e.handleNodeError(node.ID, errNotRedispatchable(node))
	}
}

func (e *DAGExecutor) redispatchExitHandler(node *NodeConfig) {
	e.countRestoredAttempt(e.state.RetryGroupFor(node.ID))
	e.dropSubTaskOfNode(node.ID)
	e.dispatchExitHandler(node.ID)
}

func (e *DAGExecutor) redispatchMapBranches(mapNode *NodeConfig, parkedSubTasks map[string]bool) restoredSteps {
	done, _ := e.state.Metadata[mapNode.ID+"_done"].([]bool)
	items, _ := e.state.Metadata[mapNode.ID+"_items"].([]any)
	var restored restoredSteps
	var relaunch []int
	for _, b := range e.state.ActiveBranches[mapNode.ID] {
		if (b.Index < len(done) && done[b.Index]) || parkedSubTasks[b.SubTaskID] || b.Index >= len(items) {
			continue
		}
		if e.reattachSubTask(b.SubTaskID) {
			restored.reattached++
			continue
		}
		e.supersedeSubTask(b.SubTaskID)
		relaunch = append(relaunch, b.Index)
	}
	dctx, dcancel := e.dispatchCtx()
	defer dcancel()
	parentGroup := e.state.RetryGroupFor(mapNode.ID)
	for _, index := range relaunch {
		if !e.state.PendingNodes[mapNode.ID] || e.cancelRequested() {
			break
		}
		e.countRestoredAttempt(iterationRetryGroup(parentGroup, index))
		e.launchMapIteration(dctx, mapNode, items[index], index)
		restored.redispatched++
	}
	return restored
}

func (e *DAGExecutor) recordMapBranch(mapNodeID string, branch BranchInfo) {
	branches := e.state.ActiveBranches[mapNodeID]
	for i := range branches {
		if branches[i].Index == branch.Index {
			branches[i] = branch
			return
		}
	}
	e.state.ActiveBranches[mapNodeID] = append(branches, branch)
}

func (e *DAGExecutor) redispatchLoopIteration(loopNode *NodeConfig, parkedSubTasks map[string]bool) restoredSteps {
	branches := e.state.ActiveBranches[loopNode.ID]
	if len(branches) == 0 {
		e.handleNodeError(loopNode.ID, fmt.Errorf("loop %q of the restored run has no iteration to dispatch again", loopNode.ID))
		return restoredSteps{}
	}
	current := branches[len(branches)-1]
	if parkedSubTasks[current.SubTaskID] {
		return restoredSteps{}
	}
	if e.reattachSubTask(current.SubTaskID) {
		return oneReattached
	}
	e.supersedeSubTask(current.SubTaskID)
	e.state.ActiveBranches[loopNode.ID] = branches[:len(branches)-1]
	e.countRestoredAttempt(iterationRetryGroup(e.state.RetryGroupFor(loopNode.ID), current.Iteration))
	dctx, dcancel := e.dispatchCtx()
	defer dcancel()
	e.dispatchLoopIteration(dctx, loopNode, current.Iteration)
	return oneRedispatched
}

func errNotRedispatchable(node *NodeConfig) error {
	return fmt.Errorf("node %q of type %q cannot be dispatched again after a restore", node.ID, node.Type)
}

func (e *DAGExecutor) parallelGroupOf(nodeID string) string {
	for group, members := range e.state.ParallelBranchAssignments {
		if _, ok := members[nodeID]; ok {
			return group
		}
	}
	return ""
}

type requestOutcome int

const (
	requestStart requestOutcome = iota
	requestNoRun
	requestRestored
	requestDropped
	requestReturned
)

func (w *WorkflowInstance) settleDeliveredRequest(ctx context.Context, taskID string, identity *auth.Identity, msg *broker.Message, logger *slog.Logger) requestOutcome {
	runs := w.runRepo()
	if runs == nil {
		return requestNoRun
	}
	probe := false
	if !msg.Redelivered {
		admitted, trial := w.storedRunLookupBreaker.admit(time.Now())
		if !admitted {
			logger.Warn("workflow stored-run lookups for first deliveries are paused after repeated failures; starting the run without one")
			return requestStart
		}
		probe = trial
	}
	lookupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storedRunLookupTimeout(msg.Redelivered))
	defer cancel()
	store := w.requestStore(runs)
	res, err := settleTaskRequestWithRetry(lookupCtx, store, taskID, w.checkpointStore() != nil)
	w.recordStoredRunLookupOutcome(err, probe)
	if err != nil {
		if w.returnedAfterStoreOutage(ctx, msg, store, logger, err) {
			return requestReturned
		}
		logger.Warn("workflow: could not read the task's run for a delivered request; starting the run",
			"redelivered", msg.Redelivered, "error", err)
		return requestStart
	}
	switch res.Outcome {
	case wfstore.RequestCarried:
		logger.Info("workflow task request delivered again after its run parked or moved on; dropping it",
			"redelivered", msg.Redelivered, "executionID", res.Run.ExecutionID)
		return requestDropped
	case wfstore.RequestAnswered:
		logger.Info("workflow task request delivered again after its run answered; dropping it",
			"redelivered", msg.Redelivered, "executionID", res.Run.ExecutionID)
		w.abandonPausedNodes(res.Run.ExecutionID)
		return requestDropped
	case wfstore.RequestRestart:
		logger.Info("workflow task request delivered again after the AWE running it died; starting it over",
			"redelivered", msg.Redelivered, "closedPauses", res.Closed)
		return requestStart
	case wfstore.RequestRestore:
		return w.restoreHeldRun(ctx, runs, res.Run, identity, msg, logger)
	}
	return requestNoRun
}

func storedRunLookupTimeout(redelivered bool) time.Duration {
	if redelivered {
		return redeliveryLookupTimeout
	}
	return checkpointWriteTimeout
}

func settleTaskRequestWithRetry(ctx context.Context, runs runTakeoverStore, taskID string, restore bool) (wfstore.RequestResult, error) {
	backoff := 50 * time.Millisecond
	var err error
	for attempt := range settleRequestAttempts {
		var res wfstore.RequestResult
		if res, err = runs.SettleTaskRequest(ctx, taskID, statusClosedForRestart, restore); err == nil {
			return res, nil
		}
		if attempt == settleRequestAttempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return wfstore.RequestResult{}, err
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	return wfstore.RequestResult{}, err
}

func (w *WorkflowInstance) restoreHeldRun(ctx context.Context, runs *wfstore.RunRepo, run *wfstore.WorkflowRun, identity *auth.Identity, msg *broker.Message, logger *slog.Logger) requestOutcome {
	delivered := a2a.DecodeUserProperties(msg.UserProperties)
	if w.refusedForAnotherUser(ctx, run, delivered, identity, msg.Redelivered, logger) {
		return requestDropped
	}
	switch {
	case run.WorkflowName != w.cfg.Name:
		closed := w.closeHeldRun(ctx, runs, run, logger)
		logger.Warn("workflow: the stored run belongs to another workflow; starting it over",
			"executionID", run.ExecutionID, "storedWorkflow", run.WorkflowName, "closedPauses", closed)
		return requestStart
	case run.DefinitionHash != w.definitionHash:
		closed := w.closeHeldRun(ctx, runs, run, logger)
		logger.Warn("workflow: the workflow definition changed since the run's state was stored; starting it over",
			"executionID", run.ExecutionID, "closedPauses", closed)
		return requestStart
	}
	if err := decodableRun(run); err != nil {
		closed := w.closeHeldRun(ctx, runs, run, logger)
		logger.Warn("workflow: the stored run does not decode; starting it over",
			"executionID", run.ExecutionID, "error", err, "closedPauses", closed)
		return requestStart
	}
	store := w.requestStore(runs)
	retaken, closed, err := store.Retake(ctx, run.ExecutionID, wfstore.HeldByRequest, statusClosedForRestart)
	switch {
	case errors.Is(err, wfstore.ErrNotHolder):
		logger.Info("workflow task request delivered again after its run moved on; dropping it",
			"executionID", run.ExecutionID)
		return requestDropped
	case err != nil && w.returnedAfterStoreOutage(ctx, msg, store, logger.With("executionID", run.ExecutionID), err):
		return requestReturned
	case err != nil:
		closedOnRestart := w.closeHeldRun(ctx, runs, run, logger)
		logger.Warn("workflow: could not take over the stored run; starting it over",
			"executionID", run.ExecutionID, "error", err, "closedPauses", closedOnRestart)
		return requestStart
	}
	logger.Warn("workflow: the AWE running this run died; continuing it from its last stored step",
		"executionID", run.ExecutionID, "redelivered", msg.Redelivered, "closedPauses", closed)
	w.continueRun(ctx, retaken, msg, wfstore.HeldByRequest, nil, func(exec *WorkflowExecution) {
		exec.Context.UserProps = deliveredOverStored(delivered, exec.Context.UserProps)
		if identity != nil {
			exec.Context.Identity = identity
		}
		if w.cancelledWhileItsAWEWasDead(ctx, exec, retaken, wfstore.HeldByRequest, nil) {
			return
		}
		w.restoreRun(ctx, exec, run.ExecutionID)
		w.cleanupIfFinalized(exec)
	})
	return requestRestored
}

func deliveredOverStored(delivered, stored a2a.UserProperties) a2a.UserProperties {
	merged := delivered
	fillZeroFields(reflect.ValueOf(&merged).Elem(), reflect.ValueOf(stored))
	return merged
}

func fillZeroFields(dst, fallback reflect.Value) {
	for i := range dst.NumField() {
		field := dst.Field(i)
		switch {
		case field.Kind() == reflect.Struct:
			fillZeroFields(field, fallback.Field(i))
		case field.IsZero() && field.CanSet():
			field.Set(fallback.Field(i))
		}
	}
}

func (w *WorkflowInstance) closeHeldRun(ctx context.Context, runs *wfstore.RunRepo, run *wfstore.WorkflowRun, logger *slog.Logger) int64 {
	closed, err := runs.Restart(ctx, run.ExecutionID, statusClosedForRestart)
	if err != nil {
		logger.Warn("workflow: could not close the run before starting it over",
			"executionID", run.ExecutionID, "error", err)
	}
	return closed
}

func decodableRun(run *wfstore.WorkflowRun) error {
	if _, err := decodeStateSnapshot(run.StateSnapshot); err != nil {
		return fmt.Errorf("the stored state does not decode: %w", err)
	}
	var ec persistedExecContext
	if err := json.Unmarshal([]byte(run.ExecContext), &ec); err != nil {
		return fmt.Errorf("the stored context does not decode: %w", err)
	}
	return nil
}

type deliveryOwner int

const (
	deliveredByTheRunsUser deliveryOwner = iota
	deliveredForAnotherUserID
	deliveredWithoutAnIdentity
	deliveredByAnotherIdentity
)

const (
	auditReasonStoredRunOtherUserID   = "task request for a stored workflow run names another user id"
	auditReasonStoredRunNoIdentity    = "task request for a stored workflow run carries no authenticated identity"
	auditReasonStoredRunOtherIdentity = "task request for a stored workflow run is authenticated as another user"
)

func ownerOfDelivery(execContext string, delivered a2a.UserProperties, identity *auth.Identity) deliveryOwner {
	var ec persistedExecContext
	if json.Unmarshal([]byte(execContext), &ec) != nil {
		return deliveredByTheRunsUser
	}
	switch {
	case ec.UserProps.UserID != delivered.UserID:
		return deliveredForAnotherUserID
	case ec.Identity == nil:
		return deliveredByTheRunsUser
	case identity == nil:
		return deliveredWithoutAnIdentity
	case identity.UserID != ec.Identity.UserID:
		return deliveredByAnotherIdentity
	}
	return deliveredByTheRunsUser
}

func (w *WorkflowInstance) refusedForAnotherUser(ctx context.Context, run *wfstore.WorkflowRun, delivered a2a.UserProperties, identity *auth.Identity, redelivered bool, logger *slog.Logger) bool {
	var reason string
	switch ownerOfDelivery(run.ExecContext, delivered, identity) {
	case deliveredByTheRunsUser:
		return false
	case deliveredForAnotherUserID:
		reason = auditReasonStoredRunOtherUserID
		logger.Warn("workflow task request for a stored run names another user id; dropping it",
			"executionID", run.ExecutionID, "redelivered", redelivered)
	case deliveredWithoutAnIdentity:
		reason = auditReasonStoredRunNoIdentity
		logger.Warn("workflow task request for a stored run carries no authenticated identity; dropping it",
			"executionID", run.ExecutionID, "redelivered", redelivered)
	case deliveredByAnotherIdentity:
		reason = auditReasonStoredRunOtherIdentity
		logger.Warn("workflow task request for a stored run is authenticated as another user; dropping it",
			"executionID", run.ExecutionID, "redelivered", redelivered)
	}
	if w.svc == nil || w.svc.AuditLogger() == nil {
		return true
	}
	event := auth.AuthEvent{UserID: delivered.UserID, TaskID: run.TaskID, Success: false, Reason: reason}
	if identity != nil {
		event.UserID, event.CredentialID = identity.UserID, identity.CredentialID
	}
	w.svc.AuditLogger().LogAuth(ctx, event)
	return true
}

func (w *WorkflowInstance) checkpointPurgeLoop(ctx context.Context) {
	every := w.checkpointPurgeEvery
	if every <= 0 {
		every = defaultCheckpointPurgeEvery
	}
	firstWithin := w.checkpointPurgeFirstWithin
	if firstWithin <= 0 {
		firstWithin = defaultCheckpointPurgeFirstWithin
	}
	timer := time.NewTimer(rand.N(min(every, firstWithin)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			w.purgeExpiredCheckpoints(ctx)
			timer.Reset(every)
		}
	}
}

func (w *WorkflowInstance) purgeExpiredCheckpoints(ctx context.Context) {
	runs := w.runRepo()
	if runs == nil {
		return
	}
	now := time.Now()
	held := purgeRuns(ctx, w, now.Add(-checkpointDeadlineMargin).UnixMilli(), runs.DeleteHeldPastDeadline)
	idle := purgeRuns(ctx, w, now.Add(-checkpointMaxIdle).UnixMilli(), runs.DeleteHeldIdleOlderThan)
	ended := purgeRuns(ctx, w, now.Add(-resolvedPausedAge).UnixMilli(), runs.DeleteEndedOlderThan)
	stepReplies := purgeRuns(ctx, w, now.Add(-stepReplyRetention).UnixMilli(), runs.DeleteStepRepliesOlderThan)
	if held > 0 || idle > 0 || ended > 0 || stepReplies > 0 {
		w.logger.Info("workflow: removed stored runs", "heldPastDeadline", held, "heldIdle", idle, "ended", ended, "stepReplies", stepReplies)
	}
}

func purgeRuns(ctx context.Context, w *WorkflowInstance, cutoff int64, del func(context.Context, int64, int) (int64, error)) int64 {
	var total int64
	for ctx.Err() == nil {
		n, err := del(ctx, cutoff, checkpointPurgeBatch)
		total += n
		if err != nil {
			w.logger.Warn("workflow: stored run purge failed; retrying at the next interval", "error", err)
			break
		}
		if n < checkpointPurgeBatch {
			break
		}
	}
	return total
}
