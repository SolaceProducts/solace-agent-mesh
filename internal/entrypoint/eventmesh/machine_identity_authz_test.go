// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eventmesh

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type composerScopeResolver struct{ c *rbac.Composer }

func (r composerScopeResolver) ResolveScopes(userID string, _ []string) []string {
	res, _ := r.c.Lookup(userID, "", nil)
	return res.Scopes
}

func TestProcessIncomingMessage_MachineIdentity_RealGrants(t *testing.T) {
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

	composer := rbac.NewComposer(rbac.YAMLState{Roles: roles, Users: users, DefaultRoles: []string{currentRole}}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := composer.Rebuild(context.Background()); err != nil {
		t.Fatalf("composer rebuild: %v", err)
	}
	if res, _ := composer.Lookup(rbac.SystemUserPrincipal("stale-bot"), "", nil); !slices.Contains(res.Scopes, "agent:*:delegate") {
		t.Fatalf("stale-bot scopes = %v, want agent:*:delegate", res.Scopes)
	}

	tests := []struct {
		name          string
		runAs         string
		wantPublished bool
		wantUserID    string
	}{
		{"no run_as runs as the default service account and is published", "", true, rbac.DefaultSystemUserSub},
		{"run_as a custom service account with the invoke scope is published", "current-bot", true, "system:current-bot"},
		{"run_as a custom service account holding only the pre-rename delegate scope is dropped", "stale-bot", false, ""},
		{"run_as the channel service account is dropped for a non-Orchestrator agent", "channel", false, ""},
		{"run_as a service account that was never created is dropped", "never-created", false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			adapter, brk, _ := setupAdapterForAuth(t, authAdapterOpts{handlerRunAs: tt.runAs})
			adapter.core.SetScopeResolver(composerScopeResolver{c: composer})

			queue, err := brk.CreateDirectSubscription()
			if err != nil {
				t.Fatalf("subscribe: %v", err)
			}
			if err := brk.Subscribe(queue, a2a.AgentRequestTopic("test", "TestAgent")); err != nil {
				t.Fatalf("subscribe topic: %v", err)
			}

			payload, _ := json.Marshal(map[string]any{"msg": "hello"})
			adapter.processIncomingMessage(t.Context(), adapter.cfg.EventHandlers[0], &broker.Message{
				Topic: "in/orders", Payload: payload, UserProperties: map[string]string{},
			})

			wait := 300 * time.Millisecond
			if tt.wantPublished {
				wait = 2 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			got, _ := brk.Receive(ctx, queue)
			if (got != nil) != tt.wantPublished {
				t.Fatalf("run_as %q published = %v, want %v", tt.runAs, got != nil, tt.wantPublished)
			}
			if got == nil {
				return
			}
			if props := a2a.DecodeUserProperties(got.UserProperties); props.UserID != tt.wantUserID {
				t.Errorf("task ran as %q, want %q", props.UserID, tt.wantUserID)
			}
		})
	}
}
