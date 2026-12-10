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
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func recordReply(t *testing.T, a *checkpointAWE, subTaskID, text string) {
	t.Helper()
	if err := a.w.runRepo().RecordStepReply(t.Context(), a.w.cfg.Name, subTaskID, stepReplyPayload(t, subTaskID, text)); err != nil {
		t.Fatalf("record step reply: %v", err)
	}
}

func TestCheckpointResume_TheRecordedReplyOfEveryRunningMapBranchIsAppliedOnRestore(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig {
		return &WorkflowConfig{
			Name:      "fanout-recorded",
			Namespace: "test-ns",
			Nodes: []*NodeConfig{
				{ID: "fanout", Type: "map", ItemsExpression: []any{"a", "b", "c"}, TemplateNode: "item"},
				{ID: "item", Type: "agent", AgentName: "itemWorker", Timeout: time.Hour},
			},
		}
	}
	dbURL := sharedStoreURL(t)
	first := startCheckpointAWE(t, cfg(), dbURL, checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0b01"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	var branches []string
	for _, m := range first.brk.snapshot() {
		if m.Topic == a2a.AgentRequestTopic("test-ns", "itemWorker") {
			branches = append(branches, requestIDOfPayload(t, m.Payload))
		}
	}
	if len(branches) != 3 {
		t.Fatalf("first process launched %d branches, want 3", len(branches))
	}
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, checkpointFlag())
	for i, branch := range branches {
		recordReply(t, second, branch, "result-"+string(rune('a'+i)))
	}
	second.deliver(t, taskID, &secondAcks, true)

	if got := second.sendsTo("itemWorker"); got != 0 {
		t.Fatalf("restored map dispatched %d branches whose replies were recorded, want 0", got)
	}
	final := finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("final reply = %+v, want completed from the three recorded replies", final)
	}
}

func requestIDOfPayload(t *testing.T, payload []byte) string {
	t.Helper()
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatalf("parse request: %v", err)
	}
	return req.ID
}

func TestCheckpointResume_ASubWorkflowStepIsReattachedAndItsRecordedReplyApplied(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig {
		return &WorkflowConfig{
			Name:      "parent",
			Namespace: "test-ns",
			Nodes: []*NodeConfig{
				{ID: "child", Type: "workflow", WorkflowName: "childWorkflow", Timeout: time.Hour},
				{ID: "after", Type: "agent", AgentName: "afterAgent", DependsOn: []string{"child"}},
			},
		}
	}
	dbURL := sharedStoreURL(t)
	first := startCheckpointAWE(t, cfg(), dbURL, checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0b02"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	childTask := first.lastSubTaskTo(t, "childWorkflow")
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, checkpointFlag())
	recordReply(t, second, childTask, "child-output")
	second.deliver(t, taskID, &secondAcks, true)

	if got := second.sendsTo("childWorkflow"); got != 0 {
		t.Fatalf("restored run started the sub-workflow again %d times, want 0", got)
	}
	if got := second.sendsTo("afterAgent"); got != 1 {
		t.Fatalf("the step after the sub-workflow dispatched %d times, want 1", got)
	}
	if input := lastInputSentTo(t, second.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "afterAgent")); !strings.Contains(input, "child-output") {
		t.Errorf("the step after the sub-workflow did not get its recorded output: %q", input)
	}
}

func TestCheckpointResume_AnOverdueNodeTimerDoesNotFailAStepWhoseReplyWasRecorded(t *testing.T) {
	t.Parallel()
	cfg := fourStepWorkflow
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, cfg(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b03"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, reg)
	makeNodeTimersOverdue(t, second, taskID)
	recordReply(t, second, running, "output-of-n3")
	second.deliver(t, taskID, &secondAcks, true)

	waitFor(t, "n4 dispatched with n3's recorded reply", func() bool { return second.sendsTo("agent4") == 1 })
	second.answer(t, "agent4", "output-of-n4")
	if final := finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo); final == nil || final.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("final reply = %+v, want completed, not failed by n3's overdue timer", final)
	}
}

func TestCheckpointResume_AReplyRecordedJustAfterTheRestoreIsAppliedByALaterCheck(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b04"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	second.w.stepReplyRechecks = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}
	second.deliver(t, taskID, &secondAcks, true)
	if got := second.sendsTo("agent4"); got != 0 {
		t.Fatalf("n4 dispatched %d times before n3 answered, want 0", got)
	}
	recordReply(t, first, running, "output-of-n3")

	waitFor(t, "n3's reply recorded by another AWE applied", func() bool { return second.sendsTo("agent4") == 1 })
	if got := second.sendsTo("agent3"); got != 0 {
		t.Errorf("n3 dispatched again %d times, want 0", got)
	}
}

func TestStepReply_ASecondCopyOfAFailureReplyCountsOneRetry(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "retrying-copies",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{{
			ID: "flaky", Type: "agent", AgentName: "flakyAgent",
			Retry: &RetryStrategy{Limit: 3, Backoff: &BackoffStrategy{Duration: time.Hour, Factor: 1}},
		}},
	}
	awe := startCheckpointAWE(t, cfg, sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0b05"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	subTaskID := awe.lastSubTaskTo(t, "flakyAgent")

	deliverSubTaskText(t, awe.w, subTaskID, a2a.TaskStateFailed, "transient failure")
	deliverSubTaskText(t, awe.w, subTaskID, a2a.TaskStateFailed, "transient failure")

	exec := executionFor(awe.w, taskID)
	exec.Executor.mu.Lock()
	retries := exec.State.RetryCounts["flaky"]
	exec.Executor.mu.Unlock()
	if retries != 1 {
		t.Errorf("retry count after two copies of one failure reply = %d, want 1", retries)
	}
}

func TestStepReplyCopy_WithInvalidUTF8IsRecordedAsValidText(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	const subTaskID = "sub-invalid-utf8"
	payload := []byte(strings.Replace(string(stepReplyPayload(t, subTaskID, "MARK")), "MARK", "bad\xffbyte", 1))
	var settled settleCounter
	awe.w.recordStepReply(t.Context(), broker.NewDeliveredMessage("m", "", payload,
		func() { settled.acks.n.Add(1) }, func() { settled.nacks.n.Add(1) }))

	if settled.acks.acks() != 1 || settled.nacks.acks() != 0 {
		t.Fatalf("acks %d, nacks %d; want the copy recorded and acknowledged", settled.acks.acks(), settled.nacks.acks())
	}
	recorded, found := recordedStepReply(t, awe.w, subTaskID)
	if !found || !utf8.ValidString(recorded) || !strings.Contains(recorded, "bad\uFFFDbyte") {
		t.Fatalf("recorded copy = %q (found %v), want it stored with the invalid byte replaced", recorded, found)
	}
}

func TestStepReplyCopy_IsAcknowledgedWhenNoCheckpointStoreIsOpen(t *testing.T) {
	t.Parallel()
	w := NewWorkflowInstance(fourStepWorkflow())
	if err := w.Init(t.Context(), nil, &stubServices{brk: &capturingBroker{}}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	var settled settleCounter
	w.recordStepReply(t.Context(), stepReplyCopy(t, w, "sub-no-store", "text", &settled))
	if settled.acks.acks() != 1 || settled.nacks.acks() != 0 {
		t.Fatalf("acks %d, nacks %d; want the copy acknowledged", settled.acks.acks(), settled.nacks.acks())
	}
}

func makeNodeTimersOverdue(t *testing.T, a *checkpointAWE, taskID string) {
	t.Helper()
	row := checkpointOf(t, a, taskID)
	var state WorkflowExecutionState
	if err := json.Unmarshal([]byte(row.StateSnapshot), &state); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	for i := range state.Timers {
		if state.Timers[i].Kind == TimerKindNodeTimeout {
			state.Timers[i].FiresAt = time.Now().Add(-time.Minute)
		}
	}
	b, err := json.Marshal(&state)
	if err != nil {
		t.Fatalf("encode checkpoint: %v", err)
	}
	if _, err := a.w.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_checkpoint SET state_snapshot = ? WHERE execution_id = ?`, string(b), row.ExecutionID); err != nil {
		t.Fatalf("rewrite checkpoint: %v", err)
	}
}

func TestCheckpointResume_ARunThatParksOnATimerWhenItsRecordedReplyIsAppliedKeepsItsTimer(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig {
		return &WorkflowConfig{
			Name:      "prep-then-cool",
			Namespace: "test-ns",
			Nodes: []*NodeConfig{
				{ID: "prep", Type: "agent", AgentName: "prepAgent", Timeout: time.Hour},
				{ID: "cool", Type: NodeTypeTimer, WaitDuration: 300 * time.Millisecond, DependsOn: []string{"prep"}},
			},
		}
	}
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume, features.KeyWorkflowDurableWaits, "workflow_hil_pause_resume")
	first := startCheckpointAWE(t, cfg(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b06"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	prep := first.lastSubTaskTo(t, "prepAgent")
	executionID := checkpointOf(t, first, taskID).ExecutionID
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, reg)
	recordReply(t, second, prep, "prepared")
	second.deliver(t, taskID, &secondAcks, true)

	wakeTopic := a2a.WorkflowWakeTopic("test-ns", "prep-then-cool", executionID)
	waitFor(t, "the parked timer's wake published by the restoring AWE", func() bool {
		return slices.ContainsFunc(second.brk.snapshot(), func(m capturedMessage) bool { return m.Topic == wakeTopic })
	})
}

type failingStepReplyWriter struct {
	next     stepReplyWriter
	failures int32
	calls    atomic.Int32
	onFail   func()
}

func (f *failingStepReplyWriter) RecordStepReply(ctx context.Context, workflowName, subTaskID string, payload []byte) error {
	if f.calls.Add(1) <= f.failures {
		if f.onFail != nil {
			f.onFail()
		}
		return errors.New("database unavailable")
	}
	return f.next.RecordStepReply(ctx, workflowName, subTaskID, payload)
}

func TestStepReplyCopy_IsRecordedWhenTheWriteFailsOnceThenWorks(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	writer := &failingStepReplyWriter{next: awe.w.runRepo(), failures: 1}
	awe.w.stepReplyWriter = writer
	awe.w.stepReplyRecordRetries = []time.Duration{time.Millisecond}

	var settled settleCounter
	awe.w.recordStepReply(t.Context(), stepReplyCopy(t, awe.w, "sub-flaky-write", "text", &settled))

	if settled.acks.acks() != 1 || settled.nacks.acks() != 0 || writer.calls.Load() != 2 {
		t.Fatalf("acks %d, nacks %d, writes %d; want the second write to record the copy and acknowledge it",
			settled.acks.acks(), settled.nacks.acks(), writer.calls.Load())
	}
	if _, found := recordedStepReply(t, awe.w, "sub-flaky-write"); !found {
		t.Fatal("the copy was acknowledged but not recorded")
	}
}

func TestStepReplyCopy_StopsRetryingWhenItsAWEStops(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	ctx, stop := context.WithCancel(t.Context())
	awe.w.stepReplyWriter = &failingStepReplyWriter{next: awe.w.runRepo(), failures: 100, onFail: stop}
	awe.w.stepReplyRecordRetries = []time.Duration{time.Hour}

	var settled settleCounter
	done := make(chan struct{})
	go func() {
		awe.w.recordStepReply(ctx, stepReplyCopy(t, awe.w, "sub-stopping", "text", &settled))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("recording kept waiting out its backoff after the AWE stopped")
	}
	if settled.nacks.acks() != 1 || settled.acks.acks() != 0 {
		t.Fatalf("acks %d, nacks %d; want the copy returned for another delivery", settled.acks.acks(), settled.nacks.acks())
	}
}

type hungStepReplyStore struct {
	calls     atomic.Int32
	unbounded atomic.Int32
}

func (h *hungStepReplyStore) expire(ctx context.Context) error {
	h.calls.Add(1)
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > runWriteTimeout {
		h.unbounded.Add(1)
	}
	return fmt.Errorf("step reply store: %w", context.DeadlineExceeded)
}

func (h *hungStepReplyStore) RecordStepReply(ctx context.Context, _, _ string, _ []byte) error {
	return h.expire(ctx)
}

func (h *hungStepReplyStore) StepReply(ctx context.Context, _, _ string) ([]byte, bool, error) {
	return nil, false, h.expire(ctx)
}

func TestStepReplyCopy_AHungWriteIsCutOffAndTheCopyReturnedToTheQueue(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	writer := &hungStepReplyStore{}
	awe.w.stepReplyWriter = writer
	awe.w.stepReplyRecordRetries = nil

	var settled settleCounter
	done := make(chan struct{})
	go func() {
		awe.w.recordStepReply(t.Context(), stepReplyCopy(t, awe.w, "sub-hung", "text", &settled))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a write that hit its deadline held the step reply consumer")
	}
	if writer.calls.Load() != 1 || writer.unbounded.Load() != 0 {
		t.Errorf("writes %d, without a deadline of at most %v %d; want one bounded write", writer.calls.Load(), runWriteTimeout, writer.unbounded.Load())
	}
	if settled.nacks.acks() != 1 || settled.acks.acks() != 0 {
		t.Fatalf("acks %d, nacks %d; want the copy returned for another delivery", settled.acks.acks(), settled.nacks.acks())
	}
}

func TestCheckpointResume_AHungReadOfARecordedReplyStillLetsTheRestoredRunsTimersFire(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b07"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	reader := &hungStepReplyStore{}
	second.w.stepReplyReader = reader
	second.w.stepReplyRechecks = nil
	makeNodeTimersOverdue(t, second, taskID)
	restored := make(chan struct{})
	go func() {
		second.deliver(t, taskID, &secondAcks, true)
		close(restored)
	}()
	select {
	case <-restored:
	case <-time.After(10 * time.Second):
		t.Fatal("a read that hit its deadline held the restored run's timers")
	}
	if reader.calls.Load() == 0 {
		t.Fatal("the restore never read n3's recorded reply")
	}
	if reader.unbounded.Load() != 0 {
		t.Errorf("%d restore reads had no deadline of at most %v", reader.unbounded.Load(), runWriteTimeout)
	}
	waitFor(t, "n3's overdue node timer ends the run", func() bool {
		return finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo) != nil
	})
	if got := second.sendsTo("agent4"); got != 0 {
		t.Errorf("n4 dispatched %d times, want 0: n3 never answered", got)
	}
}

type recordBetweenChecksReader struct {
	next     stepReplyReader
	calls    atomic.Int32
	onSecond func()
}

func (r *recordBetweenChecksReader) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	payload, found, err := r.next.StepReply(ctx, workflowName, subTaskID)
	if r.calls.Add(1) == 2 {
		r.onSecond()
	}
	return payload, found, err
}

func TestCheckpointResume_AReplyRecordedAfterTheFirstRecheckIsAppliedByTheSecond(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b08"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	payload := stepReplyPayload(t, running, "output-of-n3")
	reader := &recordBetweenChecksReader{next: second.w.runRepo(), onSecond: func() {
		if err := first.w.runRepo().RecordStepReply(context.Background(), first.w.cfg.Name, running, payload); err != nil {
			t.Errorf("record step reply: %v", err)
		}
	}}
	second.w.stepReplyReader = reader
	second.w.stepReplyRechecks = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	second.deliver(t, taskID, &secondAcks, true)

	waitFor(t, "the second recheck applies n3's reply", func() bool { return second.sendsTo("agent4") == 1 })
	if got := reader.calls.Load(); got != 3 {
		t.Errorf("read n3's reply %d times, want 3: the restore, then two rechecks", got)
	}
}

type countingStepReplyReader struct {
	next  stepReplyReader
	calls atomic.Int32
}

func (r *countingStepReplyReader) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	r.calls.Add(1)
	return r.next.StepReply(ctx, workflowName, subTaskID)
}

func TestCheckpointResume_ARestoredStepWhoseReplyWasAlreadyAppliedIsNotReadAgainOrWaitedOn(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b09"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	reader := &countingStepReplyReader{next: second.w.runRepo()}
	second.w.stepReplyReader = reader
	second.w.stepReplyRechecks = nil
	second.deliver(t, taskID, &secondAcks, true)
	exec, _ := second.w.findExecutionForSubTask(running)
	if exec == nil {
		t.Fatal("restore did not re-attach n3")
	}
	readsAtRestore := reader.calls.Load()

	second.answerSubTask(t, running, "output-of-n3")
	waitFor(t, "n4 dispatched from the live reply", func() bool { return second.sendsTo("agent4") == 1 })

	waiting := second.w.applyRecordedStepReplies(t.Context(), exec, []string{running})

	if got := reader.calls.Load() - readsAtRestore; got != 0 {
		t.Errorf("read the table %d times for a step whose reply was already applied, want 0", got)
	}
	if len(waiting) != 0 {
		t.Errorf("waiting = %v, want none: the step's reply was applied", waiting)
	}
	if got := second.sendsTo("agent4"); got != 1 {
		t.Errorf("n4 dispatched %d times, want 1", got)
	}
}

type slowStepReplyReader struct {
	next  stepReplyReader
	delay time.Duration
}

func (r *slowStepReplyReader) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	select {
	case <-time.After(r.delay):
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	return r.next.StepReply(ctx, workflowName, subTaskID)
}

func TestCheckpointResume_AnOverdueNodeTimerWaitsForASlowReadOfTheRecordedReply(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b0a"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	second.w.stepReplyReader = &slowStepReplyReader{next: second.w.runRepo(), delay: 500 * time.Millisecond}
	makeNodeTimersOverdue(t, second, taskID)
	recordReply(t, second, running, "output-of-n3")
	second.deliver(t, taskID, &secondAcks, true)

	waitFor(t, "n4 dispatched with n3's recorded reply", func() bool { return second.sendsTo("agent4") == 1 })
	second.answer(t, "agent4", "output-of-n4")
	if final := finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo); final == nil || final.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("final reply = %+v, want completed, not failed by n3's overdue timer", final)
	}
}

type failFirstStepReplyReader struct {
	next  stepReplyReader
	calls atomic.Int32
}

func (r *failFirstStepReplyReader) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	if r.calls.Add(1) == 1 {
		return nil, false, errors.New("store unavailable")
	}
	return r.next.StepReply(ctx, workflowName, subTaskID)
}

func TestCheckpointResume_AFailedReadAtRestoreIsRetriedByTheRecheck(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b0b"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	running := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	recordReply(t, second, running, "output-of-n3")
	second.w.stepReplyReader = &failFirstStepReplyReader{next: second.w.runRepo()}
	second.w.stepReplyRechecks = []time.Duration{10 * time.Millisecond}
	second.deliver(t, taskID, &secondAcks, true)

	waitFor(t, "the recheck applies n3's recorded reply after the restore-time read failed", func() bool { return second.sendsTo("agent4") == 1 })
}
