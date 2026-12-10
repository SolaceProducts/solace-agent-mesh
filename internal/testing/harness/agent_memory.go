// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"context"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func (h *TestHarness) agentMemoryOverride() *AgentMemoryOverride {
	if h.scenario.ConfigOverrides == nil || h.scenario.ConfigOverrides.AgentConfig == nil {
		return nil
	}
	return h.scenario.ConfigOverrides.AgentConfig.AgentMemory
}

func (h *TestHarness) setupAgentMemories(ctx context.Context) error {
	if h.agentMemory == nil {
		return fmt.Errorf("setup_agent_memories needs test_runner_config_overrides.agent_config.agent_memory")
	}
	for i, seed := range h.scenario.SetupAgentMemories {
		kind := agentmemory.Kind(seed.Kind)
		if !kind.Valid() || seed.UserID == "" || seed.Content == "" {
			return fmt.Errorf("setup_agent_memories[%d]: user_id, a valid kind and content are required", i)
		}
		var err error
		if seed.WrittenByUser {
			_, err = h.agentMemory.AddByPerson(ctx, seed.UserID, agentmemory.Config{}, kind, seed.Content)
		} else {
			handle := h.agentMemory.ForUser(ctx, seed.UserID, setupMemoryAgentName, agentmemory.Config{}, agentmemory.Source{})
			if handle == nil {
				return fmt.Errorf("setup_agent_memories[%d]: user %q has no memory", i, seed.UserID)
			}
			_, _, err = handle.Add(ctx, kind, seed.Content)
		}
		if err != nil {
			return fmt.Errorf("setup_agent_memories[%d]: %w", i, err)
		}
	}
	return nil
}

const setupMemoryAgentName = "setup"
