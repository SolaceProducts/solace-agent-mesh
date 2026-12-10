// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package rbac

import (
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

var scopeCategoryFeatures = map[string]string{
	"analytics":     features.KeyObservabilityAgent,
	"event_catalog": features.KeyEventCatalog,
	"notify":        features.KeyNotifyService,
	"memory":        features.KeyAgentMemory,
	"volume":        features.KeyVolumes,
	"live_agent":    features.KeyLiveAgents,
}

func ScopeFeatureEnabled(scope string, enabled func(key string) bool) bool {
	category, _, _ := strings.Cut(scope, ":")
	key, owned := scopeCategoryFeatures[category]
	return !owned || enabled(key)
}
