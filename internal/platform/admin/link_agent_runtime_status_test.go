// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

func TestLinkAgentRuntimeStatusSaysWhenAnotherAgentHoldsItsName(t *testing.T) {
	t.Parallel()
	const agentID = "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	meshName := linkAgentMeshName(agentID)
	card := a2a.AgentCard{Name: meshName, URL: "solace:" + meshName}

	served := platpkg.NewAgentRegistry()
	served.AddOrUpdateInstance(card, a2a.LinkAgentInstanceID(meshName))
	status := (&LinkAgentService{agentRegistry: served}).runtimeStatus(agentID, DisplayStatusDeployed)
	if status.Status() != platpkg.RuntimeStatusRunning || len(status.Problems()) != 0 {
		t.Fatalf("a link agent its entrypoint publishes: status %q problems %+v", status.Status(), status.Problems())
	}

	taken := platpkg.NewAgentRegistry()
	taken.AddOrUpdateInstance(card, "native-7f9c")
	status = (&LinkAgentService{agentRegistry: taken}).runtimeStatus(agentID, DisplayStatusDeployed)
	inUse := slices.ContainsFunc(status.Problems(), func(p Problem) bool { return p.ID == platpkg.LinkAgentNameInUseProblemID })
	if status.Status() != platpkg.RuntimeStatusDegraded || !inUse {
		t.Fatalf("a link agent whose name another agent publishes: status %q problems %+v", status.Status(), status.Problems())
	}
}
