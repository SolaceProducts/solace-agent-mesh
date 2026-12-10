// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const openQuestionsField = `"open_questions"`

func askingWorkflow() *WorkflowConfig {
	return &WorkflowConfig{
		Name:      "asking",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "ask", Type: "agent", AgentName: askerAgent, Timeout: time.Hour},
		},
	}
}

func (a *checkpointAWE) stepAsksItsQuestion(t *testing.T, subTaskID string) {
	t.Helper()
	a.w.forwardSubTaskStatus(t.Context(), &broker.Message{
		Topic:   "test-ns/a2a/v1/agent/status/asking/" + subTaskID,
		Payload: questionStatus(t, subTaskID),
	})
}

func (a *checkpointAWE) personAnswers(t *testing.T, taskID string) {
	t.Helper()
	a.answersAs(t, taskID, "alice")
}

func (a *checkpointAWE) answersAs(t *testing.T, taskID, userID string) {
	t.Helper()
	answer := delegatorAnswer(t, taskID, userID)
	a.w.handleTaskRequest(t.Context(), mustParseRequest(t, answer.Payload), answer)
}

func (a *checkpointAWE) whenTheQuestionIsShown(react func()) *atomic.Bool {
	var shown atomic.Bool
	a.brk.publishHook = func(topic string) error {
		if topic == checkpointStatusTopic && shown.CompareAndSwap(false, true) {
			react()
		}
		return nil
	}
	return &shown
}

func (a *checkpointAWE) questionIsStored(t *testing.T, taskID string) bool {
	t.Helper()
	return strings.Contains(checkpointSnapshotOf(t, a, taskID), openQuestionsField)
}

func (a *checkpointAWE) answersForwardedToTheAsker() int {
	forwarded := 0
	for _, m := range a.brk.snapshot() {
		if m.Topic == a2a.AgentRequestTopic("test-ns", askerAgent) && strings.Contains(string(m.Payload), "user_input_response") {
			forwarded++
		}
	}
	return forwarded
}

func TestCheckpointResume_AnswerToAQuestionAStepAskedBeforeTheAWEDiedReachesThatStep(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	first := startCheckpointAWE(t, askingWorkflow(), dbURL, checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0301"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	asking := first.lastSubTaskTo(t, askerAgent)
	first.stepAsksItsQuestion(t, asking)
	first.kill()

	second := startCheckpointAWE(t, askingWorkflow(), dbURL, checkpointFlag())
	second.deliver(t, taskID, &secondAcks, true)
	if got := second.sendsTo(askerAgent); got != 0 {
		t.Fatalf("restored run sent the asking step %d more times, want 0: the step is still running", got)
	}
	second.personAnswers(t, taskID)

	sent := dispatchedTo(t, second.brk, a2a.AgentRequestTopic("test-ns", askerAgent))
	if len(sent) != 1 {
		t.Fatalf("answers forwarded to the asking step after the restore = %d, want 1: the step waits for an answer that was dropped", len(sent))
	}
	if got := mustParseRequest(t, sent[0].Payload); got.ID != asking {
		t.Errorf("forwarded answer names sub-task %q, want the asking step %q", got.ID, asking)
	}
	if !containsRequestID(t, sent[0].Payload, questionRequestID) {
		t.Errorf("forwarded answer does not carry request_id %q: %s", questionRequestID, sent[0].Payload)
	}
	if strings.Contains(checkpointSnapshotOf(t, second, taskID), openQuestionsField) {
		t.Error("the answered question is still stored with the run, so a second answer would be forwarded again after another restore")
	}
}

func TestCheckpointResume_AStepsQuestionIsStoredBeforeItIsShownToThePerson(t *testing.T) {
	t.Parallel()
	a := startCheckpointAWE(t, askingWorkflow(), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0321"
	var acks ackCounter
	a.deliver(t, taskID, &acks, false)
	asking := a.lastSubTaskTo(t, askerAgent)
	storedWhenShown := false
	shown := a.whenTheQuestionIsShown(func() { storedWhenShown = a.questionIsStored(t, taskID) })

	a.stepAsksItsQuestion(t, asking)

	if !shown.Load() {
		t.Fatal("the question was never forwarded to the person")
	}
	if !storedWhenShown {
		t.Error("the question was shown before it was stored with the run: an AWE that dies right after showing it drops the answer")
	}
}

func TestCheckpointResume_AnswerGivenTheMomentTheQuestionIsShownLeavesNoStoredQuestion(t *testing.T) {
	t.Parallel()
	a := startCheckpointAWE(t, askingWorkflow(), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0322"
	var acks ackCounter
	a.deliver(t, taskID, &acks, false)
	asking := a.lastSubTaskTo(t, askerAgent)
	shown := a.whenTheQuestionIsShown(func() { a.personAnswers(t, taskID) })

	a.stepAsksItsQuestion(t, asking)

	if !shown.Load() {
		t.Fatal("the question was never forwarded to the person")
	}
	if got := a.answersForwardedToTheAsker(); got != 1 {
		t.Fatalf("answers forwarded to the asking step = %d, want 1", got)
	}
	if a.questionIsStored(t, taskID) {
		t.Error("the answered question is stored with the run, so the same answer delivered again after a restore would reach the step twice")
	}
}

func TestCheckpointResume_AnswerThatDoesNotReachTheStepLeavesItsQuestionStored(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		taskID string
		answer func(*testing.T, *checkpointAWE, string)
	}{
		{"from someone who does not own the run", "019e0000-0000-7000-8000-00000c0e0323", func(t *testing.T, a *checkpointAWE, taskID string) {
			a.answersAs(t, taskID, "bob")
		}},
		{"that the broker refuses to carry to the step", "019e0000-0000-7000-8000-00000c0e0324", func(t *testing.T, a *checkpointAWE, taskID string) {
			a.brk.publishHook = func(topic string) error {
				if topic == a2a.AgentRequestTopic("test-ns", askerAgent) {
					return errors.New("broker unavailable")
				}
				return nil
			}
			a.personAnswers(t, taskID)
			a.brk.publishHook = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := startCheckpointAWE(t, askingWorkflow(), sharedStoreURL(t), checkpointFlag())
			var acks ackCounter
			a.deliver(t, tc.taskID, &acks, false)
			a.stepAsksItsQuestion(t, a.lastSubTaskTo(t, askerAgent))

			tc.answer(t, a, tc.taskID)

			if got := a.answersForwardedToTheAsker(); got != 0 {
				t.Fatalf("answers forwarded to the asking step = %d, want 0", got)
			}
			if !a.questionIsStored(t, tc.taskID) {
				t.Fatal("the question is no longer stored though no answer reached the step: after a restore the real answer would be dropped")
			}

			a.personAnswers(t, tc.taskID)

			if got := a.answersForwardedToTheAsker(); got != 1 {
				t.Errorf("answers forwarded to the asking step after the owner answered = %d, want 1", got)
			}
			if a.questionIsStored(t, tc.taskID) {
				t.Error("the answered question is still stored with the run")
			}
		})
	}
}

func TestCheckpointResume_QuestionOfAStepThatFailedAndWaitsToBeRetriedIsNotKept(t *testing.T) {
	t.Parallel()
	cfg := askingWorkflow()
	cfg.Nodes[0].Retry = &RetryStrategy{Limit: 2, RetryPolicy: "Always", Backoff: &BackoffStrategy{Duration: time.Hour}}
	a := startCheckpointAWE(t, cfg, sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0325"
	var acks ackCounter
	a.deliver(t, taskID, &acks, false)
	asking := a.lastSubTaskTo(t, askerAgent)
	a.stepAsksItsQuestion(t, asking)
	if !a.questionIsStored(t, taskID) {
		t.Fatal("the open question was not written with the run's checkpoint")
	}

	deliverSubTaskText(t, a.w, asking, a2a.TaskStateFailed, "the agent gave up")

	if a.w.residentRun(taskID) == nil {
		t.Fatal("the run ended instead of waiting to retry its step")
	}
	if a.questionIsStored(t, taskID) {
		t.Error("the question of an attempt that failed is still stored with the run")
	}

	a.stepAsksItsQuestion(t, asking)

	if a.questionIsStored(t, taskID) {
		t.Error("a question the failed attempt asked late was stored with the run, though the step no longer waits for that attempt")
	}
}

func TestCheckpointResume_QuestionOfAStepThatFinishedIsNotKept(t *testing.T) {
	t.Parallel()
	cfg := askingWorkflow()
	cfg.Nodes = append(cfg.Nodes, &NodeConfig{ID: "after", Type: "agent", AgentName: "followUp", DependsOn: []string{"ask"}, Timeout: time.Hour})
	a := startCheckpointAWE(t, cfg, sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e0302"
	var acks ackCounter
	a.deliver(t, taskID, &acks, false)
	asking := a.lastSubTaskTo(t, askerAgent)
	a.stepAsksItsQuestion(t, asking)
	if !strings.Contains(checkpointSnapshotOf(t, a, taskID), openQuestionsField) {
		t.Fatal("the open question was not written with the run's checkpoint")
	}

	a.answerSubTask(t, asking, "answered another way")

	if strings.Contains(checkpointSnapshotOf(t, a, taskID), openQuestionsField) {
		t.Error("the question of a step that finished is still stored with the run")
	}

	a.stepAsksItsQuestion(t, asking)

	if a.questionIsStored(t, taskID) {
		t.Error("a question the finished step asked late was stored with the run; nothing would ever close it")
	}
}

func TestOpenQuestion_IsStoredOnlyWhileItsStepStillWaitsForTheSubTaskThatAsked(t *testing.T) {
	t.Parallel()
	const asker = "sub-asker"
	mapBranches := []BranchInfo{{Index: 0, SubTaskID: "sub-other", Type: "map"}, {Index: 1, SubTaskID: asker, Type: "map"}}
	for _, tc := range []struct {
		name       string
		arrange    func(*WorkflowExecutionState)
		wantStored bool
	}{
		{"a step that is running", func(s *WorkflowExecutionState) {
			s.AddPending("step")
		}, true},
		{"a step that finished", func(s *WorkflowExecutionState) {
			s.CompletedNodes["step"] = asker
		}, false},
		{"a step that failed and waits to be retried", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.AddTimer(Timer{Kind: TimerKindRetry, NodeID: "step"})
		}, false},
		{"a running step while another step waits to be retried", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.AddTimer(Timer{Kind: TimerKindRetry, NodeID: "other"})
		}, true},
		{"a map branch that is running beside one that is done", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = mapBranches
			s.Metadata["step_done"] = []bool{true, false}
		}, true},
		{"a map branch that is done beside one that is running", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = mapBranches
			s.Metadata["step_done"] = []bool{false, true}
		}, false},
		{"a map branch of a map that ended", func(s *WorkflowExecutionState) {
			s.ActiveBranches["step"] = mapBranches
			s.Metadata["step_done"] = []bool{false, false}
		}, false},
		{"the current iteration of a loop", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = []BranchInfo{{Iteration: 1, SubTaskID: "sub-earlier", Type: "loop"}, {Iteration: 2, SubTaskID: asker, Type: "loop"}}
		}, true},
		{"an earlier iteration of a loop", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = []BranchInfo{{Iteration: 1, SubTaskID: asker, Type: "loop"}, {Iteration: 2, SubTaskID: "sub-later", Type: "loop"}}
		}, false},
		{"the last iteration of a loop that waits out its delay", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = []BranchInfo{{Iteration: 1, SubTaskID: asker, Type: "loop"}}
			s.AddTimer(Timer{Kind: TimerKindLoopDelay, NodeID: "step"})
		}, false},
		{"the current iteration of a loop while another loop waits out its delay", func(s *WorkflowExecutionState) {
			s.AddPending("step")
			s.ActiveBranches["step"] = []BranchInfo{{Iteration: 1, SubTaskID: asker, Type: "loop"}}
			s.AddTimer(Timer{Kind: TimerKindLoopDelay, NodeID: "other"})
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := NewExecutionState("wf", "e1")
			state.TrackSubTask(asker, "step")
			state.TrackSubTask("sub-other", "step")
			tc.arrange(state)

			state.openQuestion("req-1", asker)

			if _, stored := state.askerOfOpenQuestion("req-1"); stored != tc.wantStored {
				t.Errorf("question stored = %v, want %v", stored, tc.wantStored)
			}
		})
	}
}

func TestOpenQuestion_IsNotStoredForAStepThatIsNoLongerRunning(t *testing.T) {
	t.Parallel()
	state := NewExecutionState("wf", "e1")
	state.TrackSubTask("sub-running", "ask")
	state.AddPending("ask")

	state.openQuestion("req-late", "sub-gone")
	state.openQuestion("req-live", "sub-running")

	if _, stored := state.askerOfOpenQuestion("req-late"); stored {
		t.Error("a question from a step that already ended was stored; nothing would ever close it")
	}
	if asker, stored := state.askerOfOpenQuestion("req-live"); !stored || asker != "sub-running" {
		t.Errorf("asker of the live question = %q (stored %v), want sub-running", asker, stored)
	}

	state.RemoveSubTaskByNode("ask")

	if _, stored := state.askerOfOpenQuestion("req-live"); stored {
		t.Error("the question outlived the step that asked it")
	}
}

func TestOpenQuestion_EndsWithTheStepThatAskedItAndNoOther(t *testing.T) {
	t.Parallel()
	state := NewExecutionState("wf", "e1")
	state.TrackSubTask("sub-first", "first")
	state.TrackSubTask("sub-second", "second")
	state.TrackSubTask("sub-third", "third")
	for _, running := range []string{"first", "second", "third"} {
		state.AddPending(running)
	}
	state.openQuestion("req-first", "sub-first")
	state.openQuestion("req-second", "sub-second")
	state.openQuestion("req-third", "sub-third")

	state.RemoveSubTask("sub-first")

	if _, stored := state.askerOfOpenQuestion("req-first"); stored {
		t.Error("the question outlived the sub-task that asked it")
	}
	if asker, stored := state.askerOfOpenQuestion("req-second"); !stored || asker != "sub-second" {
		t.Errorf("removing one sub-task changed another step's question: asker = %q (stored %v), want sub-second", asker, stored)
	}

	state.closeQuestionsOf("sub-second")

	if _, stored := state.askerOfOpenQuestion("req-second"); stored {
		t.Error("the question outlived the step that finished")
	}
	if asker, stored := state.askerOfOpenQuestion("req-third"); !stored || asker != "sub-third" {
		t.Errorf("a step that finished closed another step's question: asker = %q (stored %v), want sub-third", asker, stored)
	}
}

func TestOpenQuestion_IsNotStoredForARunThisCopyNoLongerDrives(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		taskID       string
		mark         func(*DAGExecutor)
		staysInPlace bool
	}{
		{"a parked run", "019e0000-0000-7000-8000-00000c0e0311", func(e *DAGExecutor) { e.parkWritten = true }, true},
		{"a run another copy holds", "019e0000-0000-7000-8000-00000c0e0312", func(e *DAGExecutor) { e.lost = true }, false},
		{"a finished run", "019e0000-0000-7000-8000-00000c0e0313", func(e *DAGExecutor) { e.state.Finalized = true }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := startCheckpointAWE(t, askingWorkflow(), sharedStoreURL(t), checkpointFlag())
			var acks ackCounter
			a.deliver(t, tc.taskID, &acks, false)
			asking := a.lastSubTaskTo(t, askerAgent)
			run := a.w.residentRun(tc.taskID)
			if run == nil {
				t.Fatal("the run is not resident after its first step was sent")
			}
			run.Executor.mu.Lock()
			tc.mark(run.Executor)
			run.Executor.mu.Unlock()

			a.stepAsksItsQuestion(t, asking)

			if _, stored := run.State.askerOfOpenQuestion(questionRequestID); stored {
				t.Error("the question was added to a run this copy no longer drives")
			}
			if strings.Contains(checkpointSnapshotOf(t, a, tc.taskID), openQuestionsField) {
				t.Error("the question was written over the stored run")
			}
			if resident := a.w.residentRun(tc.taskID) != nil; resident != tc.staysInPlace {
				t.Errorf("run resident = %v, want %v", resident, tc.staysInPlace)
			}
		})
	}
}
