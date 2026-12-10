// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

type startFailingBroker struct {
	*mockBroker
	failQueue     bool
	failSubscribe bool
}

func (b *startFailingBroker) CreateQueue(name string, opts broker.QueueOptions) (broker.Queue, error) {
	if b.failQueue {
		return nil, errors.New("broker refused the queue")
	}
	return b.mockBroker.CreateQueue(name, opts)
}

func (b *startFailingBroker) Subscribe(q broker.Queue, topic string) error {
	if b.failSubscribe {
		return errors.New("broker refused the subscription")
	}
	return b.mockBroker.Subscribe(q, topic)
}

func memoryAgentOn(t *testing.T, brk broker.Broker) (*Agent, *agentmemory.Service) {
	t.Helper()
	agent := New(AgentConfig{Name: "mem-agent", Namespace: "test-ns", AgentMemory: &AgentMemoryConfig{
		Enabled: true, Pipeline: AgentMemoryPipelineConfig{Background: true},
	}})
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	svc := newMockServices(newMockLLM(), newMemSessionStore())
	svc.brk = brk
	svc.agentMemory = memory
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	svc.featureRegistry = reg
	agent.svc = svc
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return agent, memory
}

func assertNothingRegistered(t *testing.T, memory *agentmemory.Service, when string) {
	t.Helper()
	if _, known := memory.LimitsFor("mem-agent"); known {
		t.Errorf("limits of the agent registered %s, want none", when)
	}
	if hosted, distills := memory.HostsAgent("mem-agent"); hosted || distills {
		t.Errorf("agent hosted=%v distills=%v %s, want neither", hosted, distills, when)
	}
}

func TestAMemoryAgentRegistersNothingBetweenInitAndStart(t *testing.T) {
	t.Parallel()
	_, memory := memoryAgentOn(t, newMockBroker())

	assertNothingRegistered(t, memory, "after Init and before Start")
}

func TestAMemoryAgentThatFailsToStartIsNotLeftRegistered(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		brk  *startFailingBroker
	}{
		{"the request queue cannot be created", &startFailingBroker{mockBroker: newMockBroker(), failQueue: true}},
		{"a subscription is refused", &startFailingBroker{mockBroker: newMockBroker(), failSubscribe: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, memory := memoryAgentOn(t, tc.brk)

			if err := agent.Start(t.Context()); err == nil {
				t.Fatal("Start = nil, want the broker's refusal")
			}

			assertNothingRegistered(t, memory, "after a failed Start")
		})
	}
}
