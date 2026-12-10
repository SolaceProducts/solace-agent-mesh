// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func TestChatPlatformSurvivesAPauseAndResume(t *testing.T) {
	forEachDurableStore(t, func(t *testing.T, store session.Store) {
		agent, mock, _ := replicaOf(t, store, "owner")
		var sawPublisher bool
		if err := agent.Tools().Register(&testBuiltinTool{name: "ask_like", description: "stub", execFn: askLikeTool(t, &sawPublisher)}); err != nil {
			t.Fatalf("register ask_like: %v", err)
		}
		mock.responses = []*llm.ChatResponse{singleToolCallResponse("call-ask", "ask_like"), {Content: "Thanks, EMEA it is."}}
		user := concurrentUser
		user.A2AStatusTopic = "test-ns/a2a/v1/gateway/status/gw/task-ask"
		user.Channel = httputil.SurfaceGoogleChat

		if resp, err := agent.HandleTask(t.Context(), "task-ask", concUserMessage("make a report", idgen.New()), user); err != nil || resp != nil {
			t.Fatalf("the task should pause on the question: resp=%v err=%v", resp, err)
		}
		if agent.pausedTasks.Load("task-ask") == nil {
			t.Fatal("the task is not paused")
		}
		if got := agent.routeUserInputResponse(t.Context(), regionAnswer(), hilSenderUser(user.UserID)); got != hilDelivered {
			t.Fatalf("delivery = %v, want delivered", got)
		}
		if !waitUntil(func() bool { return len(mock.getCalls()) == 2 && agent.pausedTasks.Load("task-ask") == nil }) {
			t.Fatalf("the task did not resume: %d LLM calls", len(mock.getCalls()))
		}

		resumed := mock.getCalls()[1].Messages
		last := resumed[len(resumed)-1].Content
		if !strings.Contains(last, "through Google Chat.") {
			t.Errorf("the resumed turn lost the chat platform; last message: %q", last)
		}
	})
}
