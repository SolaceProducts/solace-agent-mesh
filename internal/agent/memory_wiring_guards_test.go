// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/structured"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestAResumedTaskThatStartedBeforeAnEraseCannotWriteAfterIt(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	state := newTestTaskState(agent)
	state.UserProps.UserID, state.UserProps.ClientID = "alice", "alice"
	state.CreatedAt = time.Now().Add(-time.Hour)
	if _, err := memory.Erase(t.Context(), "alice"); err != nil {
		t.Fatalf("Erase: %v", err)
	}

	toolCtx := agent.buildToolCtxFromState(t.Context(), state, defaultPauseCallArgs(agent, state).sp)

	if toolCtx.AgentMemory == nil {
		t.Fatal("a resumed task for alice has no memory handle")
	}
	if _, _, err := toolCtx.AgentMemory.Add(t.Context(), agentmemory.KindFact, "Works from Lisbon"); !errors.Is(err, agentmemory.ErrErased) {
		t.Errorf("a write from a task that started before the erase = %v, want ErrErased", err)
	}
}

func TestMemoryBelongsToTheVerifiedUserNotTheClaimedOne(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true,
		&llm.ChatResponse{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "memory_probe", Arguments: `{}`}}},
		stop("done"))
	agent.svc.(*mockServices).authn = tokenAuthenticator{}
	var seen []string
	if err := agent.tools.Register(&testBuiltinTool{
		name: "memory_probe",
		execFn: func(_ context.Context, _ map[string]any, toolCtx *tool.Context) (*tool.Result, error) {
			seen = append(seen, toolCtx.AgentMemory.UserID())
			return tool.OK("ok"), nil
		},
	}); err != nil {
		t.Fatalf("Register(memory_probe): %v", err)
	}

	props := a2a.UserProperties{UserID: "mallory", ClientID: "mallory", AuthToken: rehydrateUserToken}
	if _, err := agent.HandleTask(t.Context(), "task-1", newUserMessage("hello"), props); err != nil {
		t.Fatalf("HandleTask: %v", err)
	}

	if want := []string{inlineTestUser}; !slices.Equal(seen, want) {
		t.Errorf("owner of the memory handle a tool received = %v, want the user the token verified %v", seen, want)
	}
}

func TestASecondTurnRecallsANoteSavedAfterTheFirstTurnBuiltItsDigest(t *testing.T) {
	t.Parallel()
	agent, mock, memory := newMemoryTestAgent(t, true, stop("first"), stop("second"))
	runTurn(t, agent, "task-1", "ctx-1", "alice")
	remember(t, memory, "alice", "Prefers metric units")

	msg := newUserMessage("which units do I prefer for metric reports")
	msg.ContextID = "ctx-1"
	if _, err := agent.HandleTask(t.Context(), "task-2", msg, a2a.UserProperties{ClientID: "alice", UserID: "alice"}); err != nil {
		t.Fatalf("HandleTask: %v", err)
	}

	if !requestCarries(t, mock, recallHeader) || !requestCarries(t, mock, "Prefers metric units") {
		t.Error("the second turn's request carries no recall of the note saved after the first turn")
	}
}

func TestTheSaveScreenIsAttachedWhenATaskStartsAndWhenItResumes(t *testing.T) {
	t.Parallel()
	newScreenedAgent := func(t *testing.T) *Agent {
		t.Helper()
		agent, _, _ := newMemoryTestAgent(t, true)
		agent.cfg.AgentMemory.Decision = &AgentMemoryDecisionConfig{
			ModelAlias: "jev", Gate: agentmemory.DecisionConfig{ScreenSaves: true},
		}
		return agent
	}
	refused := func(t *testing.T, h *agentmemory.Handle) {
		t.Helper()
		if h == nil {
			t.Fatal("the task has no memory handle")
		}
		if _, _, err := h.Add(t.Context(), agentmemory.KindPreference, "Prefers tables"); !errors.Is(err, agentmemory.ErrScreenUnavailable) {
			t.Errorf("a save without a working screen = %v, want ErrScreenUnavailable", err)
		}
	}
	t.Run("a new task", func(t *testing.T) {
		t.Parallel()
		agent := newScreenedAgent(t)
		_, rc, _, err := agent.setupTask(t.Context(), "task-1", newUserMessage("hello"), a2a.UserProperties{ClientID: "alice", UserID: "alice"}, taskDelivery{})
		if err != nil {
			t.Fatalf("setupTask: %v", err)
		}
		refused(t, rc.toolCtx.AgentMemory)
	})
	t.Run("a resumed task", func(t *testing.T) {
		t.Parallel()
		agent := newScreenedAgent(t)
		state := newTestTaskState(agent)
		state.UserProps.UserID, state.UserProps.ClientID = "alice", "alice"
		toolCtx := agent.buildToolCtxFromState(t.Context(), state, defaultPauseCallArgs(agent, state).sp)
		refused(t, toolCtx.AgentMemory)
	})
}

func TestAStructuredRetryOffersMemoryToolsOnlyToATaskWithMemory(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		withMemory bool
		want       []string
	}{
		{"a task with no memory handle", false, nil},
		{"a task with a memory handle", true, []string{"memory_save", "memory_search"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, mock, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{Content: "still no embed", FinishReason: "stop"})
			for _, name := range memoryToolNames {
				if err := agent.tools.Register(&builtinMemoryTool{testBuiltinTool{name: name}}); err != nil {
					t.Fatalf("Register(%s): %v", name, err)
				}
			}
			handler, err := structured.NewHandler(structured.HandlerConfig{MaxRetries: 1, Logger: slog.Default()})
			if err != nil {
				t.Fatalf("structured.NewHandler: %v", err)
			}
			agent.structuredHandler = handler
			toolCtx := &tool.Context{}
			if tc.withMemory {
				toolCtx.AgentMemory = memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
			}
			state := &TaskExecutionState{
				TaskID:    "task-006",
				Messages:  []llm.ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "produce the report"}},
				UserProps: a2a.UserProperties{ClientID: "alice", UserID: "alice"},
			}
			rc := &taskRunContext{
				sp:  NewStatusPublisher(nil, StatusPublisherConfig{TaskID: "task-006", ContextID: "ctx-1", AgentName: "test-agent", ClientID: "client-1", UserID: "alice"}, slog.Default()),
				msg: newUserMessage("produce the report"),
				structuredCtx: &structured.Context{
					Request:    &a2a.StructuredInvocationRequest{NodeID: "node-1"},
					MaxRetries: 1,
				},
				toolCtx:           toolCtx,
				originalSessionID: "sess-1",
				logger:            agent.logger,
			}

			if _, err := agent.finalizeStructuredInvocation(t.Context(), state, rc, "no embed here"); err != nil {
				t.Fatalf("finalizeStructuredInvocation: %v", err)
			}

			calls := mock.getCalls()
			if len(calls) != 1 {
				t.Fatalf("LLM calls = %d, want the one retry", len(calls))
			}
			var offered []string
			for _, d := range calls[0].Tools {
				if strings.HasPrefix(d.Name, "memory_") {
					offered = append(offered, d.Name)
				}
			}
			slices.Sort(offered)
			if !slices.Equal(offered, tc.want) {
				t.Errorf("memory tools offered on the structured retry = %v, want %v", offered, tc.want)
			}
		})
	}
}
