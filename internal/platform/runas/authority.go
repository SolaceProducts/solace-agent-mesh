// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runas

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apierr"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/strutil"
)

const (
	resourceKindEntrypoint = "entrypoint"
	resourceKindExperiment = "evaluation_experiment"
)

type Resource struct {
	Kind string
	ID   string
}

func Entrypoint(id string) Resource { return Resource{Kind: resourceKindEntrypoint, ID: id} }

func Experiment(id string) Resource { return Resource{Kind: resourceKindExperiment, ID: id} }

const (
	lookupGatewayID      = ""
	snapshotRefreshLimit = 5 * time.Second

	msgAuthorizationUnavailable = "Authorization state is unavailable on this instance, so the Run As service account cannot be checked. Try again."
)

var errAuthorityNotWired = errors.New("run-as authority is not wired into this service")

type RefusedError struct{ *apierr.ForbiddenError }

func (e RefusedError) Unwrap() error { return e.ForbiddenError }

type UnavailableError struct{ *apierr.UnavailableError }

func (e UnavailableError) Unwrap() error { return e.UnavailableError }

func unavailable(cause error) error {
	return UnavailableError{&apierr.UnavailableError{Message: msgAuthorizationUnavailable, Cause: cause}}
}

func Unavailable(err error) (*apierr.UnavailableError, bool) {
	unavailable, ok := errors.AsType[UnavailableError](err)
	if !ok {
		return nil, false
	}
	return unavailable.UnavailableError, true
}

func Refusal(err error) (*apierr.ForbiddenError, bool) {
	refused, ok := errors.AsType[RefusedError](err)
	if !ok {
		return nil, false
	}
	return refused.ForbiddenError, true
}

type Caller struct {
	UserID       string
	CredentialID string
	Scopes       []string
	platform     bool
	preview      bool
}

func UserCaller(userID, credentialID string, scopes []string) Caller {
	return Caller{UserID: userID, CredentialID: credentialID, Scopes: scopes}
}

func PlatformCaller(name string) Caller {
	return Caller{UserID: name, platform: true}
}

func (c Caller) Previewing() Caller {
	c.preview = true
	return c
}

type PrincipalResolver interface {
	Lookup(userID, gatewayID string, gatewayContext map[string]any) (rbac.Resolution, error)
	Refresh(ctx context.Context) error
}

type AccountDirectory interface {
	SystemUserID(ctx context.Context, issuer, sub string) (string, error)
}

type Authority struct {
	resolver PrincipalResolver
	accounts AccountDirectory
	logger   *slog.Logger
}

func NewAuthority(resolver PrincipalResolver, accounts AccountDirectory, logger *slog.Logger) *Authority {
	return &Authority{resolver: resolver, accounts: accounts, logger: logger}
}

func (a *Authority) Authorize(ctx context.Context, caller Caller, resource Resource, added []string) error {
	if caller.platform {
		return nil
	}
	if len(added) == 0 {
		return nil
	}
	if a == nil {
		return unavailable(errAuthorityNotWired)
	}
	if err := a.refreshSnapshot(ctx); err != nil {
		return err
	}
	for _, account := range added {
		if rbac.ClaimsLiveAgentNamespace(account) {
			return &apierr.ValidationError{Message: liveAgentAccountMessage(account), Field: keyRunAsCamel}
		}
		res, err := a.resolver.Lookup(account, lookupGatewayID, nil)
		if err != nil {
			return unavailable(err)
		}
		if err := a.requireExists(ctx, account, res); err != nil {
			return err
		}
		if missing := rbac.UnsatisfiedScopes(caller.Scopes, res.Scopes); len(missing) > 0 {
			slices.Sort(missing)
			a.auditRefusal(caller, resource, account, missing)
			return RefusedError{&apierr.ForbiddenError{Message: exceedsCallerMessage(resource, account, missing)}}
		}
	}
	return nil
}

func (a *Authority) Assignable(ctx context.Context, caller Caller, accounts []string) ([]string, error) {
	if caller.platform {
		return slices.Clone(accounts), nil
	}
	if a == nil {
		return nil, unavailable(errAuthorityNotWired)
	}
	if err := a.refreshSnapshot(ctx); err != nil {
		return nil, err
	}
	assignable := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if rbac.ClaimsLiveAgentNamespace(account) {
			continue
		}
		res, err := a.resolver.Lookup(account, lookupGatewayID, nil)
		if err != nil {
			return nil, unavailable(err)
		}
		if len(rbac.UnsatisfiedScopes(caller.Scopes, res.Scopes)) == 0 {
			assignable = append(assignable, account)
		}
	}
	return assignable, nil
}

func (a *Authority) refreshSnapshot(ctx context.Context) error {
	refreshCtx, cancel := context.WithTimeout(ctx, snapshotRefreshLimit)
	defer cancel()
	if err := a.resolver.Refresh(refreshCtx); err != nil {
		return unavailable(err)
	}
	return nil
}

func (a *Authority) requireExists(ctx context.Context, account string, res rbac.Resolution) error {
	if rbac.IsReservedSystemUserSub(account) || len(res.Roles) > 0 {
		return nil
	}
	id, err := a.accounts.SystemUserID(ctx, rbac.SystemUserIssuer, account)
	if err != nil {
		return unavailable(err)
	}
	if id == "" {
		return &apierr.ValidationError{
			Message: unknownAccountMessage(account),
			Field:   keyRunAsCamel,
		}
	}
	return nil
}

func (a *Authority) auditRefusal(caller Caller, resource Resource, account string, missing []string) {
	logger := a.logger
	if caller.CredentialID != "" {
		logger = logger.With("credentialID", caller.CredentialID)
	}
	logger.Warn("rbac audit",
		"event", "rbac_mutation",
		"action", "rejected",
		"resource", resource.Kind,
		"resourceId", resource.ID,
		"actorFP", strutil.PIIFingerprint(caller.UserID),
		"runAs", account,
		"missingScopes", strings.Join(missing, ","),
		"dryRun", caller.preview)
}

var builtInAccountByKind = map[string]string{
	resourceKindEntrypoint: DefaultAccount,
	resourceKindExperiment: EvalAccount,
}

var resourceNouns = map[string]string{
	resourceKindEntrypoint: "entrypoint",
	resourceKindExperiment: "experiment",
}

func exceedsCallerMessage(resource Resource, account string, missing []string) string {
	noun, name, scopes := resourceNouns[resource.Kind], rbac.SystemUserName(account), strings.Join(missing, ", ")
	if account == builtInAccountByKind[resource.Kind] {
		return fmt.Sprintf("You cannot run this %s as the built-in service account %q, which an %s runs as when no service account is set. That service account holds scopes you do not hold (%s). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this %s, set it with sam config apply.",
			noun, name, noun, scopes, noun)
	}
	return fmt.Sprintf("You cannot set this %s to run as the service account %q: it holds scopes you do not hold (%s). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this %s, change it with sam config apply.",
		noun, name, scopes, noun)
}

func unknownAccountMessage(account string) string {
	return fmt.Sprintf("Run As names the service account %q, which does not exist. Create it first, or specify an existing service account.", rbac.SystemUserName(account))
}

func liveAgentAccountMessage(account string) string {
	return fmt.Sprintf("Run As names %q, a Live Agent's own identity, which only the Live Agent itself runs as. Specify another service account.", rbac.SystemUserName(account))
}
