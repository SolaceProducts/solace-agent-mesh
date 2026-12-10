// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func TestRecordDeployment_UndeployOfAnAgentDeletedMeanwhileIsNotAnError(t *testing.T) {
	t.Parallel()
	deletedAgentID := idgen.New()
	ctrl, _ := recordingControlClient(t)
	env := newAgentDeleteEnv(testOpenDB(t), ctrl)
	gone := func(action string) *store.AgentDeployment {
		return &store.AgentDeployment{ID: idgen.New(), AgentID: deletedAgentID, Action: action, CreatedBy: "system"}
	}

	resp, err := env.deploySvc.recordDeployment(t.Context(), gone(DeployActionUndeploy), "agent", nil)
	if err != nil || resp == nil || resp.Status != DeployStatusSuccess {
		t.Fatalf("recordDeployment(undeploy) = %v, %v, want a successful no-op", resp, err)
	}
	if _, err := env.deploySvc.recordDeployment(t.Context(), gone(DeployActionDeploy), "agent", nil); err == nil {
		t.Fatal("recordDeployment(deploy) for a deleted agent succeeded, want the persist error")
	}
}

func TestUndeploy_AgentAlreadyDeletedIsANoOp(t *testing.T) {
	t.Parallel()
	ctrl, _ := recordingControlClient(t)
	env := newAgentDeleteEnv(testOpenDB(t), ctrl)
	if err := env.deploySvc.Undeploy(t.Context(), idgen.New(), "system"); err != nil {
		t.Fatalf("Undeploy of a deleted agent = %v, want nil", err)
	}
}

func TestWorkflowUndeploy_WorkflowAlreadyDeletedIsANoOp(t *testing.T) {
	t.Parallel()
	ctrl, _ := recordingControlClient(t)
	env := newWorkflowDeleteEnv(testOpenDB(t), ctrl)
	if err := env.deploySvc.Undeploy(t.Context(), idgen.New(), "system"); err != nil {
		t.Fatalf("Undeploy of a deleted workflow = %v, want nil", err)
	}
}
