// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"fmt"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type managedBudget struct {
	BudgetID string
	Manager  string
	UserRef  string
}

type budgetManagers func(ctx context.Context, budgetIDs, userRefs []string) ([]managedBudget, error)

func managedBudgets(db *store.DB) budgetManagers {
	if len(withheldBudgetManagers) == 0 {
		return nil
	}
	return func(ctx context.Context, budgetIDs, userRefs []string) ([]managedBudget, error) {
		var managed []managedBudget
		for _, lookup := range withheldBudgetManagers {
			found, err := lookup(ctx, db, budgetIDs, userRefs)
			if err != nil {
				return nil, err
			}
			managed = append(managed, found...)
		}
		return managed, nil
	}
}

func (m budgetManagers) of(ctx context.Context, budgetIDs ...string) (map[string]string, error) {
	if m == nil || len(budgetIDs) == 0 {
		return nil, nil
	}
	found, err := m(ctx, budgetIDs, nil)
	if err != nil {
		return nil, fmt.Errorf("look up who manages budgets: %w", err)
	}
	managers := make(map[string]string, len(found))
	for _, managed := range found {
		managers[managed.BudgetID] = managed.Manager
	}
	return managers, nil
}

func (m budgetManagers) refuse(ctx context.Context, b *store.Budget) error {
	found, err := m.of(ctx, b.ID)
	if err != nil {
		return err
	}
	manager, ok := found[b.ID]
	if !ok {
		return nil
	}
	return newBudgetConflict(BudgetConflictManaged, &ConflictError{
		Message:    fmt.Sprintf("Budget %q is managed by %s. Change it there.", b.Name, manager),
		LogMessage: "budget is managed elsewhere",
	})
}

func (m budgetManagers) refuseLeaving(ctx context.Context, subjectType string, userRefs ...string) error {
	if m == nil || subjectType != store.BudgetSubjectUser {
		return nil
	}
	var refs []string
	for _, ref := range userRefs {
		if ref != "" {
			refs = append(refs, strings.ToLower(ref))
		}
	}
	if len(refs) == 0 {
		return nil
	}
	found, err := m(ctx, nil, refs)
	if err != nil {
		return fmt.Errorf("look up who manages budget assignments: %w", err)
	}
	for _, managed := range found {
		for _, ref := range refs {
			if strings.EqualFold(managed.UserRef, ref) {
				return newBudgetConflict(BudgetConflictManagedAssignment, &ConflictError{
					Message:    fmt.Sprintf("This user's budget assignment is managed by %s. Change it there.", managed.Manager),
					LogMessage: "budget assignment is managed elsewhere",
				})
			}
		}
	}
	return nil
}

func (m budgetManagers) annotate(ctx context.Context, budgets ...*BudgetResponse) error {
	ids := make([]string, len(budgets))
	for i, b := range budgets {
		ids[i] = b.ID
	}
	found, err := m.of(ctx, ids...)
	if err != nil {
		return err
	}
	for _, b := range budgets {
		if manager, ok := found[b.ID]; ok {
			b.ManagedBy = &manager
		}
	}
	return nil
}
