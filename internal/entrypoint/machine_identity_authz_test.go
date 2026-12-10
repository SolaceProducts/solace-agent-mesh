// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type composerScopeResolver struct{ c *rbac.Composer }

func (r composerScopeResolver) ResolveScopes(userID string, _ []string) []string {
	res, _ := r.c.Lookup(userID, "", nil)
	return res.Scopes
}

func TestGatewayCore_MachineIdentityDelegation_RealGrants(t *testing.T) {
	t.Parallel()

	const staleRole = "stale_delegate_role"
	const currentRole = "current_invoke_role"

	roles, users, err := rbac.EmbeddedDefaults()
	if err != nil {
		t.Fatalf("EmbeddedDefaults: %v", err)
	}
	roles.Roles[staleRole] = rbac.RoleDefinition{Scopes: []string{"agent:*:delegate"}}
	roles.Roles[currentRole] = rbac.RoleDefinition{Scopes: []string{rbac.ScopeAgentInvokeAny}}
	users.Users[rbac.SystemUserPrincipal("stale-bot")] = rbac.UserAssignment{Roles: []string{staleRole}}
	users.Users[rbac.SystemUserPrincipal("current-bot")] = rbac.UserAssignment{Roles: []string{currentRole}}
	users.Users[rbac.SystemUserPrincipal("no-role-bot")] = rbac.UserAssignment{}

	composer := rbac.NewComposer(rbac.YAMLState{Roles: roles, Users: users, DefaultRoles: []string{currentRole}}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := composer.Rebuild(context.Background()); err != nil {
		t.Fatalf("composer rebuild: %v", err)
	}
	if res, _ := composer.Lookup(rbac.SystemUserPrincipal("stale-bot"), "", nil); !slices.Contains(res.Scopes, "agent:*:delegate") {
		t.Fatalf("stale-bot scopes = %v, want agent:*:delegate", res.Scopes)
	}

	tests := []struct {
		name  string
		sub   string
		agent string
		want  bool
	}{
		{"default service account reaches any agent", rbac.DefaultSystemUserSub, "AnyAgent", true},
		{"channel service account reaches the Orchestrator", rbac.ChannelSystemUserSub, "Orchestrator", true},
		{"channel service account is refused another agent", rbac.ChannelSystemUserSub, "OtherAgent", false},
		{"custom service account with the invoke scope is allowed", rbac.SystemUserPrincipal("current-bot"), "AnyAgent", true},
		{"custom service account holding only the pre-rename delegate scope is refused", rbac.SystemUserPrincipal("stale-bot"), "AnyAgent", false},
		{"custom service account with no role is refused", rbac.SystemUserPrincipal("no-role-bot"), "AnyAgent", false},
		{"identity that is not a service account falls back to the default roles", "event-mesh-gw1", "AnyAgent", true},
		{"unseeded service account is refused", rbac.SystemUserPrincipal("never-created"), "AnyAgent", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			core := newCanDelegateCore(t, "default_rbac")
			core.SetScopeResolver(composerScopeResolver{c: composer})
			ctx := auth.ContextWithSubject(context.Background(), auth.NewTestSubject(auth.SubjectFields{
				UserID:        tt.sub,
				Authenticated: true,
			}))

			if got := core.CanDelegate(ctx, stagedCaller(ctx), tt.agent); got != tt.want {
				t.Fatalf("CanDelegate(%q, %q) = %v, want %v", tt.sub, tt.agent, got, tt.want)
			}
		})
	}
}
