// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

type settleCounter struct {
	acks, nacks ackCounter
}

func stepReplyPayload(t *testing.T, subTaskID, text string) []byte {
	t.Helper()
	task := a2a.Task{
		ID:   subTaskID,
		Kind: "task",
		Status: a2a.TaskStatus{
			State:   a2a.TaskStateCompleted,
			Message: &a2a.Message{Kind: "message", Role: a2a.RoleAgent, Parts: []a2a.Part{a2a.NewTextPart(text)}},
		},
	}
	payload, err := json.Marshal(a2a.NewResponse(subTaskID, task))
	if err != nil {
		t.Fatalf("marshal step reply: %v", err)
	}
	return payload
}

func stepReplyCopy(t *testing.T, w *WorkflowInstance, subTaskID, text string, settled *settleCounter) *broker.Message {
	t.Helper()
	return broker.NewDeliveredMessage("copy-"+subTaskID,
		a2a.PeerResponseTopic(w.cfg.Namespace, w.cfg.Name, subTaskID),
		stepReplyPayload(t, subTaskID, text),
		func() { settled.acks.n.Add(1) },
		func() { settled.nacks.n.Add(1) })
}

func recordedStepReply(t *testing.T, w *WorkflowInstance, subTaskID string) (string, bool) {
	t.Helper()
	payload, found, err := w.runRepo().StepReply(t.Context(), w.cfg.Name, subTaskID)
	if err != nil {
		t.Fatalf("read recorded step reply: %v", err)
	}
	return string(payload), found
}

func TestCheckpointResume_AReplyThatArrivedWhileNoAWETrackedTheStepIsAppliedOnRestore(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0a01"

	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	first.answer(t, "agent1", "output-of-n1")
	first.answer(t, "agent2", "output-of-n2")
	runningSubTask := first.lastSubTaskTo(t, "agent3")
	first.kill()

	second := startCheckpointAWE(t, fourStepWorkflow(), dbURL, reg)
	var copySettled settleCounter
	second.w.recordStepReply(t.Context(), stepReplyCopy(t, second.w, runningSubTask, "output-of-n3", &copySettled))
	if copySettled.acks.acks() != 1 || copySettled.nacks.acks() != 0 {
		t.Fatalf("step reply copy with no AWE tracking the step: acks %d, nacks %d; want it recorded and acknowledged once",
			copySettled.acks.acks(), copySettled.nacks.acks())
	}

	second.deliver(t, taskID, &secondAcks, true)

	if got := second.sendsTo("agent3"); got != 0 {
		t.Fatalf("the step whose reply was recorded was dispatched again %d times, want 0", got)
	}
	n4Request := lastInputSentTo(t, second.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "agent4"))
	if !strings.Contains(n4Request, "output-of-n3") {
		t.Fatalf("n4 request does not carry the recorded reply of n3: %q", n4Request)
	}

	if got := second.sendsTo("agent4"); got != 1 {
		t.Fatalf("n4 dispatched %d times after the recorded reply of n3 was applied, want 1", got)
	}
	second.answer(t, "agent4", "output-of-n4")
	if final := finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo); final == nil || final.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("final reply = %+v, want completed", final)
	}
}

func TestStepReplyCopy_OfAStepThisAWETracksIsAppliedAndItsDirectCopyIsDropped(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	const taskID = "019e0000-0000-7000-8000-00000c0e0a02"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	running := awe.lastSubTaskTo(t, "agent1")

	var copySettled settleCounter
	awe.w.recordStepReply(t.Context(), stepReplyCopy(t, awe.w, running, "output-of-n1", &copySettled))
	waitFor(t, "n2 dispatched after the queued copy of n1's reply", func() bool { return awe.sendsTo("agent2") == 1 })
	if payload, found := recordedStepReply(t, awe.w, running); !found || !strings.Contains(payload, "output-of-n1") {
		t.Fatalf("recorded copy = %q (found %v), want n1's reply", payload, found)
	}

	awe.answerSubTask(t, running, "output-of-n1")
	if got := awe.sendsTo("agent2"); got != 1 {
		t.Fatalf("n2 dispatched %d times, want 1", got)
	}
}

func TestStepReplyCopy_IsReturnedToTheQueueWhenItCannotBeRecorded(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	awe.w.stepReplyRecordRetries = []time.Duration{time.Millisecond, time.Millisecond}
	if err := awe.w.pausedDB.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	var settled settleCounter
	awe.w.recordStepReply(t.Context(), stepReplyCopy(t, awe.w, "sub-unrecorded", "text", &settled))

	if settled.acks.acks() != 0 || settled.nacks.acks() != 1 {
		t.Fatalf("copy that could not be recorded: acks %d, nacks %d; want it returned to the queue", settled.acks.acks(), settled.nacks.acks())
	}
}

func TestStepReplyCopy_ThatIsNotAReplyIsAcknowledgedWithoutRecording(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	for name, payload := range map[string]string{
		"not json":    "{",
		"a request":   `{"jsonrpc":"2.0","id":"sub-request","method":"message/send"}`,
		"no reply id": `{"jsonrpc":"2.0","result":{}}`,
	} {
		var settled settleCounter
		awe.w.recordStepReply(t.Context(), broker.NewDeliveredMessage("m", "", []byte(payload),
			func() { settled.acks.n.Add(1) }, func() { settled.nacks.n.Add(1) }))
		if settled.acks.acks() != 1 || settled.nacks.acks() != 0 {
			t.Errorf("%s: acks %d, nacks %d; want acknowledged once", name, settled.acks.acks(), settled.nacks.acks())
		}
	}
	if _, found := recordedStepReply(t, awe.w, "sub-request"); found {
		t.Error("a request on the step reply queue was recorded as a reply")
	}
}

func TestStepReplyQueue_RecordsAReplyPublishedWhileNoAWETracksTheStep(t *testing.T) {
	t.Parallel()
	cfg := fourStepWorkflow()
	cfg.HILDatabaseURL = sharedStoreURL(t)
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	w := NewWorkflowInstance(cfg)
	if err := w.Init(t.Context(), nil, &stubServices{brk: brk, features: flagsOn(features.KeyWorkflowCheckpointResume)}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	startCtx, cancelStart := context.WithCancel(t.Context())
	t.Cleanup(cancelStart)
	if err := w.Start(startCtx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })

	const subTaskID = "sub-published-untracked"
	if err := brk.PublishGuaranteed(t.Context(), a2a.PeerResponseTopic(cfg.Namespace, cfg.Name, subTaskID), &broker.Message{
		Payload: stepReplyPayload(t, subTaskID, "late output"),
	}); err != nil {
		t.Fatalf("publish step reply: %v", err)
	}

	waitFor(t, "the published reply recorded", func() bool {
		payload, found := recordedStepReply(t, w, subTaskID)
		return found && strings.Contains(payload, "late output")
	})
}

func TestWorkflow_StepReplyQueueExistsOnlyWithACheckpointStoreAndRemoveAlwaysDeprovisionsIt(t *testing.T) {
	t.Parallel()
	var lastBroker *countingBroker
	start := func(t *testing.T, dbURL string, flags ...string) (created, deprovisioned []string) {
		t.Helper()
		cfg := fourStepWorkflow()
		cfg.HILDatabaseURL = dbURL
		brk := &countingBroker{}
		lastBroker = brk
		w := NewWorkflowInstance(cfg)
		if err := w.Init(t.Context(), nil, &stubServices{brk: brk, features: flagsOn(flags...)}); err != nil {
			t.Fatalf("Init: %v", err)
		}
		if err := w.Start(t.Context()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if err := w.Remove(context.Background()); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		brk.mu.Lock()
		defer brk.mu.Unlock()
		return slices.Clone(brk.createdQueues), slices.Clone(brk.deprovisionedQueues)
	}
	queueName := a2a.WorkflowStepReplyQueueName("test-ns", "four-steps")

	created, deprovisioned := start(t, sharedStoreURL(t), features.KeyWorkflowCheckpointResume)
	if !slices.Contains(created, queueName) || !slices.Contains(deprovisioned, queueName) {
		t.Errorf("with a checkpoint store: created %v, deprovisioned %v; want %s in both", created, deprovisioned, queueName)
	}
	lastBroker.mu.Lock()
	opts, deleted := lastBroker.queueOptions[queueName], slices.Clone(lastBroker.deletedQueues)
	lastBroker.mu.Unlock()
	if !opts.SilentDiscard || !opts.Named || opts.QuotaMB != stepReplyQueueQuotaMB || opts.Exclusive || opts.Backpressure || opts.MaxRedelivery != broker.DefaultMaxRedelivery || !opts.RespectTTL {
		t.Errorf("step reply queue options = %+v, want named, non-exclusive, without backpressure, %d MB, %d redeliveries, respecting TTL and discarding silently when full", opts, stepReplyQueueQuotaMB, broker.DefaultMaxRedelivery)
	}
	if !slices.Contains(deleted, queueName) {
		t.Errorf("queues released on stop = %v, want %s", deleted, queueName)
	}

	created, deprovisioned = start(t, "", features.KeyWorkflowCheckpointResume)
	if slices.Contains(created, queueName) || !slices.Contains(deprovisioned, queueName) {
		t.Errorf("without a database: created %v, deprovisioned %v; want %s deprovisioned but not created", created, deprovisioned, queueName)
	}

	created, deprovisioned = start(t, sharedStoreURL(t), "workflow_hil_pause_resume")
	if slices.Contains(created, queueName) || !slices.Contains(deprovisioned, queueName) {
		t.Errorf("with a store opened only for approval pauses: created %v, deprovisioned %v; want %s deprovisioned but not created", created, deprovisioned, queueName)
	}
}

func TestCheckpointPurge_RemovesStepRepliesOlderThanTheirRetention(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), flagsOn(features.KeyWorkflowCheckpointResume))
	now := time.Now()
	for subTaskID, age := range map[string]time.Duration{
		"sub-old":    25 * time.Hour,
		"sub-recent": 23 * time.Hour,
	} {
		if _, err := awe.w.pausedDB.ExecContext(t.Context(),
			`INSERT INTO workflow_step_reply (sub_task_id, workflow_name, payload, received_at) VALUES (?, ?, ?, ?)`,
			subTaskID, "four-steps", "{}", now.Add(-age).UnixMilli()); err != nil {
			t.Fatalf("insert step reply: %v", err)
		}
	}

	awe.w.purgeExpiredCheckpoints(t.Context())

	if _, found := recordedStepReply(t, awe.w, "sub-old"); found {
		t.Error("a step reply older than its retention was kept")
	}
	if _, found := recordedStepReply(t, awe.w, "sub-recent"); !found {
		t.Error("a recent step reply was removed")
	}
}

func TestClaimReply_ClaimsEachSubTaskOncePerRun(t *testing.T) {
	t.Parallel()
	run := &DAGExecutor{}
	if !run.claimReply("sub-1") || run.claimReply("sub-1") {
		t.Fatal("want the first claim of a sub-task to succeed and the second to fail")
	}
	if !run.claimReply("sub-2") {
		t.Fatal("claiming one sub-task blocked another")
	}
	rebuilt := &DAGExecutor{}
	if !rebuilt.claimReply("sub-1") {
		t.Fatal("a run rebuilt from its checkpoint could not apply a reply its previous copy had claimed")
	}
}

func TestWorkflow_StartThatFailsAfterCreatingTheStepReplyQueueReleasesIt(t *testing.T) {
	t.Parallel()
	queueName := a2a.WorkflowStepReplyQueueName("test-ns", "four-steps")
	tests := []struct {
		name string
		brk  func() *countingBroker
	}{
		{name: "a later subscription fails", brk: func() *countingBroker {
			return &countingBroker{failSubscribeTo: a2a.WorkflowForwardTopic("test-ns", "four-steps")}
		}},
		{name: "the step reply queue's own subscription fails", brk: func() *countingBroker {
			return &countingBroker{failSubscribeQueue: queueName}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := fourStepWorkflow()
			cfg.HILDatabaseURL = sharedStoreURL(t)
			brk := tt.brk()
			w := NewWorkflowInstance(cfg)
			if err := w.Init(t.Context(), nil, &stubServices{brk: brk, features: flagsOn(features.KeyWorkflowCheckpointResume, "workflow_hil_pause_resume")}); err != nil {
				t.Fatalf("Init: %v", err)
			}
			if err := w.Start(t.Context()); err == nil {
				t.Fatal("Start succeeded although a subscription failed")
			}
			brk.mu.Lock()
			created, deleted := slices.Clone(brk.createdQueues), slices.Clone(brk.deletedQueues)
			brk.mu.Unlock()
			if !slices.Contains(created, queueName) || !slices.Contains(deleted, queueName) || w.stepReplyQueue != nil {
				t.Errorf("created %v, deleted %v, still bound %v; want the step reply queue created and released", created, deleted, w.stepReplyQueue != nil)
			}
		})
	}
}

func TestStepReplyRechecks_LookAtLeastTwiceOverHalfAMinute(t *testing.T) {
	t.Parallel()
	var total time.Duration
	for _, delay := range defaultStepReplyRechecks {
		total += delay
	}
	if len(defaultStepReplyRechecks) < 2 || total < 30*time.Second {
		t.Fatalf("default rechecks = %v, want at least two spanning half a minute", defaultStepReplyRechecks)
	}
}
