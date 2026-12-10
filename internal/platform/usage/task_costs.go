// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package usage

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const MaxTaskCostTraces = 100

type TaskCostReader interface {
	CostByTraceTask(ctx context.Context, traceIDs []string, onlyUser *store.LedgerUser) ([]store.TaskCost, error)
}

type TaskCostReach struct {
	EveryUser bool
	Caller    Caller
}

func (s *Service) TaskCosts(ctx context.Context, reach TaskCostReach, traceIDs []string) ([]store.TaskCost, error) {
	if s.Ledger == nil || len(traceIDs) == 0 {
		return nil, nil
	}
	if reach.EveryUser {
		return s.Ledger.CostByTraceTask(ctx, traceIDs, nil)
	}
	subject, ok, err := s.callerSubject(ctx, reach.Caller)
	if err != nil || !ok {
		return nil, err
	}
	return s.Ledger.CostByTraceTask(ctx, traceIDs, &store.LedgerUser{ID: subject.ID, Sub: subject.Name})
}
