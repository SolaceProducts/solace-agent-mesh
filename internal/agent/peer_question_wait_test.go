// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const peerTimeoutForQuestions = 2 * time.Minute

func peerQuestionExpiringAt(subTaskID, reqID string, expires time.Time) *broker.Message {
	p, _ := json.Marshal(map[string]any{
		"result": map[string]any{
			"taskId": subTaskID,
			"status": map[string]any{
				"state": "input-required",
				"message": map[string]any{
					"parts": []any{map[string]any{
						"kind": "data",
						"data": map[string]any{"type": "user_input_request", "request_id": reqID, "expires_at": expires.UTC().Format(time.RFC3339)},
					}},
				},
			},
		},
	})
	return &broker.Message{Payload: p}
}

func registeredPeerCall(router *PeerRouter) <-chan *broker.Message {
	return router.Register("sub-1", forwardedParentTopic, "parent-1", "Orchestrator", "Peer", "tc-1", "client-1", "user-1", "", peerTimeoutForQuestions)
}

func gaveUp(t *testing.T, done <-chan *broker.Message) bool {
	t.Helper()
	select {
	case msg := <-done:
		if msg != nil {
			t.Fatalf("the peer call completed with a reply, want a timeout")
		}
		return true
	default:
		return false
	}
}

func advanceBy(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestAParentWaitsForItsSubAgentUntilTheSubAgentsQuestionExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(25*time.Minute)))

		advanceBy(25 * time.Minute)
		if gaveUp(t, done) {
			t.Fatal("the parent gave up on a sub-agent whose question was still open")
		}
		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("the parent kept waiting past the question's expiry plus the peer timeout")
		}
	})
}

func TestAParentWaitsAtMostOneDayForASubAgentsQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(7*24*time.Hour)))

		advanceBy(maxPeerQuestionWait)
		if gaveUp(t, done) {
			t.Fatal("the parent gave up before the one-day limit")
		}
		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("a question expiry a peer sent kept the parent waiting past the one-day limit")
		}
	})
}

func TestAnAnsweredSubAgentQuestionBringsBackThePeerTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(25*time.Minute)))
		answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-a", Status: "answered"}
		if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) != hilDelivered {
			t.Fatal("the answer did not reach the sub-agent")
		}
		router.HandleStatus("sub-1", peerStatusMessage())

		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("after the question was answered a silent sub-agent must time out after the peer timeout")
		}
	})
}

func TestASubAgentQuestionWithoutAnExpiryKeepsThePeerTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", &broker.Message{Payload: uirPayload("sub-1", "req-a")})

		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("a question with no expiry must not extend the peer timeout")
		}
	})
}

func TestASubAgentQuestionKeepsTheParentsDurablePeerCallUntilItExpires(t *testing.T) {
	store := session.NewMemoryStore()
	agent, _, _ := replicaOf(t, store, "replica")
	soon := time.Now().Add(time.Second)
	registerPeerRows(t, store, agent, "task-question",
		session.PendingCall{CorrID: "q-held", Kind: session.PendingKindPeer, ExpiresAt: &soon},
		session.PendingCall{CorrID: "q-orphan", Kind: session.PendingKindPeer, ExpiresAt: &soon},
	)
	agent.peerRouter.Register("q-held", "", "task-question", agent.cfg.Name, "Peer", "tc-q-held", "", "user-1", "", time.Minute)

	expires := time.Now().Add(3 * time.Hour).Truncate(time.Second)
	floor := expires.Add(agent.delegationBackstops().peer)
	for _, subTaskID := range []string{"q-held", "q-orphan"} {
		agent.peerRouter.HandleStatus(subTaskID, peerQuestionExpiringAt(subTaskID, "req-"+subTaskID, expires))
		if !waitUntil(func() bool { return !pendingExpiry(t, store, agent.cfg.Name, subTaskID).Before(floor) }) {
			t.Errorf("%s: stored expiry %v is before the question's expiry plus the peer budget %v, so the reaper would cancel the sub-agent while it waits on a person",
				subTaskID, pendingExpiry(t, store, agent.cfg.Name, subTaskID), floor)
		}
	}
	agent.peerRouter.Cancel("q-held")
}

func TestAParentGoesBackToThePeerTimeoutOnceItForwardsTheAnswerToTheLastOpenQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(25*time.Minute)))
		answer := &a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-a", Status: "answered"}
		if router.ForwardUserInputResponse(context.Background(), "test-ns", answer, hilSenderUser("user-1")) != hilDelivered {
			t.Fatal("the answer did not reach the sub-agent")
		}

		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("a sub-agent that goes silent after its last question was answered must time out after the peer timeout")
		}
	})
}

func TestAParentGoesBackToThePeerTimeoutOnceTheSubAgentClosesItsLastQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(25*time.Minute)))
		router.HandleStatus("sub-1", &broker.Message{Payload: peerClosePayload("sub-1", "req-a", "answered")})

		advanceBy(peerTimeoutForQuestions + time.Second)
		if !gaveUp(t, done) {
			t.Fatal("the close status must bring back the peer timeout, not reset the timer to the old question expiry")
		}
	})
}

func TestAParentKeepsWaitingWhileAnotherQuestionOfTheSubAgentIsOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		router := NewPeerRouter(newMockBroker(), "test-ns", testLogger())
		done := registeredPeerCall(router)
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-a", time.Now().Add(25*time.Minute)))
		router.HandleStatus("sub-1", peerQuestionExpiringAt("sub-1", "req-b", time.Now().Add(25*time.Minute)))
		router.HandleStatus("sub-1", &broker.Message{Payload: peerClosePayload("sub-1", "req-a", "answered")})

		advanceBy(10 * time.Minute)
		if gaveUp(t, done) {
			t.Fatal("the parent gave up while the sub-agent still waited on req-b")
		}
	})
}

func TestPeerRouterShutdownClosesForwardedQuestionsWhileStatusesArrive(t *testing.T) {
	t.Parallel()
	brk := newMockBroker()
	router := NewPeerRouter(brk, "test-ns", testLogger())
	router.Register("sub-1", forwardedParentTopic, "parent-1", "Orchestrator", "Peer", "tc-1", "client-1", "user-1", "", time.Minute)
	for _, requestID := range []string{"req-a", "req-b", "req-c"} {
		router.HandleStatus("sub-1", &broker.Message{Payload: uirPayload("sub-1", requestID)})
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		router.HandleStatus("sub-1", &broker.Message{Payload: peerClosePayload("sub-1", "req-a", "answered")})
	}()
	router.CancelAllWithPropagation("test-ns")
	wg.Wait()

	for _, id := range cancelledOnParent(t, brk) {
		if id == "" {
			t.Fatal("a cancelled close went out with an empty request id")
		}
	}
	if got := cancelledOnParent(t, brk); len(got) < 2 {
		t.Fatalf("cancelled closes on the parent stream = %v, want at least req-b and req-c", got)
	}
}
