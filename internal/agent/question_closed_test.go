// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

const questionStatusTopic = "test-ns/a2a/v1/gateway/status/gw-1/task-ask"

type closedQuestion struct {
	requestID, status string
}

func closedQuestionsOn(t *testing.T, brk *mockBroker, topic string) []closedQuestion {
	t.Helper()
	var closed []closedQuestion
	for _, m := range brk.getPublished() {
		if m.topic != topic {
			continue
		}
		var resp struct {
			Result a2a.TaskStatusUpdateEvent `json:"result"`
		}
		if err := json.Unmarshal(m.payload, &resp); err != nil || resp.Result.Status.Message == nil {
			continue
		}
		for _, part := range resp.Result.Status.Message.Parts {
			data, ok := part.Data.(map[string]any)
			if !ok || data["type"] != "user_input_response" {
				continue
			}
			requestID, _ := data["request_id"].(string)
			status, _ := data["status"].(string)
			closed = append(closed, closedQuestion{requestID: requestID, status: status})
		}
	}
	return closed
}

func closeEventSeqsOn(brk *mockBroker, topic string) []string {
	var seqs []string
	for _, m := range brk.getPublished() {
		if m.topic == topic && strings.Contains(string(m.payload), string(a2a.SignalUserInputResponse)) {
			seqs = append(seqs, m.userProps[a2a.PropEventSeq])
		}
	}
	return seqs
}

func assertUnsequenced(t *testing.T, brk *mockBroker) {
	t.Helper()
	for _, seq := range closeEventSeqsOn(brk, questionStatusTopic) {
		if seq != "" {
			t.Errorf("a replica that does not hold the task stamped its own event sequence %q on the close, which the gateway reads as a stream reset", seq)
		}
	}
}

func inboxCloseNotices(brk *mockBroker, requestID string) []publishedMsg {
	var notices []publishedMsg
	for _, m := range brk.getPublished() {
		if m.topic == a2a.NotifyReplyTopic("test-ns", requestID) {
			notices = append(notices, m)
		}
	}
	return notices
}

func withNotifyService(a *Agent) {
	a.svc.(*mockServices).featureRegistry.Register(features.Definition{Key: "notify_service", Default: true})
}

func TestAnExpiredQuestionIsClosedOnTheTaskStatusStream(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	holder, _, brk := replicaOf(t, store, "holder", withNotifyService)
	state := pausedOnQuestion(t, store, holder, "task-ask")
	state.UserProps.A2AStatusTopic = questionStatusTopic

	holder.handlePendingHILTimeout("task-ask", "tc-1")

	want := []closedQuestion{{requestID: askRequestID, status: "timed_out"}}
	if got := closedQuestionsOn(t, brk, questionStatusTopic); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("closed questions = %+v, want %+v", got, want)
	}
	if notices := inboxCloseNotices(brk, askRequestID); len(notices) != 0 {
		t.Errorf("an expired question needs no inbox close notice, the notification service expires it itself: %d sent", len(notices))
	}
}

func TestAQuestionAnsweredInTheChatIsClosedOnTheStreamAndInTheInbox(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	holder, _, brk := replicaOf(t, store, "holder", withNotifyService)
	state := pausedOnQuestion(t, store, holder, "task-ask")
	state.UserProps.A2AStatusTopic = questionStatusTopic

	if got := holder.deliverHILResponse(regionAnswer(), hilSenderUser(state.UserProps.UserID)); got != hilDelivered {
		t.Fatalf("delivery = %v, want delivered", got)
	}

	want := closedQuestion{requestID: askRequestID, status: "answered"}
	if got := closedQuestionsOn(t, brk, questionStatusTopic); len(got) != 1 || got[0] != want {
		t.Fatalf("closed questions = %+v, want [%+v]", got, want)
	}
	notices := inboxCloseNotices(brk, askRequestID)
	if len(notices) != 1 {
		t.Fatalf("inbox close notices = %d, want 1", len(notices))
	}
	if got, wantAddr := notices[0].userProps[a2a.PropReplyTo], a2a.NotifyResponseTopic("test-ns", "test-agent", askRequestID); got != wantAddr {
		t.Errorf("close notice replyTo = %q, want the requester address %q", got, wantAddr)
	}
	var notice a2a.UserInputResponseData
	if err := json.Unmarshal(notices[0].payload, &notice); err != nil || notice.Status != "answered" || notice.RequestID != askRequestID {
		t.Errorf("close notice = %+v (err %v), want the answered status of %s", notice, err, askRequestID)
	}
	if _, carriesAnswer := notice.Data["answers"]; carriesAnswer {
		t.Error("the close notice must not carry the user's answer")
	}
}

func TestTheInboxCloseNoticeDoesNotDependOnHowTheAnswerArrived(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	holder, _, brk := replicaOf(t, store, "holder", withNotifyService)
	state := pausedOnQuestion(t, store, holder, "task-ask")
	state.UserProps.A2AStatusTopic = questionStatusTopic

	if got := holder.deliverHILResponse(regionAnswer(), hilSenderNotifyService); got != hilDelivered {
		t.Fatalf("delivery = %v, want delivered", got)
	}

	if got := closedQuestionsOn(t, brk, questionStatusTopic); len(got) != 1 || got[0].status != "answered" {
		t.Fatalf("closed questions = %+v, want the answer announced to the chat", got)
	}
	if notices := inboxCloseNotices(brk, askRequestID); len(notices) != 1 {
		t.Errorf("inbox close notices = %d, want 1: a holder woken by another replica sees the notification service as the sender, and the notification service ignores a close for an item it already resolved", len(notices))
	}
}

func checkpointedWithStatusTopic(t *testing.T, owner *Agent, state *TaskExecutionState) {
	t.Helper()
	state.UserProps.A2AStatusTopic = questionStatusTopic
	if err := owner.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}
}

func TestAnAnswerRecordedOnTheOtherReplicaIsAnnouncedOnceByThatReplica(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	owner, _, ownerBrk := replicaOf(t, store, "owner", withNotifyService)
	other, _, otherBrk := replicaOf(t, store, "other", withNotifyService)
	state := pausedOnQuestion(t, store, owner, "task-ask")
	checkpointedWithStatusTopic(t, owner, state)

	if got := other.routeUserInputResponse(t.Context(), regionAnswer(), hilSenderUser(state.UserProps.UserID)); got != hilDelivered {
		t.Fatalf("delivery = %v, want delivered", got)
	}
	owner.handleNotifyHILResponse(relayedAnswer(t, otherBrk))

	if got := closedQuestionsOn(t, otherBrk, questionStatusTopic); len(got) != 1 || got[0].status != "answered" {
		t.Fatalf("the replica that recorded the answer announces it once, got %+v", got)
	}
	if notices := inboxCloseNotices(otherBrk, askRequestID); len(notices) != 1 {
		t.Errorf("the replica that recorded the answer closes the inbox item once, got %d notices", len(notices))
	}
	assertUnsequenced(t, otherBrk)
	if got := closedQuestionsOn(t, ownerBrk, questionStatusTopic); len(got) != 0 {
		t.Errorf("the woken holder found the answer already recorded and must not announce it again, got %+v", got)
	}
	if notices := inboxCloseNotices(ownerBrk, askRequestID); len(notices) != 0 {
		t.Errorf("the woken holder sent %d inbox close notices, want none", len(notices))
	}
}

func TestTheHolderDoesNotAnnounceATimeoutAfterAnotherReplicaRecordedTheAnswer(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	owner, _, ownerBrk := replicaOf(t, store, "owner", withNotifyService)
	other, _, otherBrk := replicaOf(t, store, "other", withNotifyService)
	state := pausedOnQuestion(t, store, owner, "task-ask")
	checkpointedWithStatusTopic(t, owner, state)

	if got := other.routeUserInputResponse(t.Context(), regionAnswer(), hilSenderUser(state.UserProps.UserID)); got != hilDelivered {
		t.Fatalf("delivery = %v, want delivered", got)
	}
	owner.handlePendingHILTimeout("task-ask", "tc-1")

	if got := closedQuestionsOn(t, ownerBrk, questionStatusTopic); len(got) != 0 {
		t.Errorf("the holder's timer lost to a recorded answer and must not announce a timeout, got %+v", got)
	}
	if got := closedQuestionsOn(t, otherBrk, questionStatusTopic); len(got) != 1 || got[0].status != "answered" {
		t.Errorf("the question is announced once, as answered, got %+v", got)
	}
}

func TestAQuestionTheReaperExpiresIsClosedOnTheTaskStatusStream(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "owner", withNotifyService)
	survivor, _, survivorBrk := replicaOf(t, store, "survivor", withNotifyService)
	state := pausedOnQuestion(t, store, owner, "task-ask")
	state.UserProps.A2AStatusTopic = questionStatusTopic
	owner.pausedTasks.Delete("task-ask")
	loseOwner(t, store, state, 1)

	survivor.reapExpiredPendingCalls(t.Context(), time.Now().Add(3*time.Hour))

	want := closedQuestion{requestID: askRequestID, status: "timed_out"}
	if got := closedQuestionsOn(t, survivorBrk, questionStatusTopic); len(got) != 1 || got[0] != want {
		t.Fatalf("closed questions = %+v, want [%+v]", got, want)
	}
	if notices := inboxCloseNotices(survivorBrk, askRequestID); len(notices) != 0 {
		t.Errorf("an expired question needs no inbox close notice: %d sent", len(notices))
	}
	assertUnsequenced(t, survivorBrk)
}

func TestAnAnswerRecordedFromTheAdoptionQueueIsAnnouncedByTheReplicaThatRecordedIt(t *testing.T) {
	useResumeHook(t, func(*Agent, *TaskExecutionState) {})
	store := session.NewMemoryStore()
	owner, _, ownerBrk := replicaOf(t, store, "owner", withNotifyService)
	other, _, otherBrk := replicaOf(t, store, "other", withNotifyService)
	state := pausedOnQuestion(t, store, owner, "task-ask")
	checkpointedWithStatusTopic(t, owner, state)

	if !other.recordAnswerForTaskHeldElsewhere(regionAnswer(), hilSenderUser(state.UserProps.UserID)) {
		t.Fatal("the answer was not queued for recording")
	}

	if !waitUntilWithin(5*time.Second, func() bool { return len(closedQuestionsOn(t, otherBrk, questionStatusTopic)) > 0 }) {
		t.Fatal("the replica that recorded the answer from its adoption queue never announced the close")
	}
	if got := closedQuestionsOn(t, otherBrk, questionStatusTopic); len(got) != 1 || got[0] != (closedQuestion{requestID: askRequestID, status: "answered"}) {
		t.Fatalf("closed questions = %+v, want one answered close of %s", got, askRequestID)
	}
	if notices := inboxCloseNotices(otherBrk, askRequestID); len(notices) != 1 {
		t.Errorf("inbox close notices = %d, want 1", len(notices))
	}
	assertUnsequenced(t, otherBrk)
	if got := closedQuestionsOn(t, ownerBrk, questionStatusTopic); len(got) != 0 {
		t.Errorf("the holder did not record the answer and must not announce it, got %+v", got)
	}
}

func TestABlockingQuestionIsClosedWithTheAnswerItGot(t *testing.T) {
	t.Parallel()
	agent, _, brk := replicaOf(t, session.NewMemoryStore(), "blocking", withNotifyService)
	sp := NewStatusPublisher(brk, StatusPublisherConfig{StatusTopic: questionStatusTopic, TaskID: "task-block", AgentName: "test-agent"}, agent.logger)
	const requestID = "req-blocking"

	answered := make(chan *a2a.UserInputResponseData, 1)
	go func() {
		answered <- agent.waitForUserInput(t.Context(), sp, hilRequest{requestID: requestID, recipientUserID: "user-1"}, time.Minute)
	}()
	answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: requestID, Status: "answered", Data: map[string]any{"approved": true}}
	deadline := time.Now().Add(5 * time.Second)
	for agent.deliverHILResponse(answer, hilSenderUser("user-1")) != hilDelivered {
		if time.Now().After(deadline) {
			t.Fatal("the blocking question was never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case got := <-answered:
		if got.Status != "answered" {
			t.Fatalf("waitForUserInput returned %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitForUserInput did not return")
	}

	want := closedQuestion{requestID: requestID, status: "answered"}
	if got := closedQuestionsOn(t, brk, questionStatusTopic); len(got) != 1 || got[0] != want {
		t.Fatalf("closed questions = %+v, want [%+v]", got, want)
	}
	notices := inboxCloseNotices(brk, requestID)
	if len(notices) != 1 {
		t.Fatalf("inbox close notices = %d, want 1", len(notices))
	}
	var notice a2a.UserInputResponseData
	if err := json.Unmarshal(notices[0].payload, &notice); err != nil || notice.Data["approved"] != true {
		t.Errorf("close notice = %+v (err %v), want the approval outcome", notice, err)
	}
}
