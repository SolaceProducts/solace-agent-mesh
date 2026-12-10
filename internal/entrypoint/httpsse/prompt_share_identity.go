// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

var promptLevelRank = map[string]int{accessLevelViewer: 1, accessLevelEditor: 2}

func sharedPromptGroupLevels(ctx context.Context, shareRepo *store.ResourceAccessShareRepo, userID string) (map[string]string, error) {
	merged := map[string]string{}
	for _, id := range projectShareIdentities(ctx, userID) {
		levels, err := shareRepo.GetUserAccessLevels(ctx, id, store.ResourceTypePromptGroup)
		if err != nil {
			return nil, err
		}
		for groupID, level := range levels {
			if promptLevelRank[level] > promptLevelRank[merged[groupID]] {
				merged[groupID] = level
			}
		}
	}
	return merged, nil
}
