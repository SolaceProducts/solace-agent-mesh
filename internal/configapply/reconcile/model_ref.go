// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/resolve"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
)

type ModelRefNamer struct {
	idByAlias     map[string]string
	aliasByID     map[string]string
	modelNameByID map[string]string
}

func NewModelRefNamer(models []wire.ModelResponse) *ModelRefNamer {
	n := &ModelRefNamer{
		idByAlias:     make(map[string]string, len(models)),
		aliasByID:     make(map[string]string, len(models)),
		modelNameByID: make(map[string]string, len(models)),
	}
	for _, m := range models {
		if m.Alias == "" {
			continue
		}
		n.idByAlias[m.Alias] = m.ID
		n.aliasByID[m.ID] = m.Alias
		n.modelNameByID[m.ID] = ptrString(m.ModelName)
	}
	return n
}

func (n *ModelRefNamer) Name(ref string) string {
	if n == nil {
		return ref
	}
	if _, isAlias := n.idByAlias[ref]; isAlias {
		return ref
	}
	id, err := uuid.Parse(ref)
	if err != nil {
		return ref
	}
	if alias, known := n.aliasByID[id.String()]; known {
		return alias
	}
	return ref
}

func (n *ModelRefNamer) ID(ref string) (id string, known bool) {
	if n == nil {
		return "", false
	}
	if id, isAlias := n.idByAlias[ref]; isAlias {
		return id, true
	}
	parsed, err := uuid.Parse(ref)
	if err != nil {
		return "", false
	}
	_, known = n.aliasByID[parsed.String()]
	return parsed.String(), known
}

func (n *ModelRefNamer) Describe(id string) (alias, modelName string, known bool) {
	if n == nil {
		return "", "", false
	}
	alias, known = n.aliasByID[id]
	return alias, n.modelNameByID[id], known
}

func (n *ModelRefNamer) NameAll(refs []string) []string {
	if n == nil || refs == nil {
		return refs
	}
	named := make([]string, len(refs))
	for i, ref := range refs {
		named[i] = n.Name(ref)
	}
	return named
}

func (n *ModelRefNamer) IDRef(ref string) (alias string, isID, known bool) {
	if n == nil {
		return "", false, false
	}
	if _, isAlias := n.idByAlias[ref]; isAlias {
		return "", false, false
	}
	id, err := uuid.Parse(ref)
	if err != nil {
		return "", false, false
	}
	alias, known = n.aliasByID[id.String()]
	return alias, true, known
}

func (n *ModelRefNamer) IsUnknownID(ref string) bool {
	_, isID, known := n.IDRef(ref)
	return isID && !known
}

var ErrModelsNotListable = errors.New("models cannot be listed")

func (c *Client) ListModelsToNameRefs(ctx context.Context, referrers string) ([]wire.ModelResponse, error) {
	models, err := c.ListModels(ctx)
	switch {
	case err == nil:
		return models, nil
	case IsForbidden(err):
		return nil, fmt.Errorf("%w (%w)", ErrModelsNotListable, err)
	}
	return nil, fmt.Errorf("list models to name the model references of %s: %w", referrers, err)
}

func modelRefNamerForPlan(ctx context.Context, c *Client, referrers string, out *PlanResult) (*ModelRefNamer, error) {
	models, err := c.ListModelsToNameRefs(ctx, referrers)
	if errors.Is(err, ErrModelsNotListable) {
		out.Warnings = append(out.Warnings, fmt.Sprintf(
			"%s that the platform stores with a model ID may plan as changed against a repo that names the model: %s", referrers, err))
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return NewModelRefNamer(models), nil
}

func unknownModelIDWarning(kind, name, source, ref string) string {
	return fmt.Sprintf("%s %q (%s) refers to the model ID %s, which names no model on this platform; a model ID belongs to the installation it came from, so name the model by its alias", kind, name, source, ref)
}

func repoModelRefs(kind string, spec map[string]any) []string {
	var refs []string
	add := func(v any) {
		if ref, ok := v.(string); ok && ref != "" {
			refs = append(refs, ref)
		}
	}
	switch kind {
	case "agent":
		switch providers := spec["modelProvider"].(type) {
		case []any:
			for _, p := range providers {
				add(p)
			}
		case []string:
			refs = append(refs, providers...)
		default:
			add(providers)
		}
	case "evaluator":
		add(spec["model"])
	case "experiment":
		models, _ := spec["models"].([]any)
		for _, m := range models {
			if entry, ok := m.(map[string]any); ok {
				add(entry["modelConfigId"])
			}
		}
	}
	return refs
}

func repoModelIDWarnings(kind string, desired []resolve.ResolvedResource, idRef func(ref string) (alias string, isID, known bool)) []string {
	var warnings []string
	for _, d := range desired {
		for _, ref := range repoModelRefs(kind, d.Spec) {
			alias, isID, known := idRef(ref)
			switch {
			case !isID:
			case known:
				warnings = append(warnings, fmt.Sprintf(
					"%s %q (%s) refers to the model %q by its ID %s; a model ID belongs to the installation it came from, so name the model by its alias to let the repo apply elsewhere",
					kind, d.Name, d.SourceFile, alias, ref))
			default:
				warnings = append(warnings, unknownModelIDWarning(kind, d.Name, d.SourceFile, ref))
			}
		}
	}
	return warnings
}
