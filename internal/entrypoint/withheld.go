// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
)

var withheldStops []func(*GatewayExecutor) error

func (e *GatewayExecutor) stopWithheld() []error {
	errs := make([]error, 0, len(withheldStops))
	for _, stop := range withheldStops {
		errs = append(errs, stop(e))
	}
	return errs
}

func (e *GatewayExecutor) WithheldState(key any, newState func() any) any {
	if state, ok := e.withheld.Load(key); ok {
		return state
	}
	state, _ := e.withheld.LoadOrStore(key, newState())
	return state
}

func (g *GatewayCore) WithheldState(key any, newState func() any) any {
	if state, ok := g.withheld.Load(key); ok {
		return state
	}
	state, _ := g.withheld.LoadOrStore(key, newState())
	return state
}

var (
	withheldAgentDenials    []func(ctx context.Context, g *GatewayCore, caller *auth.Subject, agentName string) string
	withheldAgentListPasses []func(ctx context.Context, g *GatewayCore, caller *auth.Subject, agentNames []string)
)

func (g *GatewayCore) withheldAgentDenial(ctx context.Context, caller *auth.Subject, agentName string) string {
	for _, deny := range withheldAgentDenials {
		if reason := deny(ctx, g, caller, agentName); reason != "" {
			return reason
		}
	}
	return ""
}

func (g *GatewayCore) MayUseAgentBeyondInvokeScope(ctx context.Context, caller *auth.Subject, agentName string) bool {
	return g.withheldAgentDenial(ctx, caller, agentName) == ""
}

func (g *GatewayCore) PrepareAgentAccessChecks(ctx context.Context, caller *auth.Subject, agentNames []string) {
	for _, pass := range withheldAgentListPasses {
		pass(ctx, g, caller, agentNames)
	}
}

func CardNames(cards []a2a.AgentCard) []string {
	names := make([]string, len(cards))
	for i := range cards {
		names[i] = cards[i].Name
	}
	return names
}
