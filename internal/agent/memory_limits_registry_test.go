// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func TestAMemoryAgentPublishesItsLimitsWhileItRunsAndWithdrawsThemWhenItStops(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Limits = agentmemory.Config{MaxEntries: 7, MaxTotalChars: 4000}
	if _, known := memory.LimitsFor("test-agent"); known {
		t.Fatal("limits known before the agent registered")
	}

	registerMemoryFully(agent)

	got, known := memory.LimitsFor("test-agent")
	if !known || got.MaxEntries != 7 || got.MaxTotalChars != 4000 {
		t.Errorf("limits of a running memory agent = %+v, %v; want its own configured limits", got, known)
	}

	agent.unregisterMemory()

	if _, known = memory.LimitsFor("test-agent"); known {
		t.Error("limits still known after the agent stopped, so a later review would be capped by an agent that is gone")
	}
}

func TestAnAgentWithMemoryOffPublishesNoLimits(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, false)

	registerMemoryFully(agent)

	if _, known := memory.LimitsFor("test-agent"); known {
		t.Error("an agent with the memory flag off published limits")
	}
}

func registerMemoryFully(a *Agent) {
	a.registerMemoryHandlers()
	a.registerMemoryHosting()
}

func TestAMemoryAgentThatIsStoppedAndStartedAgainIsHostedAndApprovableAgain(t *testing.T) {
	t.Parallel()
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	svc := newMockServices(newMockLLM(), newMemSessionStore())
	svc.brk = newMockBroker()
	svc.agentMemory = memory
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	svc.featureRegistry = reg
	agent := New(AgentConfig{
		Name: "test-agent", Namespace: "test-ns",
		AgentMemory: &AgentMemoryConfig{Enabled: true, Limits: agentmemory.Config{MaxEntries: 3}, Pipeline: AgentMemoryPipelineConfig{Background: true}},
	})
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = agent.Stop(context.Background()) })
	proposal, _, err := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{}).AddTo(t.Context(), agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
	if err != nil {
		t.Fatalf("AddTo: %v", err)
	}
	hosting := func() (limits, hosted, distiller bool) {
		_, limits = memory.LimitsFor("test-agent")
		hosted, distiller = memory.HostsAgent("test-agent")
		return limits, hosted, distiller
	}

	if err = agent.Start(t.Context()); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if limits, hosted, distiller := hosting(); !limits || !hosted || !distiller {
		t.Fatalf("after Init and Start: limits %v, hosted %v, distiller %v; want all three", limits, hosted, distiller)
	}
	if err = agent.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if limits, hosted, distiller := hosting(); limits || hosted || distiller {
		t.Fatalf("after Stop: limits %v, hosted %v, distiller %v; want none", limits, hosted, distiller)
	}

	if err = agent.Start(t.Context()); err != nil {
		t.Fatalf("second Start: %v", err)
	}

	if limits, hosted, distiller := hosting(); !limits || !hosted || !distiller {
		t.Errorf("after Stop and Start: limits %v, hosted %v, distiller %v; want all three back", limits, hosted, distiller)
	}
	if _, err = memory.ReviewHostedKnowledge(t.Context(), "rita", "test-agent", proposal.ID, proposal.Version, true); err != nil {
		t.Errorf("approval after a restart in the same process = %v, want it approved", err)
	}
}
