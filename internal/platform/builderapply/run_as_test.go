// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package builderapply

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type runAsApplyOutcome struct {
	Status          string
	Message         string
	HTTPStatus      int
	ConnectorStatus string
}

func gatewayComponentRunningAs(name, targetAgent, runAs string) BuildComponentInput {
	c := gatewayComponent(name, targetAgent)
	c.Content = strings.Replace(c.Content, "          subscriptions:", "          run_as: "+runAs+"\n          subscriptions:", 1)
	return c
}

func TestApply_EntrypointRunAsNeedsTheCallersScopes(t *testing.T) {
	t.Parallel()
	managementScopes := []string{rbac.ScopeConnectorRead, rbac.ScopeConnectorCreate, rbac.ScopeSkillRead, rbac.ScopeEntrypointRead, rbac.ScopeEntrypointCreate, rbac.ScopeEntrypointUpdate}
	defaultRefusal := `You cannot run this entrypoint as the built-in service account "default", which an entrypoint runs as when no service account is set. That service account holds scopes you do not hold (agent:*:invoke, workflow:*:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, set it with sam config apply.`
	evalRefusal := `You cannot set this entrypoint to run as the service account "eval": it holds scopes you do not hold (tool:*:*). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`
	cases := []struct {
		name    string
		seeded  bool
		gateway BuildComponentInput
		scopes  []string
		dryRun  bool
		want    runAsApplyOutcome
	}{
		{
			name:    "an entrypoint running as the default account is refused without its scopes before anything is written",
			gateway: gatewayComponent("order_events", "Fulfilment"),
			scopes:  managementScopes,
			want:    runAsApplyOutcome{Status: statusFailed, Message: defaultRefusal, HTTPStatus: http.StatusForbidden, ConnectorStatus: statusSkipped},
		},
		{
			name:    "a preview shows the refusal of an entrypoint running as the default account",
			gateway: gatewayComponent("order_events", "Fulfilment"),
			scopes:  managementScopes,
			dryRun:  true,
			want:    runAsApplyOutcome{Status: statusFailed, Message: defaultRefusal, HTTPStatus: http.StatusForbidden, ConnectorStatus: statusPlanned},
		},
		{
			name:    "an entrypoint running as the default account is saved with its scopes",
			gateway: gatewayComponent("order_events", "Fulfilment"),
			scopes:  append(slices.Clone(managementScopes), rbac.ScopeAgentInvokeAny, rbac.ScopeWorkflowInvokeAny),
			want:    runAsApplyOutcome{Status: statusSucceeded, ConnectorStatus: statusSucceeded},
		},
		{
			name:    "an update naming an account the caller lacks is refused before anything is written",
			seeded:  true,
			gateway: gatewayComponentRunningAs("order_events", "Fulfilment", "eval"),
			scopes:  append(slices.Clone(managementScopes), rbac.ScopeAgentInvokeAny, rbac.ScopeWorkflowInvokeAny),
			want:    runAsApplyOutcome{Status: statusFailed, Message: evalRefusal, HTTPStatus: http.StatusForbidden, ConnectorStatus: statusSkipped},
		},
		{
			name:    "an update that keeps the entrypoint's account is saved without that account's scopes",
			seeded:  true,
			gateway: gatewayComponent("order_events", "Shipping"),
			scopes:  managementScopes,
			want:    runAsApplyOutcome{Status: statusSucceeded, ConnectorStatus: statusSucceeded},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := newTestService(t)
			if tc.seeded {
				seed, err := svc.Apply(t.Context(), ApplyBuildRequest{
					Components: []BuildComponentInput{gatewayComponent("order_events", "Fulfilment")},
				}, testActor)
				if err != nil {
					t.Fatalf("seed Apply: %v", err)
				}
				if op := opFor(t, seed, kindGateway, "order_events"); op.Status != statusSucceeded {
					t.Fatalf("seed Apply(order_events) = %+v, want it saved", op)
				}
			}

			resp, err := svc.Apply(t.Context(), ApplyBuildRequest{
				DryRun:     tc.dryRun,
				Components: []BuildComponentInput{connectorComponent("orders_db"), tc.gateway},
			}, identityWith(tc.scopes...))
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			op := opFor(t, resp, kindGateway, "order_events")
			got := runAsApplyOutcome{Status: op.Status, ConnectorStatus: opFor(t, resp, kindConnector, "orders_db").Status}
			if op.Error != nil {
				got.Message, got.HTTPStatus = op.Error.Message, op.Error.HTTPStatus
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Apply(order_events) as %v mismatch (-want +got):\n%s", tc.scopes, diff)
			}
		})
	}
}
