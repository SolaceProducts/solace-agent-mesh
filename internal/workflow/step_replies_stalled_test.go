// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func threeBranchFanout(name string) *WorkflowConfig {
	return &WorkflowConfig{
		Name:      name,
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "fanout", Type: "map", ItemsExpression: []any{"a", "b", "c"}, TemplateNode: "item"},
			{ID: "item", Type: "agent", AgentName: "itemWorker", Timeout: time.Hour},
		},
	}
}

func launchedBranches(t *testing.T, a *checkpointAWE) []string {
	t.Helper()
	var branches []string
	for _, m := range a.brk.snapshot() {
		if m.Topic == a2a.AgentRequestTopic("test-ns", "itemWorker") {
			branches = append(branches, requestIDOfPayload(t, m.Payload))
		}
	}
	if len(branches) != 3 {
		t.Fatalf("launched %d branches, want 3", len(branches))
	}
	return branches
}

type hangFirstStepReplyReader struct {
	next      stepReplyReader
	release   chan struct{}
	calls     atomic.Int32
	finished  atomic.Int32
	unbounded atomic.Int32
}

func (r *hangFirstStepReplyReader) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	defer r.finished.Add(1)
	if r.calls.Add(1) == 1 {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > runWriteTimeout {
			r.unbounded.Add(1)
		}
		return nil, false, fmt.Errorf("get workflow step reply: %w", context.DeadlineExceeded)
	}
	select {
	case <-r.release:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	return r.next.StepReply(ctx, workflowName, subTaskID)
}

func TestCheckpointResume_AStalledReadAtRestoreIsNotRepeatedForEveryReattachedStep(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig { return threeBranchFanout("fanout-stalled") }
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, cfg(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b0c"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	branches := launchedBranches(t, first)
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, reg)
	for i, branch := range branches {
		recordReply(t, second, branch, "result-"+string(rune('a'+i)))
	}
	reader := &hangFirstStepReplyReader{next: second.w.runRepo(), release: make(chan struct{})}
	second.w.stepReplyReader = reader
	second.w.stepReplyRechecks = []time.Duration{time.Millisecond}

	second.deliver(t, taskID, &secondAcks, true)
	readsAtRestore := reader.finished.Load()
	close(reader.release)

	if readsAtRestore != 1 {
		t.Errorf("the restore read the table %d times after the first read hit its deadline, want 1", readsAtRestore)
	}
	if reader.unbounded.Load() != 0 {
		t.Errorf("the stalled read had no deadline of at most %v", runWriteTimeout)
	}
	waitFor(t, "the recheck applies every branch's recorded reply", func() bool {
		final := finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo)
		return final != nil && final.Status.State == a2a.TaskStateCompleted
	})
	if got := second.sendsTo("itemWorker"); got != 0 {
		t.Errorf("restored map dispatched %d branches, want 0", got)
	}
}

type cancelOnReadReader struct {
	cancel context.CancelFunc
	calls  atomic.Int32
}

func (r *cancelOnReadReader) StepReply(ctx context.Context, _, _ string) ([]byte, bool, error) {
	r.calls.Add(1)
	r.cancel()
	return nil, false, ctx.Err()
}

func TestCheckpointResume_AStopDuringARestoreReadSkipsTheOtherReadsAndLogsNoWarning(t *testing.T) {
	t.Parallel()
	cfg := threeBranchFanout("fanout-stopping")
	var logged strings.Builder
	var logMu sync.Mutex
	awe := startCheckpointAWEWith(t, cfg, sharedStoreURL(t),
		&stubServices{brk: &capturingBroker{}, features: flagsOn(features.KeyWorkflowCheckpointResume),
			logger: slog.New(slog.NewTextHandler(&lockedWriter{w: &logged, mu: &logMu}, &slog.HandlerOptions{Level: slog.LevelWarn}))})
	var acks ackCounter
	const taskID = "019e0000-0000-7000-8000-00000c0e0b0d"
	awe.deliver(t, taskID, &acks, false)
	branches := launchedBranches(t, awe)
	exec, _ := awe.w.findExecutionForSubTask(branches[0])
	if exec == nil {
		t.Fatal("the map's branches are not tracked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	reader := &cancelOnReadReader{cancel: cancel}
	awe.w.stepReplyReader = reader

	waiting := awe.w.applyRecordedStepReplies(ctx, exec, branches)

	if len(waiting) != 3 {
		t.Errorf("waiting = %v, want all three branches left for a later check", waiting)
	}
	if got := reader.calls.Load(); got != 1 {
		t.Errorf("read %d times, want 1: the stop must skip the remaining reads", got)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if strings.Contains(logged.String(), "could not read") {
		t.Errorf("a read cut short by a stop logged a warning:\n%s", logged.String())
	}
}

func TestCheckpointResume_AFailedReadAtRestoreDoesNotStopTheReadsOfTheOtherReattachedSteps(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig { return threeBranchFanout("fanout-onefails") }
	dbURL := sharedStoreURL(t)
	reg := flagsOn(features.KeyWorkflowCheckpointResume)
	first := startCheckpointAWE(t, cfg(), dbURL, reg)
	const taskID = "019e0000-0000-7000-8000-00000c0e0b0e"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	branches := launchedBranches(t, first)
	first.kill()

	second := startCheckpointAWE(t, cfg(), dbURL, reg)
	for i, branch := range branches {
		recordReply(t, second, branch, "result-"+string(rune('a'+i)))
	}
	reader := &failFirstStepReplyReader{next: second.w.runRepo()}
	second.w.stepReplyReader = reader
	second.w.stepReplyRechecks = nil
	second.deliver(t, taskID, &secondAcks, true)

	if got := reader.calls.Load(); got != 3 {
		t.Errorf("restore read %d times, want 3: one failed read must not stop the others", got)
	}
}
