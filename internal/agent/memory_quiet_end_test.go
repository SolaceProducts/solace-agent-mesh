// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func TestQuietEndScheduledRunWithMemoryOnGetsMemoryAndWritesNoWatermark(t *testing.T) {
	t.Parallel()
	agent, mock, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{
		ToolCalls:    []llm.ToolCall{quietCall("call-quiet", `{"summary": "Nothing new."}`)},
		FinishReason: "tool_calls",
	})
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	for _, name := range memoryToolNames {
		if err := agent.tools.Register(&builtinMemoryTool{testBuiltinTool{name: name}}); err != nil {
			t.Fatalf("Register(%s): %v", name, err)
		}
	}
	remember(t, memory, "alice", "Prefers answers as a table")

	msg := quietAllowedMessage("Check the queue.")
	msg.Metadata["sessionBehavior"] = "RUN_BASED"

	task := runQuietTask(t, agent, msg, scheduledProps())

	if got := task.Metadata["runOutcome"]; got != "quiet" {
		t.Fatalf("runOutcome = %v, want %q", got, "quiet")
	}
	calls := mock.getCalls()
	if len(calls) != 1 {
		t.Fatalf("LLM calls = %d, want 1", len(calls))
	}
	if !requestCarries(t, mock, "Prefers answers as a table") {
		t.Error("a quiet-ended scheduled run did not get the user's memory digest")
	}
	for _, name := range append([]string{"end_run_quietly"}, memoryToolNames...) {
		if !llmToolsInclude(calls[0].Tools, name) {
			t.Errorf("tool %s is not offered to a scheduled run with memory on", name)
		}
	}
	recorded, err := memory.Watermarks().UserSessions(t.Context(), agentmemory.SessionQuery{AgentName: "test-agent", UserID: "alice", AnyProject: true, Limit: 10})
	if err != nil || len(recorded) != 0 {
		t.Errorf("UserSessions(alice) = %d sessions, %v; want none: a run-based session ends with the run, so it is never recorded for distillation", len(recorded), err)
	}
}
