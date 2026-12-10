// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

var withheldServices []func(core *platpkg.PlatformCore, db *store.DB, deps *RouteDeps, logger *slog.Logger)

type withheldWiringDeps struct {
	core       *platpkg.PlatformCore
	db         *store.DB
	deps       *RouteDeps
	rbac       *RBACService
	agents     *AgentService
	ai         *AIAssistantService
	connectors *store.ConnectorRepo
	logger     *slog.Logger
}

var withheldWiring []func(withheldWiringDeps)

type agentGuard func(ctx context.Context, db *store.DB, agentID string) error

var (
	withheldAgentUpdateGuards []agentGuard
	withheldAgentDeleteGuards []agentGuard
)

func runAgentGuards(ctx context.Context, guards []agentGuard, db *store.DB, agentID string) error {
	for _, guard := range guards {
		if err := guard(ctx, db, agentID); err != nil {
			return err
		}
	}
	return nil
}

var withheldDeployOptions []func(ctx context.Context, db *store.DB, agentID string, opts *DeployOptions) error

type extraAppConfigLookup func(ctx context.Context, db *store.DB, agentIDs []string) (map[string]map[string]any, error)

var withheldExtraAppConfigs []extraAppConfigLookup

func extraAppConfigsFor(ctx context.Context, db *store.DB, agentIDs []string) (map[string]map[string]any, error) {
	if len(withheldExtraAppConfigs) == 0 || len(agentIDs) == 0 {
		return nil, nil
	}
	merged := map[string]map[string]any{}
	for _, lookup := range withheldExtraAppConfigs {
		found, err := lookup(ctx, db, agentIDs)
		if err != nil {
			return nil, err
		}
		for agentID, extra := range found {
			if merged[agentID] == nil {
				merged[agentID] = map[string]any{}
			}
			maps.Copy(merged[agentID], extra)
		}
	}
	return merged, nil
}

func foldExtraAppConfigIntoHash(hash string, extra map[string]any) string {
	present := map[string]any{}
	for key, value := range extra {
		if value != nil {
			present[key] = value
		}
	}
	if len(present) == 0 {
		return hash
	}
	encoded, _ := json.Marshal(present)
	sum := sha256.Sum256(append([]byte(hash+"\n"), encoded...))
	return hex.EncodeToString(sum[:])
}

var withheldReplayedPayloadAdjusters []func(ctx context.Context, db *store.DB, agentID string, payloads []ControlPayload) error

func (d *RouteDeps) SetWithheld(key, value any) {
	if d.withheld == nil {
		d.withheld = map[any]any{}
	}
	d.withheld[key] = value
}

func (d *RouteDeps) Withheld(key any) any {
	return d.withheld[key]
}

type withheldManagementResource struct {
	endpoints []control.Endpoint
	handle    func(ctx context.Context, m *ManageablePlatform, method string, subPath []string, body json.RawMessage, identity *auth.Identity) (any, error)
}

var withheldManagementResources = map[string]withheldManagementResource{}

func withheldManagementEndpoints() []control.Endpoint {
	var endpoints []control.Endpoint
	for _, name := range slices.Sorted(maps.Keys(withheldManagementResources)) {
		endpoints = append(endpoints, withheldManagementResources[name].endpoints...)
	}
	return endpoints
}

var withheldRedeployRoutes []func(redeploy platpkg.OutboxPublisher) platpkg.OutboxRoute

var withheldOutboxRoutes []func(core *platpkg.PlatformCore, deps *RouteDeps) []platpkg.OutboxRoute

var withheldBudgetManagers []func(ctx context.Context, db *store.DB, budgetIDs, userRefs []string) ([]managedBudget, error)
