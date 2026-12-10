// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
)

func projectShareIdentities(ctx context.Context, userID string) []string {
	_, email := auth.UserIDFromContext(ctx)
	identities := make([]string, 0, 2)
	for _, id := range []string{userID, email} {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		duplicate := false
		for _, seen := range identities {
			duplicate = duplicate || strings.EqualFold(seen, id)
		}
		if !duplicate {
			identities = append(identities, id)
		}
	}
	return identities
}

func hasSharedProjectAccess(ctx context.Context, svc entrypoint.ProjectSharingService, projectID, userID string) (bool, error) {
	for _, id := range projectShareIdentities(ctx, userID) {
		ok, err := svc.HasViewAccess(ctx, projectID, id)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

func sharedProjectIDs(ctx context.Context, svc entrypoint.ProjectSharingService, userID string) ([]string, error) {
	seen := map[string]bool{}
	ids := make([]string, 0)
	for _, id := range projectShareIdentities(ctx, userID) {
		shared, err := svc.GetSharedProjectIDs(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, projectID := range shared {
			if !seen[projectID] {
				seen[projectID] = true
				ids = append(ids, projectID)
			}
		}
	}
	return ids, nil
}
