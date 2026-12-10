// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"cmp"
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/structured"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type originProbe struct {
	mu      sync.Mutex
	origins []agentmemory.Origin
}

func (p *originProbe) record(o agentmemory.Origin) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.origins = append(p.origins, o)
}

func (p *originProbe) seen() []agentmemory.Origin {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agentmemory.Origin(nil), p.origins...)
}

const noMemoryHandle agentmemory.Origin = "no memory handle"

const structuredRequestType = "structured_invocation_request"

type probeTask struct {
	name      string
	metadata  map[string]any
	structure bool
	props     a2a.UserProperties
}

func (pt probeTask) message() a2a.Message {
	msg := newUserMessage("hello")
	msg.Metadata = pt.metadata
	if pt.structure {
		msg.Parts = append(msg.Parts, a2a.NewDataPart(map[string]any{"type": structuredRequestType, "workflow_name": "wf", "node_id": "n1"}))
	}
	return msg
}

func (pt probeTask) userProps() a2a.UserProperties {
	props := pt.props
	props.ClientID, props.UserID = cmp.Or(props.ClientID, "alice"), "alice"
	return props
}

func newProbeAgent(t *testing.T, structure bool) (*Agent, *originProbe, *agentmemory.Service) {
	t.Helper()
	agent, _, memory := newMemoryTestAgent(t, true,
		&llm.ChatResponse{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "memory_probe", Arguments: `{}`}}},
		stop("done"))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	if structure {
		handler, err := structured.NewHandler(structured.HandlerConfig{MaxRetries: 1, Logger: slog.Default()})
		if err != nil {
			t.Fatalf("structured.NewHandler: %v", err)
		}
		agent.structuredHandler = handler
	}
	probe := &originProbe{}
	if err := agent.tools.Register(&testBuiltinTool{
		name: "memory_probe",
		execFn: func(_ context.Context, _ map[string]any, toolCtx *tool.Context) (*tool.Result, error) {
			if toolCtx.AgentMemory == nil {
				probe.record(noMemoryHandle)
				return tool.OK("ok"), nil
			}
			probe.record(toolCtx.AgentMemory.Origin())
			return tool.OK("ok"), nil
		},
	}); err != nil {
		t.Fatalf("Register(memory_probe): %v", err)
	}
	return agent, probe, memory
}

func untrustedChannel(channel string) a2a.UserProperties {
	props := a2a.UserProperties{}
	props.Channel = channel
	return props
}

func scheduledRunBased() map[string]any { return map[string]any{"sessionBehavior": "RUN_BASED"} }

func TestOnlyDelegatedTasksBindMemoryAsToolResultOrigin(t *testing.T) {
	t.Parallel()
	cases := []struct {
		probeTask
		want agentmemory.Origin
	}{
		{probeTask{name: "a user's own task"}, agentmemory.OriginUserTurn},
		{probeTask{name: "a scheduled run-based task", metadata: scheduledRunBased(), props: a2a.UserProperties{Trigger: a2a.TriggerScheduled}}, agentmemory.OriginUserTurn},
		{probeTask{name: "a task at call depth 1", props: a2a.UserProperties{CallDepth: 1}}, agentmemory.OriginToolResult},
		{probeTask{name: "a task a peer delegated", props: a2a.UserProperties{DelegatingAgentName: "boss"}}, agentmemory.OriginToolResult},
		{probeTask{name: "a structured invocation", structure: true}, agentmemory.OriginToolResult},
		{probeTask{name: "an event-triggered task", props: a2a.UserProperties{Trigger: a2a.TriggerEvent}}, noMemoryHandle},
		{probeTask{name: "a task from the event mesh", props: untrustedChannel("event_mesh")}, noMemoryHandle},
		{probeTask{name: "a task from a webhook", props: untrustedChannel("webhook")}, agentmemory.OriginToolResult},
		{probeTask{name: "a task from an MCP client", props: untrustedChannel("mcp")}, agentmemory.OriginToolResult},
		{probeTask{name: "a task from the web UI", props: untrustedChannel("webui")}, agentmemory.OriginUserTurn},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, probe, _ := newProbeAgent(t, tc.structure)
			if _, err := agent.HandleTask(t.Context(), "task-1", tc.message(), tc.userProps()); err != nil {
				t.Fatalf("HandleTask: %v", err)
			}
			got := probe.seen()
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("origin of the memory handle a tool received = %v, want [%s]", got, tc.want)
			}
		})
	}
}

func TestResumedTasksBindMemoryLikeTheirFirstRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		shape func(state *TaskExecutionState)
		want  agentmemory.Origin
	}{
		{"a user's own task", func(*TaskExecutionState) {}, agentmemory.OriginUserTurn},
		{"a run-based task", func(s *TaskExecutionState) { s.IsRunBased = true }, agentmemory.OriginUserTurn},
		{"a task at call depth 1", func(s *TaskExecutionState) { s.UserProps.CallDepth = 1 }, agentmemory.OriginToolResult},
		{"a task a peer delegated", func(s *TaskExecutionState) { s.UserProps.DelegatingAgentName = "boss" }, agentmemory.OriginToolResult},
		{"a structured invocation", func(s *TaskExecutionState) { s.StructuredCtx = &structured.Context{} }, agentmemory.OriginToolResult},
		{"an event-triggered task", func(s *TaskExecutionState) { s.UserProps.Trigger = a2a.TriggerEvent }, noMemoryHandle},
		{"a task from the event mesh", func(s *TaskExecutionState) { s.UserProps.Channel = "event_mesh" }, noMemoryHandle},
		{"a task from an MCP client", func(s *TaskExecutionState) { s.UserProps.Channel = "mcp" }, agentmemory.OriginToolResult},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newMemoryTestAgent(t, true)
			state := newTestTaskState(agent)
			state.UserProps.UserID, state.UserProps.ClientID = "alice", "alice"
			tc.shape(state)
			toolCtx := agent.buildToolCtxFromState(t.Context(), state, defaultPauseCallArgs(agent, state).sp)
			if toolCtx.AgentMemory == nil {
				if tc.want != noMemoryHandle {
					t.Fatal("a resumed task for alice has no memory handle")
				}
				return
			}
			if got := toolCtx.AgentMemory.Origin(); got != tc.want {
				t.Errorf("origin of the resumed task's memory handle = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRunScopedTasksAreNotRecordedForDistillation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		probeTask
		wantRecorded bool
	}{
		{probeTask{name: "a user's own task"}, true},
		{probeTask{name: "a run-based task", metadata: scheduledRunBased()}, false},
		{probeTask{name: "a scheduled run-based task", metadata: scheduledRunBased(), props: a2a.UserProperties{Trigger: a2a.TriggerScheduled}}, false},
		{probeTask{name: "a structured invocation", structure: true}, false},
		{probeTask{name: "an evaluation trial", props: a2a.UserProperties{ClientID: a2a.EvalGatewayID}}, false},
		{probeTask{name: "an event-triggered task", props: a2a.UserProperties{Trigger: a2a.TriggerEvent}}, false},
		{probeTask{name: "a task from an MCP client", props: untrustedChannel("mcp")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, memory := newProbeAgent(t, tc.structure)
			if _, err := agent.HandleTask(t.Context(), "task-1", tc.message(), tc.userProps()); err != nil {
				t.Fatalf("HandleTask: %v", err)
			}
			recorded, err := memory.Watermarks().UserSessions(t.Context(), agentmemory.SessionQuery{AgentName: "test-agent", UserID: "alice", AnyProject: true, Limit: 10})
			if err != nil {
				t.Fatalf("UserSessions: %v", err)
			}
			if got := len(recorded) > 0; got != tc.wantRecorded {
				t.Errorf("watermarks recorded for alice = %d, want recorded = %v", len(recorded), tc.wantRecorded)
			}
		})
	}
}
