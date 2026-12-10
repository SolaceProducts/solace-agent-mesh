// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"go.opentelemetry.io/otel/codes"
)

type sessionReadFailingStore struct {
	session.Store

	sessionReadFailures atomic.Int32
	failedReads         atomic.Int32
	duringFailedRead    func()

	readsThatHang atomic.Int32
	hungReads     atomic.Int32
}

func (s *sessionReadFailingStore) Get(ctx context.Context, appName, userID, sessionID string) (*session.Session, error) {
	if s.readsThatHang.Add(-1) >= 0 {
		s.hungReads.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if s.sessionReadFailures.Add(-1) >= 0 {
		s.failedReads.Add(1)
		if s.duringFailedRead != nil {
			s.duringFailedRead()
		}
		return nil, errStoreBlip
	}
	return s.Store.Get(ctx, appName, userID, sessionID)
}

func (s *sessionReadFailingStore) ReleaseOwnership(ctx context.Context, taskID, ownerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Store.ReleaseOwnership(ctx, taskID, ownerID)
}

func (s *sessionReadFailingStore) CheckpointOwner(ctx context.Context, taskID string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	return s.Store.CheckpointOwner(ctx, taskID)
}

const (
	peerAnswerText         = "peer finished the work"
	sessionReadAlwaysFails = 1 << 20
	sessionRecheckInTests  = 2 * time.Millisecond
)

func retriesSessionReads(retries int) func(*Agent) {
	return retriesSessionReadsAfter(retries, time.Millisecond)
}

func retriesSessionReadsAfter(retries int, wait time.Duration) func(*Agent) {
	return func(a *Agent) {
		a.resumeSessionRetryWaits = slices.Repeat([]time.Duration{wait}, retries)
		a.resumeSessionRecheckInterval = sessionRecheckInTests
	}
}

func resumeEndedAndTaskLetGo(replica *Agent, taskID string) func() bool {
	return func() bool {
		return replica.inFlightCount() == 0 && replica.pausedTasks.Load(taskID) == nil
	}
}

func answeredAndCheckpointed(t *testing.T, store session.Store, owner *Agent) (string, *TaskExecutionState) {
	t.Helper()
	taskID, state := pausedAndCheckpointed(t, store, owner)
	owner.checkpoints.recordResult(t.Context(), taskID, state.PendingCalls["tc-1"], tool.OK(peerAnswerText))
	state.SyncResults[0] = tool.OK(peerAnswerText)
	state.PendingCalls = map[string]*PendingToolCall{}
	state.TotalPending = 0
	return taskID, state
}

func cancelledAnswerOn(brk *mockBroker) func() bool {
	return func() bool {
		for _, m := range publishedOn(brk, resumedReplyTopic) {
			if strings.Contains(string(m.payload), "canceled") {
				return true
			}
		}
		return false
	}
}

func resumeEnded(replica *Agent, state *TaskExecutionState) func() bool {
	return func() bool {
		return replica.inFlightCount() == 0 && !state.resuming.Load()
	}
}

func assertCancelledOnce(t *testing.T, store session.Store, replica *Agent, brk *mockBroker, state *TaskExecutionState) {
	t.Helper()
	if !waitUntil(cancelledAnswerOn(brk)) {
		t.Fatalf("the cancelled task got no cancelled answer; reply = %+v", replyOnTopic(brk, resumedReplyTopic))
	}
	if !waitUntil(checkpointRemoved(t, store, state.TaskID)) {
		t.Fatal("the cancelled task kept its checkpoint, so a replica can adopt and run it")
	}
	if !waitUntil(resumeEnded(replica, state)) {
		t.Fatal("the cancelled task's resume never ended")
	}
	if got := len(publishedOn(brk, resumedReplyTopic)); got != 1 {
		t.Errorf("the cancelled task was answered %d times, want once", got)
	}
}

func checkpointRemoved(t *testing.T, store session.Store, taskID string) func() bool {
	return func() bool {
		_, exists, err := store.CheckpointOwner(t.Context(), taskID)
		return err == nil && !exists
	}
}

func TestResumeWhoseSessionReadFailsAtFirstReadsAgainAndFinishesTheTask(t *testing.T) {
	t.Parallel()
	const failures = 2
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReads(failures))
	taskID, _ := answeredAndCheckpointed(t, base, owner)
	blipping.sessionReadFailures.Store(failures)

	owner.ResumeTask(taskID)

	assertResumedToCompletion(t, owner, ownerLLM, ownerBrk, taskID, peerAnswerText)
	if got := blipping.failedReads.Load(); got != failures {
		t.Errorf("the resume met %d failed session reads, want %d: the test did not exercise the retry", got, failures)
	}
}

func TestResumeWhoseSessionNeverReadsFailsTheTaskOnceItsRetriesAreSpent(t *testing.T) {
	t.Parallel()
	const retries = 2
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReads(retries))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)

	owner.ResumeTask(taskID)

	if !waitUntil(func() bool { return replyOnTopic(ownerBrk, resumedReplyTopic) != nil }) {
		t.Fatal("a task whose session never reads got no answer; its caller would wait for ever")
	}
	if resp := replyOnTopic(ownerBrk, resumedReplyTopic); resp.Error == nil || resp.Error.Code != -32603 || !strings.Contains(resp.Error.Message, "its session could not be loaded") {
		t.Errorf("reply = %+v, want error -32603 that says the session could not be loaded", resp)
	}
	if got := blipping.failedReads.Load(); got != retries+1 {
		t.Errorf("the session was read %d times, want the first read and %d retries", got, retries)
	}
	if !waitUntil(checkpointRemoved(t, base, taskID)) {
		t.Error("the failed task kept its checkpoint")
	}
	if !waitUntil(resumeEnded(owner, state)) {
		t.Fatal("the failed task's resume never ended")
	}
	if got := len(publishedOn(ownerBrk, resumedReplyTopic)); got != 1 {
		t.Errorf("the failed task was answered %d times, want once", got)
	}
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("the task ran %d LLM calls without its session", got)
	}
}

func TestProcessStoppingWhileAResumeReadsItsSessionLeavesTheTaskToItsSuccessor(t *testing.T) {
	exp := installTurnTestTracing(t)
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReads(3))
	survivor, survivorLLM, survivorBrk := replicaOf(t, base, "survivor")
	taskID, state := answeredAndCheckpointed(t, base, owner)
	running, stopProcess := context.WithCancel(t.Context())
	owner.runCtx = running
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
	blipping.duringFailedRead = func() {
		owner.exitingProcess.Store(true)
		stopProcess()
	}

	owner.resumeTaskExecution(state)

	if got := blipping.failedReads.Load(); got != 1 {
		t.Errorf("the stopping process read the session %d times, want 1: it must not wait out its retries", got)
	}
	if resp := replyOnTopic(ownerBrk, resumedReplyTopic); resp != nil {
		t.Errorf("the stopping process answered the caller with %+v; the task was resumable", resp.Error)
	}
	if holder, exists, err := base.CheckpointOwner(t.Context(), taskID); err != nil || !exists || holder != "" {
		t.Fatalf("checkpoint exists = %v, holder = %q (err %v), want it kept and released for the successor", exists, holder, err)
	}
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("the stopping process ran %d LLM calls", got)
	}
	turn := requireOneTurnSpan(t, exp, taskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) || hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) {
		t.Errorf("handed_off=%v cancelled=%v, want a handoff and no cancel",
			hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff), hasTrueAttr(turn, tracing.AttrSAMTurnCancelled))
	}

	survivor.resumeAbandonedCheckpoints(context.Background(), time.Now())

	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, taskID, peerAnswerText)
}

func TestResumeOfATaskWithNoCheckpointReadsItsSessionOnceAndFailsTheTask(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		duringFailedRead func(*Agent)
	}{
		{"while the agent runs", func(*Agent) {}},
		{"while the agent stops", func(owner *Agent) {
			owner.stopping.Store(true)
			owner.exitingProcess.Store(true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := session.NewMemoryStore()
			blipping := &sessionReadFailingStore{Store: base}
			owner, _, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReads(3))
			_, state := answeredAndCheckpointed(t, base, owner)
			state.checkpointed.Store(false)
			blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
			blipping.duringFailedRead = func() { tc.duringFailedRead(owner) }

			owner.resumeTaskExecution(state)

			resp := replyOnTopic(ownerBrk, resumedReplyTopic)
			if resp == nil {
				t.Fatal("a task with no checkpoint got no answer; no other replica can resume it")
			}
			if resp.Error == nil || !strings.Contains(resp.Error.Message, "its session could not be loaded") {
				t.Errorf("reply = %+v, want the error that says the session could not be loaded", resp)
			}
			if got := blipping.failedReads.Load(); got != 1 {
				t.Errorf("the session was read %d times, want 1: a task with no checkpoint is answered at once", got)
			}
		})
	}
}

func TestStopWhileAResumeWaitsToReadItsSessionAgainReleasesTheTaskWithoutWaiting(t *testing.T) {
	const stopsWellWithin = 5 * time.Second
	for _, tc := range []struct {
		name          string
		stop          func(*Agent, context.Context) error
		handsTurnOver bool
	}{
		{"process exit", (*Agent).StopForProcessExit, true},
		{"replaced by a new copy", (*Agent).StopForReplace, true},
		{"agent stopped", (*Agent).Stop, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			base := session.NewMemoryStore()
			blipping := &sessionReadFailingStore{Store: base}
			owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
			survivor, survivorLLM, survivorBrk := replicaOf(t, base, "survivor")
			taskID, _ := answeredAndCheckpointed(t, base, owner)
			blipping.sessionReadFailures.Store(1)
			owner.ResumeTask(taskID)
			if !waitUntil(func() bool { return blipping.failedReads.Load() == 1 }) {
				t.Fatal("the resume never read its session")
			}

			stopCtx, cancel := context.WithTimeout(t.Context(), 2*stopsWellWithin)
			defer cancel()
			started := time.Now()
			if err := tc.stop(owner, stopCtx); err != nil {
				t.Fatalf("stop: %v", err)
			}

			if took := time.Since(started); took > stopsWellWithin {
				t.Errorf("the stop took %s, want under %s: a resume waiting an hour for its next session read held it", took, stopsWellWithin)
			}
			if !waitUntil(func() bool {
				holder, exists, err := base.CheckpointOwner(t.Context(), taskID)
				return err == nil && exists && holder == ""
			}) {
				holder, exists, err := base.CheckpointOwner(t.Context(), taskID)
				t.Fatalf("checkpoint exists = %v, holder = %q (err %v), want it kept and released for the successor", exists, holder, err)
			}
			if !waitUntil(resumeEndedAndTaskLetGo(owner, taskID)) {
				t.Fatal("the resume never ended with the task let go")
			}
			if resp := replyOnTopic(ownerBrk, resumedReplyTopic); resp != nil {
				t.Errorf("the stopping agent answered the caller with %+v; the task was resumable", resp.Error)
			}
			if got := len(ownerLLM.getCalls()); got != 0 {
				t.Errorf("the stopping agent ran %d LLM calls", got)
			}
			turn := requireOneTurnSpan(t, exp, taskID)
			if handedOff := hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff); handedOff != tc.handsTurnOver || hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) == tc.handsTurnOver {
				t.Errorf("handed_off=%v cancelled=%v, want handed_off=%v and cancelled=%v",
					handedOff, hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), tc.handsTurnOver, !tc.handsTurnOver)
			}

			survivor.resumeAbandonedCheckpoints(context.Background(), time.Now())

			assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, taskID, peerAnswerText)
		})
	}
}

const taskSuccessor = "successor"

func takenOverBySuccessor(store session.Store, owner *Agent, taskID string) error {
	if err := store.ReleaseOwnership(context.Background(), taskID, owner.checkpoints.ownerID); err != nil {
		return err
	}
	_, err := store.AdoptCheckpoint(context.Background(), taskID, taskSuccessor, time.Now(), checkpointLease, checkpointTakeoverAfter, false)
	return err
}

func TestTaskTakenOverWhileAResumeWaitsToReadItsSessionAgainIsLeftToItsNewOwner(t *testing.T) {
	for _, tc := range []struct {
		name            string
		ownerLearnsOfIt func(owner *Agent, state *TaskExecutionState)
	}{
		{"and the lease renewal stops the turn", func(owner *Agent, _ *TaskExecutionState) {
			owner.renewOwnedLeases(context.Background(), time.Now())
		}},
		{"and only the task's own mark says so", func(_ *Agent, state *TaskExecutionState) {
			state.Fenced.Store(true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			base := session.NewMemoryStore()
			blipping := &sessionReadFailingStore{Store: base}
			owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
			taskID, state := answeredAndCheckpointed(t, base, owner)
			blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
			owner.ResumeTask(taskID)
			if !waitUntil(func() bool { return blipping.failedReads.Load() >= 1 }) {
				t.Fatal("the resume never read its session")
			}

			if err := takenOverBySuccessor(base, owner, taskID); err != nil {
				t.Fatalf("take the task over: %v", err)
			}
			tc.ownerLearnsOfIt(owner, state)

			if !waitUntil(resumeEnded(owner, state)) {
				t.Fatal("the resume did not end before its next read, an hour away")
			}
			if turn := requireOneTurnSpan(t, exp, taskID); !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || turn.Status.Code == codes.Error {
				t.Errorf("cancelled=%v status=%v, want the turn ended as stopped and not as a failure: a takeover is not an error",
					hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), turn.Status.Code)
			}
			if holder, exists, err := base.CheckpointOwner(t.Context(), taskID); err != nil || !exists || holder != taskSuccessor {
				t.Errorf("checkpoint exists = %v, holder = %q (err %v), want it kept by %q: the replica that lost the task must not touch it", exists, holder, err, taskSuccessor)
			}
			if published := publishedOn(ownerBrk, resumedReplyTopic); len(published) != 0 {
				t.Errorf("the replica that lost the task published %d messages to its caller, the first %s", len(published), published[0].payload)
			}
			if got := blipping.failedReads.Load(); got != 1 {
				t.Errorf("the replica that lost the task read its session %d times, want 1", got)
			}
			if got := len(ownerLLM.getCalls()); got != 0 {
				t.Errorf("the replica that lost the task ran %d LLM calls", got)
			}
		})
	}
}

func TestTaskTakenOverAsItsProcessStopsIsLeftToItsNewOwnerAndNotHandedOff(t *testing.T) {
	exp := installTurnTestTracing(t)
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
	var takeoverThenStop sync.Once
	var takeoverErr error
	blipping.duringFailedRead = func() {
		takeoverThenStop.Do(func() {
			takeoverErr = takenOverBySuccessor(base, owner, taskID)
			state.Fenced.Store(true)
			owner.stopping.Store(true)
			owner.exitingProcess.Store(true)
		})
	}

	owner.ResumeTask(taskID)

	if !waitUntil(func() bool { return blipping.failedReads.Load() >= 1 }) {
		t.Fatal("the resume never read its session")
	}
	if !waitUntil(resumeEnded(owner, state)) {
		t.Fatal("the resume did not end before its next read, an hour away")
	}
	if takeoverErr != nil {
		t.Fatalf("take the task over: %v", takeoverErr)
	}
	if turn := requireOneTurnSpan(t, exp, taskID); !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("cancelled=%v handed_off=%v, want the turn ended as stopped: this process no longer had the task to hand off",
			hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff))
	}
	if holder, exists, err := base.CheckpointOwner(t.Context(), taskID); err != nil || !exists || holder != taskSuccessor {
		t.Errorf("checkpoint exists = %v, holder = %q (err %v), want it kept by %q", exists, holder, err, taskSuccessor)
	}
	if published := publishedOn(ownerBrk, resumedReplyTopic); len(published) != 0 {
		t.Errorf("the replica that lost the task published %d messages to its caller, the first %s", len(published), published[0].payload)
	}
	if owner.pausedTasks.Load(taskID) == nil {
		t.Error("the stop path let go of a task this process had already lost")
	}
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("the replica that lost the task ran %d LLM calls", got)
	}
}

func TestCancelOfATaskTakenOverWhileAResumeReadsItsSessionCancelsItAtItsNewOwner(t *testing.T) {
	t.Parallel()
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
	var cancelThenTakeover sync.Once
	var takeoverErr error
	blipping.duringFailedRead = func() {
		cancelThenTakeover.Do(func() {
			owner.cancelHere(taskID)
			takeoverErr = takenOverBySuccessor(base, owner, taskID)
			owner.renewOwnedLeases(context.Background(), time.Now())
		})
	}

	owner.ResumeTask(taskID)

	assertCancelledOnce(t, base, owner, ownerBrk, state)
	if takeoverErr != nil {
		t.Fatalf("take the task over: %v", takeoverErr)
	}
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("a cancelled task ran %d LLM calls", got)
	}
}

func TestCancelThatArrivesWithAProcessStopStillCancelsTheTask(t *testing.T) {
	t.Parallel()
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	running, stopProcess := context.WithCancel(t.Context())
	owner.runCtx = running
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
	var stopAndCancel sync.Once
	blipping.duringFailedRead = func() {
		stopAndCancel.Do(func() {
			owner.exitingProcess.Store(true)
			stopProcess()
			owner.cancelHere(taskID)
		})
	}

	owner.ResumeTask(taskID)

	assertCancelledOnce(t, base, owner, ownerBrk, state)
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("a cancelled task ran %d LLM calls", got)
	}
}

func TestCancelWhileAResumeReadsItsSessionCancelsTheTask(t *testing.T) {
	exp := installTurnTestTracing(t)
	base := session.NewMemoryStore()
	blipping := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	blipping.sessionReadFailures.Store(sessionReadAlwaysFails)
	blipping.duringFailedRead = func() { owner.cancelHere(taskID) }

	owner.ResumeTask(taskID)

	assertCancelledOnce(t, base, owner, ownerBrk, state)
	if turn := requireOneTurnSpan(t, exp, taskID); !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff) {
		t.Errorf("cancelled=%v handed_off=%v, want a cancel and no handoff",
			hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), hasTrueAttr(turn, tracing.AttrSAMTurnHandedOff))
	}
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("a cancelled task ran %d LLM calls", got)
	}
}

func TestCancelWhileAResumeWaitsToReadItsSessionAgainCancelsTheTaskWithoutWaiting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cancel func(owner *Agent, state *TaskExecutionState)
	}{
		{"a cancel that stops the turn", func(owner *Agent, state *TaskExecutionState) { owner.cancelHere(state.TaskID) }},
		{"a cancel only recorded on the task", func(_ *Agent, state *TaskExecutionState) { state.Cancelled.Store(true) }},
		{"a cancel that only stops the turn", func(owner *Agent, state *TaskExecutionState) { owner.cancelActiveEntry(state.TaskID) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := session.NewMemoryStore()
			blipping := &sessionReadFailingStore{Store: base}
			owner, ownerLLM, ownerBrk := replicaOf(t, blipping, "owner", retriesSessionReadsAfter(3, time.Hour))
			taskID, state := answeredAndCheckpointed(t, base, owner)
			blipping.sessionReadFailures.Store(1)
			owner.ResumeTask(taskID)
			if !waitUntil(func() bool { return blipping.failedReads.Load() == 1 }) {
				t.Fatal("the resume never read its session")
			}

			tc.cancel(owner, state)

			assertCancelledOnce(t, base, owner, ownerBrk, state)
			if got := len(ownerLLM.getCalls()); got != 0 {
				t.Errorf("a cancelled task ran %d LLM calls", got)
			}
		})
	}
}

func TestCancelEndsAResumeWhoseSessionReadHangs(t *testing.T) {
	t.Parallel()
	base := session.NewMemoryStore()
	hanging := &sessionReadFailingStore{Store: base}
	owner, ownerLLM, ownerBrk := replicaOf(t, hanging, "owner", retriesSessionReads(3))
	taskID, state := answeredAndCheckpointed(t, base, owner)
	hanging.readsThatHang.Store(1)
	owner.ResumeTask(taskID)
	if !waitUntil(func() bool { return hanging.hungReads.Load() == 1 }) {
		t.Fatal("the resume never read its session")
	}

	owner.cancelHere(taskID)

	assertCancelledOnce(t, base, owner, ownerBrk, state)
	if got := len(ownerLLM.getCalls()); got != 0 {
		t.Errorf("a cancelled task ran %d LLM calls", got)
	}
}

func TestAResumeWaitsLongerBetweenEachSessionRead(t *testing.T) {
	t.Parallel()
	agent := &Agent{}
	state := &TaskExecutionState{}
	state.checkpointed.Store(true)

	waits := agent.sessionReadRetryWaits(state)

	if len(waits) == 0 {
		t.Fatal("a resume does not retry its session read")
	}
	var total time.Duration
	for i, wait := range waits {
		if i > 0 && wait <= waits[i-1] {
			t.Errorf("wait %d is %s after %s, want each wait longer than the one before", i, wait, waits[i-1])
		}
		total += wait
	}
	if total < 10*time.Second || total > time.Minute {
		t.Errorf("a resume retries its session read for %s in all, want between 10 s and a minute: long enough for a store to recover, short enough that a caller is not left waiting", total)
	}
	if recheck := agent.sessionRetryRecheckInterval(); recheck <= 0 || recheck > time.Second {
		t.Errorf("a waiting resume looks for a stop, a takeover or a cancel every %s, want within a second", recheck)
	}
}
