// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"slices"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type callerRefusal struct {
	message string
	reason  string
}

type approvalGate func(a *Agent, toolName string, tCtx *tool.Context, args map[string]any, cfg HILToolConfig, gated bool) (HILToolConfig, bool)

var (
	withheldCallerGates           []func(a *Agent, identity *auth.Identity) *callerRefusal
	withheldPeerRefusals          []func(card a2a.AgentCard) bool
	withheldApprovalGates         []approvalGate
	withheldApprovalWaitReporters []func(a *Agent, identity *auth.Identity) bool
	extraAppConfigKeys            []string
)

func ExtraAppConfigKeys() []string { return slices.Clone(extraAppConfigKeys) }

func (a *Agent) approvalGateFor(toolName string, tCtx *tool.Context, args map[string]any) (HILToolConfig, bool) {
	cfg, gated := a.cfg.HILToolConfigs[toolName]
	gated = gated && tool.ShouldGateCall(a.tools.GetTool(toolName), cfg, args)
	for _, gate := range withheldApprovalGates {
		cfg, gated = gate(a, toolName, tCtx, args, cfg, gated)
	}
	return cfg, gated
}

func (a *Agent) reportsApprovalWaits(identity *auth.Identity) bool {
	for _, reports := range withheldApprovalWaitReporters {
		if reports(a, identity) {
			return true
		}
	}
	return false
}

func (a *Agent) withheldCallerRefusal(identity *auth.Identity) *callerRefusal {
	for _, gate := range withheldCallerGates {
		if refusal := gate(a, identity); refusal != nil {
			return refusal
		}
	}
	return nil
}

func refusedAsPeer(card a2a.AgentCard) bool {
	for _, refuses := range withheldPeerRefusals {
		if refuses(card) {
			return true
		}
	}
	return false
}
