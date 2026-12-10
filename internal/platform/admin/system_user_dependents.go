// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type systemUserDependents struct {
	entrypoints *store.GatewayRepo
	deployments *store.GatewayDeploymentRepo
	experiments *store.EvalExperimentRepo
}

func (s *RBACService) SetSystemUserDependents(entrypoints *store.GatewayRepo, deployments *store.GatewayDeploymentRepo, experiments *store.EvalExperimentRepo) {
	s.dependents = systemUserDependents{entrypoints: entrypoints, deployments: deployments, experiments: experiments}
}

type SystemUserDependents struct {
	Entrypoints []EntrypointDependent
	Experiments []ExperimentDependent
}

type EntrypointDependent struct {
	ID       string
	Name     string
	Type     string
	Saved    bool
	Deployed bool
}

type ExperimentDependent struct {
	ID   string
	Name string
}

var errSystemUserDependentsNotConfigured = errors.New("service account dependent lookup not configured")

func (s *RBACService) SystemUserDependents(ctx context.Context, sub string) (*SystemUserDependents, error) {
	if s.dependents.entrypoints == nil || s.dependents.experiments == nil {
		return nil, errSystemUserDependentsNotConfigured
	}
	return s.dependents.dependentsOf(ctx, sub)
}

func (r systemUserDependents) dependentsOf(ctx context.Context, sub string) (*SystemUserDependents, error) {
	found := &SystemUserDependents{Entrypoints: []EntrypointDependent{}, Experiments: []ExperimentDependent{}}
	if r.entrypoints != nil {
		entrypoints, err := r.entrypointsRunningAs(ctx, sub)
		if err != nil {
			return nil, err
		}
		found.Entrypoints = entrypoints
	}
	if r.experiments != nil {
		experiments, err := r.experimentsRunningAs(ctx, sub)
		if err != nil {
			return nil, err
		}
		found.Experiments = experiments
	}
	return found, nil
}

func (r systemUserDependents) refuseInUse(ctx context.Context, sub string) error {
	found, err := r.dependentsOf(ctx, sub)
	if err != nil {
		return err
	}
	entrypoints := make([]string, len(found.Entrypoints))
	deployedAsIt := false
	for i, e := range found.Entrypoints {
		entrypoints[i] = e.Name
		deployedAsIt = deployedAsIt || e.Deployed
	}
	experiments := make([]string, len(found.Experiments))
	for i, e := range found.Experiments {
		experiments[i] = e.Name
	}
	users := appendNamed(appendNamed(nil, "entrypoint", entrypoints), "evaluation experiment", experiments)
	if len(users) == 0 {
		return nil
	}
	return sayableConflict{&ConflictError{
		Message: fmt.Sprintf("The service account is in use by %s. %s", strings.Join(users, ", and by "), inUseRemedy(len(entrypoints), len(experiments), deployedAsIt)),
	}}
}

func (r systemUserDependents) experimentsRunningAs(ctx context.Context, sub string) ([]ExperimentDependent, error) {
	rows, err := r.experiments.ListRunAs(ctx)
	if err != nil {
		return nil, err
	}
	found := []ExperimentDependent{}
	for _, row := range rows {
		if runas.ExperimentAccount(row.RunAs) == sub {
			found = append(found, ExperimentDependent{ID: row.ID, Name: row.Name})
		}
	}
	return found, nil
}

func inUseRemedy(entrypoints, experiments int, deployedAsIt bool) string {
	target, pronoun := "them", "them"
	switch {
	case entrypoints == 1 && experiments == 0:
		target, pronoun = "that entrypoint", "it"
	case entrypoints == 0 && experiments == 1:
		target, pronoun = "that evaluation experiment", "it"
	}
	remedy := fmt.Sprintf("To delete this service account, first delete %s or set %s to run as another service account.", target, pronoun)
	if deployedAsIt {
		remedy += " An entrypoint you have already changed must also be redeployed, because a deployed entrypoint keeps running as this service account until then."
	}
	return remedy
}

func (r systemUserDependents) entrypointsRunningAs(ctx context.Context, sub string) ([]EntrypointDependent, error) {
	rows, err := r.entrypoints.ListValues(ctx)
	if err != nil {
		return nil, err
	}
	deployed, err := r.deployedRunAsPrincipals(ctx)
	if err != nil {
		return nil, err
	}
	found := []EntrypointDependent{}
	for _, row := range rows {
		saved, err := savedRunAsAccounts(row.ID, row.Type, row.Values)
		if err != nil {
			return nil, err
		}
		dependent := EntrypointDependent{ID: row.ID, Name: row.Name, Type: row.Type, Saved: slices.Contains(saved.Active, sub), Deployed: slices.Contains(deployed[row.ID], sub)}
		if dependent.Saved || dependent.Deployed || slices.Contains(saved.Named, sub) {
			found = append(found, dependent)
		}
	}
	return found, nil
}

func savedRunAsAccounts(entrypointID, entrypointType string, saved *string) (runas.Accounts, error) {
	values := map[string]any{}
	if saved != nil && json.Unmarshal([]byte(*saved), &values) != nil {
		return runas.Accounts{}, fmt.Errorf("the saved configuration of entrypoint %s does not parse, so the service account in-use check cannot read it", entrypointID)
	}
	return runas.EntrypointAccounts(entrypointType, values), nil
}

func (r systemUserDependents) deployedRunAsPrincipals(ctx context.Context) (map[string][]string, error) {
	if r.deployments == nil {
		return nil, nil
	}
	desired, err := r.deployments.Desired(ctx)
	if err != nil {
		return nil, err
	}
	principals := make(map[string][]string, len(desired))
	for entrypointID, deployment := range desired {
		if deployment.Action == DeployActionUndeploy || deployment.GatewayConfigSnapshot == nil {
			continue
		}
		var config map[string]any
		if yaml.Unmarshal([]byte(*deployment.GatewayConfigSnapshot), &config) != nil {
			return nil, fmt.Errorf("the deployed configuration of entrypoint %s (deployment %s) does not parse, so the service account in-use check cannot read it", entrypointID, deployment.ID)
		}
		deployed, err := decodeDeployedSnapshot[DeployedGatewayInfo](deployment.GatewayDataSnapshot)
		if err != nil {
			return nil, fmt.Errorf("the deployed values of entrypoint %s (deployment %s) do not parse, so the service account in-use check cannot read them", entrypointID, deployment.ID)
		}
		if deployed == nil || deployed.Type == "" {
			principals[entrypointID] = runAsPrincipals(config)
			continue
		}
		values, _ := deployed.Values.(map[string]any)
		principals[entrypointID] = runas.EntrypointAccounts(deployed.Type, values).Active
	}
	return principals, nil
}

func appendNamed(phrases []string, kind string, names []string) []string {
	if len(names) == 0 {
		return phrases
	}
	if len(names) > 1 {
		kind += "s"
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return append(phrases, kind+" "+joinWithAnd(quoted))
}

func joinWithAnd(items []string) string {
	last := len(items) - 1
	switch last {
	case 0:
		return items[0]
	case 1:
		return items[0] + " and " + items[1]
	}
	return strings.Join(items[:last], ", ") + ", and " + items[last]
}
