// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const gatewayMemoryProjectKey = "memory_project_id"

func TestTheGatewaysProjectKeyBindsProjectMemoryOnTheFirstRun(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true,
		&llm.ChatResponse{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "project_probe", Arguments: `{}`}}},
		stop("done"))
	var (
		mu   sync.Mutex
		seen []string
	)
	if err := agent.tools.Register(&testBuiltinTool{
		name: "project_probe",
		execFn: func(_ context.Context, _ map[string]any, toolCtx *tool.Context) (*tool.Result, error) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, toolCtx.AgentMemory.ProjectID())
			return tool.OK("ok"), nil
		},
	}); err != nil {
		t.Fatalf("Register(project_probe): %v", err)
	}
	msg := newUserMessage("hello")
	msg.Metadata = map[string]any{gatewayMemoryProjectKey: "acme"}
	if _, err := agent.HandleTask(t.Context(), "task-1", msg, a2a.UserProperties{ClientID: "alice", UserID: "alice"}); err != nil {
		t.Fatalf("HandleTask: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "acme" {
		t.Errorf("project of the memory handle a tool received = %v, want [acme] from metadata.%s", seen, gatewayMemoryProjectKey)
	}
}

func TestTheGatewaysProjectKeyBindsProjectMemoryOnResume(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	state := newTestTaskState(agent)
	state.UserProps.UserID, state.UserProps.ClientID = "alice", "alice"
	state.GatewayMetadata = map[string]string{gatewayMemoryProjectKey: "acme"}
	toolCtx := agent.buildToolCtxFromState(t.Context(), state, defaultPauseCallArgs(agent, state).sp)
	if toolCtx.AgentMemory == nil || toolCtx.AgentMemory.ProjectID() != "acme" {
		t.Errorf("resumed task's memory project = %+v, want acme from gateway metadata %s", toolCtx.AgentMemory, gatewayMemoryProjectKey)
	}
}
