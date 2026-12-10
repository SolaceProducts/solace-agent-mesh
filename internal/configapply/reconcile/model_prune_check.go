// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"errors"
	"fmt"
	"slices"

	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

var decisionModelAliasKeys = []string{"model_alias", "modelAlias"}

type modelReference struct {
	model    string
	kind     string
	resource string
}

func checkPrunedModelReferences(plan *PlanResult) error {
	conflicts := modelReferences(plan)
	errs := make([]error, 0, len(conflicts))
	for _, c := range conflicts {
		errs = append(errs, fmt.Errorf("model %q is deleted by this apply but %s %q still uses it; point it at another model or keep the model",
			c.model, c.kind, c.resource))
	}
	return errors.Join(errs...)
}

func prunedModelWarnings(plan *PlanResult) []string {
	conflicts := modelReferences(plan)
	warnings := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		warnings = append(warnings, fmt.Sprintf("model %q is not in the manifest, so apply --prune would delete it, but %s %q still uses it; apply --prune fails until you point it at another model or keep the model",
			c.model, c.kind, c.resource))
	}
	return warnings
}

func modelReferences(plan *PlanResult) []modelReference {
	deleted := deletedModelRefs(plan.Models)
	if len(deleted) == 0 {
		return nil
	}
	var conflicts []modelReference
	for _, ref := range desiredModelRefs(plan) {
		if alias, ok := deleted[ref.model]; ok {
			conflicts = append(conflicts, modelReference{model: alias, kind: ref.kind, resource: ref.resource})
		}
	}
	return conflicts
}

func deletedModelRefs(p *kindPlan) map[string]string {
	if p == nil || len(p.Deletes) == 0 {
		return nil
	}
	refs := make(map[string]string, 2*len(p.Deletes))
	for _, op := range p.Deletes {
		refs[op.Name] = op.Name
		if op.ID != "" {
			refs[op.ID] = op.Name
		}
	}
	return refs
}

func desiredModelRefs(plan *PlanResult) []modelReference {
	var refs []modelReference
	refs = append(refs, agentModelRefs(plan.Agents)...)
	refs = append(refs, toolsetModelRefs(plan.Toolsets)...)
	refs = append(refs, workflowModelRefs(plan.Workflows)...)
	refs = append(refs, evaluatorModelRefs(plan.Evaluators)...)
	return refs
}

func agentModelRefs(a *agentKindPlan) []modelReference {
	if a == nil {
		return nil
	}
	var refs []modelReference
	addAgent := func(name string, modelProvider []string, toolsets []apiv2.ToolsetConfig, skills []apiv2.SkillConfig) {
		if len(modelProvider) > 0 && modelProvider[0] != "" {
			refs = append(refs, modelReference{model: modelProvider[0], kind: "agent", resource: name})
		}
		for _, alias := range agentToolModelAliases(toolsets, skills) {
			refs = append(refs, modelReference{model: alias, kind: "agent", resource: name})
		}
	}
	for _, op := range a.Creates {
		addAgent(op.Name, op.Create.ModelProvider, op.Create.ToolsetConfigs, op.Create.SkillConfigs)
	}
	for _, op := range a.Updates {
		addAgent(op.Name, op.Update.ModelProvider, op.Update.ToolsetConfigs, op.Update.SkillConfigs)
	}
	for _, op := range a.Unchanged {
		if op.Actual != nil {
			addAgent(op.Name, op.Actual.ModelProvider, op.Actual.ToolsetConfigs, op.Actual.SkillConfigs)
		}
	}
	return refs
}

func toolsetModelRefs(ts *toolsetPlan) []modelReference {
	if ts == nil {
		return nil
	}
	var refs []modelReference
	for _, ops := range [][]toolsetOp{ts.Creates, ts.Updates, ts.Unchanged} {
		for _, op := range ops {
			if op.Desired == nil {
				continue
			}
			for _, alias := range toolsetConfigModelAliases(op.Desired.config) {
				refs = append(refs, modelReference{model: alias, kind: "toolset", resource: op.Name})
			}
		}
	}
	return refs
}

func workflowModelRefs(w *workflowKindPlan) []modelReference {
	if w == nil {
		return nil
	}
	var refs []modelReference
	for _, ops := range [][]workflowOp{w.Creates, w.Updates, w.Unchanged} {
		for _, op := range ops {
			for _, alias := range workflowDecisionModelAliases(op.desiredAppConfig()) {
				refs = append(refs, modelReference{model: alias, kind: "workflow", resource: op.Name})
			}
		}
	}
	return refs
}

func evaluatorModelRefs(e *evaluatorKindPlan) []modelReference {
	if e == nil {
		return nil
	}
	var refs []modelReference
	for _, ops := range [][]evaluatorOp{e.Creates, e.Updates, e.Unchanged} {
		for _, op := range ops {
			if model := ptrString(op.Create.Model); model != "" {
				refs = append(refs, modelReference{model: model, kind: "evaluator", resource: op.Name})
			}
		}
	}
	return refs
}

func workflowDecisionModelAliases(appConfig map[string]any) []string {
	candidates := []any{appConfig["decision"]}
	if body, ok := appConfig["workflow"].(map[string]any); ok {
		candidates = append(candidates, body["decision"])
	}
	var aliases []string
	for _, c := range candidates {
		block, ok := c.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range decisionModelAliasKeys {
			if alias, _ := block[key].(string); alias != "" {
				aliases = append(aliases, alias)
			}
		}
	}
	return aliases
}

func toolsetConfigModelAliases(config map[string]any) []string {
	aliases := []string{}
	aliases = appendToolModelAlias(aliases, config)
	for _, v := range config {
		if toolVals, ok := v.(map[string]any); ok {
			aliases = appendToolModelAlias(aliases, toolVals)
		}
	}
	return uniqueSorted(aliases)
}

func agentToolModelAliases(toolsets []apiv2.ToolsetConfig, skills []apiv2.SkillConfig) []string {
	aliases := []string{}
	for _, b := range toolsets {
		for _, v := range b.ConfigValues {
			if toolVals, ok := v.(map[string]any); ok {
				aliases = appendToolModelAlias(aliases, toolVals)
			}
		}
	}
	for _, b := range skills {
		for _, toolVals := range b.ConfigValues {
			aliases = appendToolModelAlias(aliases, toolVals)
		}
	}
	return uniqueSorted(aliases)
}

func appendToolModelAlias(aliases []string, toolVals map[string]any) []string {
	if alias, _ := entplatform.ToolModelAliasOf(toolVals); alias != "" {
		return append(aliases, alias)
	}
	return aliases
}

func uniqueSorted(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}
