// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"errors"
	"slices"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	entauth "github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type agentViewer struct {
	internal bool
	userID   string
	scopes   []string
}

func agentViewerOf(ctx context.Context) agentViewer {
	identity, ok := entauth.SubjectFromContext(ctx)
	if !ok || identity == nil {
		return agentViewer{internal: true}
	}
	return agentViewer{userID: identity.PlatformUserID(), scopes: identity.Scopes()}
}

func agentViewerOfIdentity(identity *auth.Identity) agentViewer {
	if identity == nil {
		return agentViewer{internal: true}
	}
	return agentViewer{userID: identity.PlatformUserID, scopes: identity.Scopes}
}

type agentVisibility interface {
	MayRead(ctx context.Context, db *store.DB, agentID string, viewer agentViewer) (bool, error)
	Hidden(ctx context.Context, db *store.DB, viewer agentViewer) ([]string, error)
	Owned(ctx context.Context, db *store.DB) ([]string, error)
	Viewer(viewer agentViewer) store.OwnAgentViewer
}

type everyAgentVisible struct{}

func (everyAgentVisible) MayRead(context.Context, *store.DB, string, agentViewer) (bool, error) {
	return true, nil
}

func (everyAgentVisible) Hidden(context.Context, *store.DB, agentViewer) ([]string, error) {
	return nil, nil
}

func (everyAgentVisible) Owned(context.Context, *store.DB) ([]string, error) { return nil, nil }

func (everyAgentVisible) Viewer(agentViewer) store.OwnAgentViewer {
	return store.OwnAgentViewer{SeesAll: true}
}

var withheldAgentVisibility agentVisibility = everyAgentVisible{}

type ownAgentFilter struct {
	hidden map[string]struct{}
}

func agentFilterFor(ctx context.Context, db *store.DB, viewer agentViewer) (ownAgentFilter, error) {
	if viewer.internal {
		return ownAgentFilter{}, nil
	}
	ids, err := withheldAgentVisibility.Hidden(ctx, db, viewer)
	if err != nil {
		return ownAgentFilter{}, err
	}
	hidden := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		hidden[id] = struct{}{}
	}
	return ownAgentFilter{hidden: hidden}, nil
}

func agentDisplayFilterFor(ctx context.Context, db *store.DB, viewer agentViewer) (ownAgentFilter, error) {
	if viewer.internal {
		return ownAgentFilter{}, nil
	}
	return agentFilterFor(ctx, db, agentViewer{})
}

func hiddenAgentCount[T any](f ownAgentFilter, items []T, idOf func(T) string) int {
	return len(items) - len(dropHiddenAgents(f, items, idOf))
}

func dropHiddenAgents[T any](f ownAgentFilter, items []T, idOf func(T) string) []T {
	if len(f.hidden) == 0 {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item T) bool {
		_, hidden := f.hidden[idOf(item)]
		return hidden
	})
}

func (s *AgentService) GetVisible(ctx context.Context, id string) (*AgentResponse, error) {
	return s.getVisibleAs(ctx, id, agentViewerOf(ctx))
}

func (s *AgentService) GetVisibleTo(ctx context.Context, id string, identity *auth.Identity) (*AgentResponse, error) {
	return s.getVisibleAs(ctx, id, agentViewerOfIdentity(identity))
}

func (s *AgentService) getVisibleAs(ctx context.Context, id string, viewer agentViewer) (*AgentResponse, error) {
	may, err := mayReadAgent(ctx, s.agentRepo.DB(), id, viewer)
	if err != nil {
		return nil, err
	}
	if !may {
		return nil, &NotFoundError{Resource: "agent", ID: id}
	}
	return s.GetByID(ctx, id)
}

func mayReadAgent(ctx context.Context, db *store.DB, agentID string, viewer agentViewer) (bool, error) {
	if viewer.internal {
		return true, nil
	}
	return withheldAgentVisibility.MayRead(ctx, db, agentID, viewer)
}

func (s *AgentDeploymentService) requireVisible(ctx context.Context, agentID, resource, id string) error {
	may, err := mayReadAgent(ctx, s.deploymentRepo.DB(), agentID, agentViewerOf(ctx))
	if err != nil {
		return err
	}
	if !may {
		return &NotFoundError{Resource: resource, ID: id}
	}
	return nil
}

func (s *AgentService) RequireVisible(ctx context.Context, agentID string) error {
	may, err := mayReadAgent(ctx, s.agentRepo.DB(), agentID, agentViewerOf(ctx))
	if err != nil {
		return err
	}
	if !may {
		return &NotFoundError{Resource: "agent", ID: agentID}
	}
	return nil
}

func (s *AgentService) RequireChangeable(ctx context.Context, agentID string) error {
	return refusalHiddenFromNonReaders(ctx, s.agentRepo.DB(), agentID, runAgentGuards(ctx, withheldAgentUpdateGuards, s.agentRepo.DB(), agentID))
}

func refusalHiddenFromNonReaders(ctx context.Context, db *store.DB, agentID string, refusal error) error {
	var forbidden *ForbiddenError
	var conflict *ConflictError
	if !errors.As(refusal, &forbidden) && !errors.As(refusal, &conflict) {
		return refusal
	}
	may, err := mayReadAgent(ctx, db, agentID, agentViewerOf(ctx))
	if err != nil {
		return err
	}
	if !may {
		return &NotFoundError{Resource: "agent", ID: agentID}
	}
	return refusal
}
