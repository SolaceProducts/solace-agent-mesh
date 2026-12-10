// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"log/slog"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory/memoryjobs"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const AgentMemoryJobsComponent = "agent-memory-jobs"

func RegisterAgentMemoryJobs(rt *runtime.Runtime) bool {
	memory := rt.Services().AgentMemory()
	if memory == nil {
		return false
	}
	rt.Register(AgentMemoryJobsComponent, memoryjobs.New(memory))
	return true
}

func RegisterAgentMemoryLeader(rt *runtime.Runtime, namespace string, logger *slog.Logger) error {
	if !RegisterAgentMemoryJobs(rt) {
		return nil
	}
	return RegisterLeader(rt, NewLeader(rt.Services(), namespace, leader.RoleAWE, logger))
}
