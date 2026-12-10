// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"cmp"
	"context"
	"net/http"

	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	runAsAccountsSuffix           = "/runAsAccounts"
	experimentRunAsAccountsSuffix = "/evaluations/runAsAccounts"
)

var (
	runAsAccountsScopes           = []string{rbac.ScopeEntrypointCreate, rbac.ScopeEntrypointUpdate}
	experimentRunAsAccountsScopes = []string{rbac.ScopeEvaluationCreate, rbac.ScopeEvaluationUpdate}
)

type RunAsAccountResponse struct {
	Name        string `json:"name"`
	Sub         string `json:"sub"`
	DisplayName string `json:"displayName"`
	IsDefault   bool   `json:"isDefault"`
}

type serviceAccountLister interface {
	ListSystemUsers(ctx context.Context) ([]SystemUserResponse, error)
}

type runAsAccountsHandler struct {
	accounts   serviceAccountLister
	authority  *runas.Authority
	candidates func([]SystemUserResponse) []SystemUserResponse
	defaultSub string
}

func registerRunAsAccountsRoutes(mux *http.ServeMux, accounts serviceAccountLister, authority *runas.Authority) {
	entrypoints := runAsAccountsHandler{accounts: accounts, authority: authority, candidates: entrypointRunAsCandidates, defaultSub: runas.DefaultAccount}
	platpkg.HandleWebUIRoute(mux, http.MethodGet, runAsAccountsSuffix, requireAnyOfScope(runAsAccountsScopes, entrypoints.handleList))
	experiments := runAsAccountsHandler{accounts: accounts, authority: authority, candidates: experimentRunAsCandidates, defaultSub: runas.EvalAccount}
	platpkg.HandleWebUIRoute(mux, http.MethodGet, experimentRunAsAccountsSuffix, requireAnyOfScope(experimentRunAsAccountsScopes, experiments.handleList))
}

func entrypointRunAsCandidates(serviceAccounts []SystemUserResponse) []SystemUserResponse {
	return serviceAccounts
}

func experimentRunAsCandidates(serviceAccounts []SystemUserResponse) []SystemUserResponse {
	out := make([]SystemUserResponse, 0, len(serviceAccounts)+1)
	if eval, ok := rbac.LookupReservedSystemUser(runas.EvalAccount); ok {
		out = append(out, SystemUserResponse{Sub: eval.Sub, Name: rbac.SystemUserName(eval.Sub), DisplayName: eval.DisplayName})
	}
	for _, account := range serviceAccounts {
		if !rbac.IsReservedSystemUserSub(account.Sub) {
			out = append(out, account)
		}
	}
	return out
}

func (h runAsAccountsHandler) handleList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	serviceAccounts, err := h.accounts.ListSystemUsers(ctx)
	if err != nil {
		handleServiceErrorWithCause(w, err)
		return
	}
	candidates := h.candidates(serviceAccounts)
	subs := make([]string, len(candidates))
	for i, account := range candidates {
		subs[i] = account.Sub
	}
	assignable, err := h.authority.Assignable(ctx, RunAsCallerFromContext(ctx), subs)
	if unavailable, ok := runas.Unavailable(err); ok {
		writeErrorWithCause(w, http.StatusServiceUnavailable, unavailable.Message, nil, cmp.Or(unavailable.Cause, err))
		return
	}
	if err != nil {
		handleServiceErrorWithCause(w, err)
		return
	}
	writeJSON(w, http.StatusOK, unpagedResponse(assignableAccounts(candidates, assignable, h.defaultSub)))
}

func assignableAccounts(serviceAccounts []SystemUserResponse, assignable []string, defaultSub string) []RunAsAccountResponse {
	allowed := make(map[string]bool, len(assignable))
	for _, sub := range assignable {
		allowed[sub] = true
	}
	out := make([]RunAsAccountResponse, 0, len(assignable))
	for _, account := range serviceAccounts {
		if !allowed[account.Sub] || account.Sub == runas.LegacyChannelAliasAccount {
			continue
		}
		out = append(out, RunAsAccountResponse{
			Name:        account.Name,
			Sub:         account.Sub,
			DisplayName: account.DisplayName,
			IsDefault:   account.Sub == defaultSub,
		})
	}
	return out
}
