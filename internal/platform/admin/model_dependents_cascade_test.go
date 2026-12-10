// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func (a *recordingAWE) removedPaths() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.removals)
}

func TestUndeployDependents_AsksTheExecutorForEveryAgentThatMayStillRun(t *testing.T) {
	t.Parallel()
	const alias = "cascade-model"
	ctrl, awe := recordingControlClient(t)
	db := testOpenDB(t)
	env := newAgentDeleteEnv(db, ctrl)
	env.deploySvc.awes = awe
	handler := NewModelDependentsHandler(env.agentRepo, nil, nil, store.NewModelConfigRepo(db), env.deploySvc, slog.Default())
	toolsetNamingTheModel := seedToolsetNamingModel(t, db, alias)

	cases := []struct {
		name              string
		history           []seededDeployment
		modelNamedByATool bool
		wantRemoved       bool
	}{
		{name: "cleanly undeployed", history: []seededDeployment{{DeployActionDeploy, DeployStatusSuccess}, {DeployActionUndeploy, DeployStatusSuccess}}},
		{name: "never deployed"},
		{name: "failed deploy", history: []seededDeployment{{DeployActionDeploy, DeployStatusFailed}}, wantRemoved: true},
		{name: "deploy still pending", history: []seededDeployment{{DeployActionDeploy, "pending"}}, wantRemoved: true},
		{name: "failed undeploy", history: []seededDeployment{{DeployActionDeploy, DeployStatusSuccess}, {DeployActionUndeploy, DeployStatusFailed}}, wantRemoved: true},
		{name: "deployed with a toolset tool on the model", history: []seededDeployment{{DeployActionDeploy, DeployStatusFailed}}, modelNamedByATool: true, wantRemoved: true},
	}
	var wantRemoved []string
	for _, tc := range cases {
		ownModel := alias
		if tc.modelNamedByATool {
			ownModel = "agent-own-model"
		}
		created, err := env.agentSvc.Create(t.Context(), CreateAgentRequest{
			Name:          strings.ReplaceAll(tc.name, " ", "-"),
			Description:   "agent whose last deployment decides whether the cascade undeploys it",
			SystemPrompt:  deleteGateAgentPrompt,
			ModelProvider: []string{ownModel},
		}, "test-user")
		if err != nil {
			t.Fatalf("create %s: %v", tc.name, err)
		}
		id := created.ID
		if tc.modelNamedByATool {
			if err := env.agentRepo.Update(t.Context(), storedAgent(t, env.agentRepo, id), []string{toolsetNamingTheModel}, nil, nil, nil, nil); err != nil {
				t.Fatalf("bind toolset to %s: %v", tc.name, err)
			}
		}
		env.seedHistory(t, id, tc.history)
		if tc.wantRemoved {
			wantRemoved = append(wantRemoved, "rollout "+AgentInstanceName(&store.Agent{ID: id}))
		}
	}

	failed, err := handler.UndeployDependents(t.Context(), alias)
	if err != nil || len(failed) != 0 {
		t.Fatalf("UndeployDependents = %v, %v, want every undeploy to succeed", failed, err)
	}

	got := awe.removedPaths()
	slices.Sort(got)
	slices.Sort(wantRemoved)
	if !slices.Equal(got, wantRemoved) {
		t.Errorf("AWE rollouts = %v, want exactly %v", got, wantRemoved)
	}
}

func seedToolsetNamingModel(t *testing.T, db *store.DB, alias string) string {
	t.Helper()
	repo := store.NewToolPackageRepo(db)
	pkg := &store.ToolPackage{Name: "cascade_tools", DiscoveryStatus: "ready", CreatedBy: "test", UpdatedBy: "test"}
	if err := repo.Create(t.Context(), pkg); err != nil {
		t.Fatalf("create toolset: %v", err)
	}
	config := `{"summarize":{"_model_alias":"` + alias + `"}}`
	if err := repo.SetToolsetConfig(t.Context(), pkg.ID, &config, "test"); err != nil {
		t.Fatalf("set toolset config: %v", err)
	}
	return pkg.Name
}
