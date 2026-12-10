// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func RunAsCallerFromContext(ctx context.Context) runas.Caller {
	return RunAsCallerFor(ctx, UserIDFromContext(ctx))
}

func RunAsCallerFor(ctx context.Context, userID string) runas.Caller {
	credentialID := ""
	if id, ok := auth.SubjectFromContext(ctx); ok && id != nil {
		credentialID = id.CredentialID()
	}
	return runas.UserCaller(userID, credentialID, ScopesFromContext(ctx))
}

func (s *GatewayService) AuthorizeCreateRunAs(ctx context.Context, req CreateGatewayRequest, caller runas.Caller) error {
	prepared, err := prepareGatewayCreate(req, s.featureRegistry, nil)
	if err != nil {
		return err
	}
	return s.authorizePreparedCreateRunAs(ctx, prepared, caller)
}

func (s *GatewayService) AuthorizeUpdateRunAs(ctx context.Context, id string, req UpdateGatewayRequest, caller runas.Caller) error {
	newValues, isObject := req.Values.(map[string]any)
	if !isObject {
		return nil
	}
	existing, err := s.gatewayRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf(errGetGatewayWrap, err)
	}
	if existing == nil {
		return &NotFoundError{Resource: "entrypoint", ID: id}
	}
	merged, err := s.mergeAndValidateValues(existing, newValues)
	if err != nil {
		return err
	}
	return s.authorizeUpdateRunAs(ctx, caller, existing.ID, storedRunAsAccounts(existing), existing.Type, merged)
}

func (s *GatewayService) authorizePreparedCreateRunAs(ctx context.Context, req CreateGatewayRequest, caller runas.Caller) error {
	values, _ := req.Values.(map[string]any)
	added := runas.EntrypointAccounts(req.Type, values).Added(runas.Accounts{})
	err := s.runAs.Authorize(ctx, caller, runas.Entrypoint(""), added)
	return runas.FiledUnderEntrypointSetting(err, req.Type)
}

func (s *GatewayService) authorizeUpdateRunAs(ctx context.Context, caller runas.Caller, id string, accountsBefore runas.Accounts, entrypointType string, valuesAfter map[string]any) error {
	added := runas.EntrypointAccounts(entrypointType, valuesAfter).Added(accountsBefore)
	err := s.runAs.Authorize(ctx, caller, runas.Entrypoint(id), added)
	return runas.FiledUnderEntrypointSetting(err, entrypointType)
}

func storedRunAsAccounts(gw *store.Gateway) runas.Accounts {
	return runas.EntrypointAccounts(gw.Type, storedRunAsValues(gw))
}

func storedRunAsValues(gw *store.Gateway) map[string]any {
	if gw.Values == nil {
		return nil
	}
	var values map[string]any
	if json.Unmarshal([]byte(*gw.Values), &values) != nil {
		return nil
	}
	return values
}
