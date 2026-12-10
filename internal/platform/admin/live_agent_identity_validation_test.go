// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"errors"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/runas"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

func TestValidateGatewayValues_RefusesALiveAgentIdentity(t *testing.T) {
	t.Parallel()
	principal := rbac.LiveAgentPrincipal("0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e3f")
	for _, tt := range []struct {
		name        string
		gatewayType string
		values      map[string]any
		field       string
	}{
		{"slack run_as", "slack", map[string]any{"run_as": rbac.SystemUserName(principal)}, "run_as"},
		{"prefixed run_as", "webhook", map[string]any{"run_as": principal}, "run_as"},
		{"a route's run_as", "webhook", map[string]any{"routes": []any{map[string]any{"path": "/x", "run_as": rbac.SystemUserName(principal)}}}, "run_as"},
		{"a handler's run_as", "event_mesh", map[string]any{"event_handlers": []any{map[string]any{"name": "h", "run_as": "Live-Agent-lookalike"}}}, "run_as"},
		{"mcp default identity", "mcp", map[string]any{"default_user_identity": principal}, "default_user_identity"},
		{"stored webhook runAs", "webhook", map[string]any{"runAs": rbac.SystemUserName(principal)}, "run_as"},
		{"stored mcp runAs", "mcp", map[string]any{"runAs": rbac.SystemUserName(principal)}, "run_as"},
		{"stored mcp prefixed runAs", "mcp", map[string]any{"runAs": principal, "enableAuth": "true"}, "run_as"},
		{"stored event rule runAs", "event_mesh", map[string]any{"event_rules": []any{map[string]any{"name": "r", "runAs": principal}}}, "run_as"},
		{"stored typed event rule runAs", "event_mesh", map[string]any{"event_rules": []map[string]any{{"name": "r", "runAs": rbac.SystemUserName(principal)}}}, "run_as"},
		{"stored mcp default identity", "mcp", map[string]any{"defaultUserIdentity": principal}, "default_user_identity"},
		{"stored event rule default identity", "event_mesh", map[string]any{"event_rules": []any{map[string]any{"name": "r", "defaultUserIdentity": " " + principal}}}, "default_user_identity"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := validateGatewayValues(tt.gatewayType, tt.values)
			var ve *ValidationError
			if !errors.As(err, &ve) || len(ve.Details[tt.field]) == 0 {
				t.Fatalf("validateGatewayValues = %v, want a refusal under %s", err, tt.field)
			}
		})
	}
}

func TestRefuseLiveAgentIdentity_AcceptsOtherIdentities(t *testing.T) {
	t.Parallel()
	for name, values := range map[string]map[string]any{
		"service account":       {"runAs": "billing-bot", "run_as": "system:billing-bot"},
		"near miss":             {"runAs": "live-agents", "event_rules": []any{map[string]any{"runAs": "system:live-agentx"}}},
		"user default identity": {"defaultUserIdentity": "alice@example.com", "default_user_identity": "bob@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := refuseLiveAgentIdentity(values); err != nil {
				t.Fatalf("refuseLiveAgentIdentity(%v) = %v, want nil", values, err)
			}
		})
	}
}

func TestGatewayCreate_RefusesAnEventRuleRunningAsALiveAgent(t *testing.T) {
	db := testOpenDB(t)
	svc := newEventMeshGatewayServiceOn(t, db)
	req := eventMeshGatewayRequest("Acme mesh")
	values, _ := req.Values.(map[string]any)
	rules, _ := values["event_rules"].([]any)
	rule, _ := rules[0].(map[string]any)
	rule["runAs"] = rbac.SystemUserName(rbac.LiveAgentPrincipal("0190f5ec-6f7a-7b8c-ad0e-8a9b0c1d2e3f"))

	_, err := svc.Create(t.Context(), req, runas.PlatformCaller("alice@example.com"))

	var ve *ValidationError
	if !errors.As(err, &ve) || len(ve.Details["run_as"]) == 0 {
		t.Fatalf("Create = %v, want a refusal under run_as", err)
	}
}
