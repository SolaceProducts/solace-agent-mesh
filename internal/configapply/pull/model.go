// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package pull

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/reconcile"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/translate"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

func pullModels(ctx context.Context, c *reconcile.Client, opts Options, res *Result) ([]fileEntry, []string, error) {
	models, err := c.ListModels(ctx)
	if err != nil {
		if isFeatureDisabled(err) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipping models: %s", err))
			return nil, nil, nil
		}
		return nil, nil, err
	}

	var entries []fileEntry
	var names []string
	for _, m := range models {
		if opts.Name != "" && m.Alias != opts.Name {
			continue
		}
		if whyPullLeavesOut(m) != "" {
			continue
		}
		if ignored := platform.ModelHostReadPaths(m.AuthConfig, m.ModelParams); len(ignored) > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"model %q: left out %s, because Agent Mesh does not accept model settings that would read from the server; write each value as a ${VAR} or vault:// reference, which sam config resolves on your machine",
				m.Alias, strings.Join(ignored, ", ")))
			m.AuthConfig = platform.ModelSettingsWithoutHostReads(m.AuthConfig)
			m.ModelParams = platform.ModelSettingsWithoutHostReads(m.ModelParams)
		}
		spec, err := translate.ReverseModelV2(m, translate.ModelV2Hooks{})
		if err != nil {
			return nil, nil, err
		}
		if p, ok := spec["pricing"].(map[string]any); ok {
			spec["pricing"] = dropEmpty(p)
		}
		delete(spec, "authType")
		alias, _ := takeString(spec, "alias")
		if alias == "" {
			alias = m.Alias
		}
		safe := resourceFileName(alias)
		if safe == "" {
			res.drop("model %q: name is not a safe file name", alias)
			continue
		}
		description, _ := takeString(spec, "description")

		spec, warnings := substituteSecrets("model", alias, spec)
		res.SecretPlaceholders = append(res.SecretPlaceholders, warnings...)

		doc := resourceDoc{
			Kind:        "model",
			Name:        alias,
			Description: description,
			Spec:        dropEmpty(spec),
		}
		raw, err := emitYAML(doc)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, fileEntry{
			relPath: filepath.Join("models", safe+".yaml"),
			content: raw,
		})
		names = append(names, alias)
	}
	return entries, names, nil
}

func whyPullLeavesOut(m wire.ModelResponse) string {
	switch {
	case reconcile.IsPlaceholderModel(m):
		return "it is not configured"
	case reconcile.IsDelegatedModel(m):
		return "it is signed in from the desktop app"
	}
	return ""
}

type pulledModelRefs struct {
	namer            *reconcile.ModelRefNamer
	whyLeftOut       map[string]string
	usersOfLeftOut   map[string][]string
	referrersInPlain string
}

func modelRefNamer(ctx context.Context, c *reconcile.Client, referrers string, res *Result) (*pulledModelRefs, error) {
	models, err := c.ListModelsToNameRefs(ctx, referrers)
	if errors.Is(err, reconcile.ErrModelsNotListable) {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s keep their model references as stored, which may be platform IDs: %s", referrers, err))
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	refs := &pulledModelRefs{
		namer:            reconcile.NewModelRefNamer(models),
		whyLeftOut:       map[string]string{},
		usersOfLeftOut:   map[string][]string{},
		referrersInPlain: referrers,
	}
	for _, m := range models {
		if why := whyPullLeavesOut(m); why != "" && m.Alias != "" {
			refs.whyLeftOut[m.Alias] = why
		}
	}
	return refs, nil
}

func (r *pulledModelRefs) Name(ref string) string {
	if r == nil {
		return ref
	}
	return r.namer.Name(ref)
}

func (r *pulledModelRefs) NameAll(refs []string) []string {
	if r == nil {
		return refs
	}
	return r.namer.NameAll(refs)
}

func (r *pulledModelRefs) noteUse(kind, name, namedRef string, res *Result) {
	if r == nil {
		return
	}
	if r.namer.IsUnknownID(namedRef) {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%s %q keeps the model ID %s, which names no model on this platform, so it will not apply elsewhere", kind, name, namedRef))
		return
	}
	if _, leftOut := r.whyLeftOut[namedRef]; leftOut && !slices.Contains(r.usersOfLeftOut[namedRef], name) {
		r.usersOfLeftOut[namedRef] = append(r.usersOfLeftOut[namedRef], name)
	}
}

func (r *pulledModelRefs) warnOfModelsLeftOut(res *Result) {
	if r == nil {
		return
	}
	for _, alias := range slices.Sorted(maps.Keys(r.usersOfLeftOut)) {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"the model %q is left out of the repo because %s, and these %s use it: %s; set the model up on each installation this repo is applied to",
			alias, r.whyLeftOut[alias], r.referrersInPlain, strings.Join(r.usersOfLeftOut[alias], ", ")))
	}
}
