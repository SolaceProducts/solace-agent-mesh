// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
)

type RunAsAuthorizer interface {
	Authorize(ctx context.Context, caller runas.Caller, resource runas.Resource, added []string) error
}

func (s *ExperimentService) SetRunAsAuthorizer(a RunAsAuthorizer) {
	s.runAs = a
}

func (s *ExperimentService) CreateAs(ctx context.Context, req CreateExperimentRequest, caller runas.Caller) (*ExperimentResponse, error) {
	runAs, err := normalizeRunAs(req.RunAs)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeRunAs(ctx, caller, runas.Experiment(""), nil, runAs); err != nil {
		return nil, err
	}
	return s.Create(ctx, req, caller.UserID)
}

func (s *ExperimentService) UpdateAs(ctx context.Context, id string, req UpdateExperimentRequest, caller runas.Caller) (*ExperimentResponse, error) {
	if req.RunAsSet {
		runAs, err := normalizeRunAs(req.RunAs)
		if err != nil {
			return nil, err
		}
		existing, err := s.experiments.GetByID(ctx, id)
		if err != nil {
			return nil, mapExperimentUpdateErr(err, id)
		}
		if err := s.authorizeRunAs(ctx, caller, runas.Experiment(id), []string{runas.ExperimentAccount(existing.RunAs)}, runAs); err != nil {
			return nil, err
		}
	}
	return s.Update(ctx, id, req, caller.UserID)
}

func (s *ExperimentService) authorizeRunAs(ctx context.Context, caller runas.Caller, resource runas.Resource, before []string, runAs *string) error {
	authorizer := s.runAs
	if authorizer == nil {
		authorizer = (*runas.Authority)(nil)
	}
	return authorizer.Authorize(ctx, caller, resource, runas.Introduced(before, []string{runas.ExperimentAccount(runAs)}))
}
