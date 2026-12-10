// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const forwardedParentTopic = "test-ns/a2a/v1/gateway/status/gw-1/parent-1"

func peerClosePayload(subTaskID, reqID, status string) []byte {
	p, _ := json.Marshal(map[string]any{
		"result": map[string]any{
			"taskId": subTaskID,
			"status": map[string]any{
				"state": "working",
				"message": map[string]any{
					"parts": []any{map[string]any{
						"kind": "data",
						"data": map[string]any{"type": "user_input_response", "request_id": reqID, "status": status},
					}},
				},
			},
		},
	})
	return p
}

func cancelledOnParent(t *testing.T, brk *mockBroker) []string {
	t.Helper()
	var ids []string
	for _, c := range closedQuestionsOn(t, brk, forwardedParentTopic) {
		if c.status == questionCancelled {
			ids = append(ids, c.requestID)
		}
	}
	return ids
}

func routerWithTwoForwardedQuestions(t *testing.T, timeout time.Duration) (*PeerRouter, *mockBroker) {
	t.Helper()
	brk := newMockBroker()
	router := NewPeerRouter(brk, "test-ns", testLogger())
	router.Register("sub-1", forwardedParentTopic, "parent-1", "Orchestrator", "Peer", "tc-1", "client-1", "user-1", "", timeout)
	router.HandleStatus("sub-1", &broker.Message{Payload: uirPayload("sub-1", "req-a")})
	router.HandleStatus("sub-1", &broker.Message{Payload: uirPayload("sub-1", "req-b")})
	return router, brk
}

func TestPeerRouterClosesTheForwardedQuestionsStillOpenWhenTheParentCancelsTheSubTask(t *testing.T) {
	t.Parallel()
	router, brk := routerWithTwoForwardedQuestions(t, time.Minute)
	router.HandleStatus("sub-1", &broker.Message{Payload: peerClosePayload("sub-1", "req-a", "answered")})

	router.CancelWithPropagationWithin(context.Background(), "sub-1", "test-ns")

	if got := cancelledOnParent(t, brk); len(got) != 1 || got[0] != "req-b" {
		t.Fatalf("cancelled questions on the parent stream = %v, want only the still open req-b", got)
	}
	answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-b", Status: "answered"}
	if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) == hilDelivered {
		t.Error("an answer to a question of a cancelled sub-task must not be forwarded")
	}
}

func TestPeerRouterClosesEveryForwardedQuestionWhenTheSubTaskTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, brk := routerWithTwoForwardedQuestions(t, time.Minute)

		time.Sleep(time.Minute + time.Second)
		synctest.Wait()

		if got := cancelledOnParent(t, brk); len(got) != 2 {
			t.Fatalf("cancelled questions on the parent stream = %v, want req-a and req-b", got)
		}
	})
}

func TestPeerRouterDoesNotCloseAQuestionItForwardedAnAnswerFor(t *testing.T) {
	t.Parallel()
	router, brk := routerWithTwoForwardedQuestions(t, time.Minute)
	answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-a", Status: "answered"}
	if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) != hilDelivered {
		t.Fatal("the answer to a forwarded question must reach the sub-agent")
	}

	router.CancelAllWithPropagation("test-ns")

	if got := cancelledOnParent(t, brk); len(got) != 1 || got[0] != "req-b" {
		t.Fatalf("cancelled questions on the parent stream = %v, want only req-b", got)
	}
}

func TestPeerRouterKeepsEveryForwardedQuestionAnswerable(t *testing.T) {
	t.Parallel()
	router, _ := routerWithTwoForwardedQuestions(t, time.Minute)
	for _, requestID := range []string{"req-a", "req-b"} {
		answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: requestID, Status: "answered"}
		if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) != hilDelivered {
			t.Errorf("the answer to %s must reach the sub-agent", requestID)
		}
	}
}

func TestPeerRouterKeepsAQuestionRoutedWhenAnotherSubTaskClosesItsID(t *testing.T) {
	t.Parallel()
	router, _ := routerWithTwoForwardedQuestions(t, time.Minute)
	router.Register("sub-2", forwardedParentTopic, "parent-1", "Orchestrator", "OtherPeer", "tc-2", "client-1", "user-1", "", time.Minute)

	router.HandleStatus("sub-2", &broker.Message{Payload: peerClosePayload("sub-2", "req-a", "answered")})

	answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-a", Status: "answered"}
	if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) != hilDelivered {
		t.Fatal("a close from another sub-task unrouted req-a, so the user's answer to it was dropped")
	}
}
