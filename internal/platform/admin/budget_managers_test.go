// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func managedBy(manager string, managedIDs ...string) budgetManagers {
	return keptBy(manager, "", managedIDs...)
}

func keptBy(manager, userRef string, managedIDs ...string) budgetManagers {
	return func(_ context.Context, budgetIDs, userRefs []string) ([]managedBudget, error) {
		var found []managedBudget
		for _, id := range managedIDs {
			if slices.Contains(budgetIDs, id) || (userRef != "" && slices.Contains(userRefs, userRef)) {
				found = append(found, managedBudget{BudgetID: id, Manager: manager, UserRef: userRef})
			}
		}
		return found, nil
	}
}

func wantManagedConflict(t *testing.T, err error) {
	t.Helper()
	wantManagedReason(t, err, BudgetConflictManaged)
}

func wantManagedAssignmentConflict(t *testing.T, err error) {
	t.Helper()
	wantManagedReason(t, err, BudgetConflictManagedAssignment)
}

func wantManagedReason(t *testing.T, err error, want BudgetConflictReason) {
	t.Helper()
	if reason, ok := BudgetConflictReasonOf(err); !ok || reason != want {
		t.Fatalf("err = %v, want the %s conflict", err, want)
	}
	if conflict, ok := errors.AsType[*ConflictError](err); !ok || !strings.Contains(conflict.Message, "managed by Order Watch") {
		t.Errorf("err = %v, want a message naming what manages the budget", err)
	}
}

func TestBudgetService_AManagedBudgetIsNamedAndChangesOnlyWhereItIsManaged(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := newBudgetSvc(t)
	ctx := t.Context()
	managed, err := svc.Create(ctx, CreateBudgetRequest{Name: "Managed", SubjectType: store.BudgetSubjectUser, Amount: new("10"), AmountSet: true}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := svc.Create(ctx, CreateBudgetRequest{Name: "Plain", SubjectType: store.BudgetSubjectUser, Amount: new("20"), AmountSet: true}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	svc.managers = managedBy("Order Watch", managed.ID)

	got, err := svc.Get(ctx, managed.ID)
	if err != nil || got.ManagedBy == nil || *got.ManagedBy != "Order Watch" {
		t.Fatalf("Get(managed) = %+v, %v; want managedBy Order Watch", got, err)
	}
	list, err := svc.List(ctx, BudgetListQuery{PageNumber: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range list.Data {
		if (b.ID == managed.ID) != (b.ManagedBy != nil) {
			t.Errorf("listed %q with managedBy %v; only %q is managed", b.Name, b.ManagedBy, managed.Name)
		}
	}

	_, err = svc.Update(ctx, managed.ID, UpdateBudgetRequest{Amount: new("50"), AmountSet: true}, "admin")
	wantManagedConflict(t, err)
	wantManagedConflict(t, svc.Delete(ctx, managed.ID, "admin"))
	_, err = svc.SetDefault(ctx, managed.ID, "admin")
	wantManagedConflict(t, err)
	if after, err := svc.Get(ctx, managed.ID); err != nil || *after.Amount != *managed.Amount || after.IsDefault {
		t.Fatalf("managed budget after the refused writes = %+v, %v; want it unchanged", after, err)
	}

	if _, err := svc.Update(ctx, plain.ID, UpdateBudgetRequest{Amount: new("30"), AmountSet: true}, "admin"); err != nil {
		t.Fatalf("Update(plain): %v", err)
	}
}

func TestBudgetService_AManagerLookupThatFailsFailsTheRequest(t *testing.T) {
	t.Parallel()
	svc, _, _, _ := newBudgetSvc(t)
	ctx := t.Context()
	b, err := svc.Create(ctx, CreateBudgetRequest{Name: "Managed", SubjectType: store.BudgetSubjectUser, Amount: new("10"), AmountSet: true}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	offline := errors.New("lookup offline")
	svc.managers = func(context.Context, []string, []string) ([]managedBudget, error) { return nil, offline }

	if _, err := svc.Get(ctx, b.ID); !errors.Is(err, offline) {
		t.Errorf("Get = %v, want the lookup failure", err)
	}
	if _, err := svc.List(ctx, BudgetListQuery{PageNumber: 1, PageSize: 10}); !errors.Is(err, offline) {
		t.Errorf("List = %v, want the lookup failure", err)
	}
	if err := svc.Delete(ctx, b.ID, "admin"); !errors.Is(err, offline) {
		t.Errorf("Delete = %v, want the lookup failure", err)
	}
}

func TestBudgetAssignmentService_NobodyIsAssignedToAManagedBudgetButItsUsersCanLeave(t *testing.T) {
	t.Parallel()
	f := newAssignmentSvc(t)
	ctx := t.Context()
	managed := f.userBudget(t, "Managed")
	plain := f.userBudget(t, "Plain")
	alice := f.user(t, "alice", "jit", new("Alice"), new("alice@example.com"))
	bob := f.user(t, "bob", "jit", new("Bob"), new("bob@example.com"))
	carol := f.user(t, "carol", "jit", new("Carol"), new("carol@example.com"))
	onManaged := f.mustAssign(t, carol, managed.ID)
	onPlain := f.mustAssign(t, bob, plain.ID)
	f.svc.managers = managedBy("Order Watch", managed.ID)

	_, err := f.svc.Create(ctx, CreateBudgetAssignmentRequest{SubjectType: store.BudgetSubjectUser, SubjectID: alice, BudgetID: managed.ID}, "admin")
	wantManagedConflict(t, err)
	_, err = f.svc.Update(ctx, onPlain.ID, UpdateBudgetAssignmentRequest{BudgetID: managed.ID}, "admin")
	wantManagedConflict(t, err)
	_, err = f.svc.UpdateAssignments(ctx, managed.ID, UpdateBudgetAssignmentsRequest{SubjectType: store.BudgetSubjectUser, Add: []string{alice}}, "admin")
	wantManagedConflict(t, err)

	if _, err := f.svc.Update(ctx, onManaged.ID, UpdateBudgetAssignmentRequest{BudgetID: managed.ID}, "admin"); err != nil {
		t.Fatalf("re-saving carol on the budget she already has: %v", err)
	}
	if _, err := f.svc.UpdateAssignments(ctx, managed.ID, UpdateBudgetAssignmentsRequest{SubjectType: store.BudgetSubjectUser, Remove: []string{carol}}, "admin"); err != nil {
		t.Fatalf("removing carol from the managed budget: %v", err)
	}
	if _, err := f.svc.Create(ctx, CreateBudgetAssignmentRequest{SubjectType: store.BudgetSubjectUser, SubjectID: alice, BudgetID: plain.ID}, "admin"); err != nil {
		t.Fatalf("assigning alice to a plain budget: %v", err)
	}
	if n := f.assignmentCount(t); n != 2 {
		t.Errorf("assignments = %d, want bob and alice on the plain budget", n)
	}
}

func TestBudgetAssignmentService_APendingAssignmentNeverAsksAboutAnEmptyUser(t *testing.T) {
	t.Parallel()
	f := newAssignmentSvc(t)
	ctx := t.Context()
	first := f.userBudget(t, "First")
	second := f.userBudget(t, "Second")
	pending, err := f.svc.Create(ctx, CreateBudgetAssignmentRequest{SubjectType: store.BudgetSubjectUser,
		Identity: &BudgetAssignmentIdentity{Type: "email", Value: "dana@example.com"}, BudgetID: first.ID}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	f.svc.managers = func(_ context.Context, _, userRefs []string) ([]managedBudget, error) {
		asked = append(asked, userRefs...)
		return nil, nil
	}

	if _, err := f.svc.Update(ctx, pending.ID, UpdateBudgetAssignmentRequest{BudgetID: second.ID}, "admin"); err != nil {
		t.Fatalf("moving the pending assignment: %v", err)
	}
	if err := f.svc.Delete(ctx, pending.ID, "admin"); err != nil {
		t.Fatalf("deleting the pending assignment: %v", err)
	}
	if slices.Contains(asked, "") {
		t.Errorf("the manager lookup was asked about users %q; an empty user id fails on Postgres", asked)
	}
}

func TestBudgetAssignmentService_TheUserAManagedBudgetKeepsCannotLeaveIt(t *testing.T) {
	t.Parallel()
	f := newAssignmentSvc(t)
	ctx := t.Context()
	managed := f.userBudget(t, "Managed")
	plain := f.userBudget(t, "Plain")
	alice := f.user(t, "alice", "jit", new("Alice"), new("alice@example.com"))
	bob := f.user(t, "bob", "jit", new("Bob"), new("bob@example.com"))
	kept := f.mustAssign(t, alice, managed.ID)
	other := f.mustAssign(t, bob, managed.ID)
	f.svc.managers = keptBy("Order Watch", alice, managed.ID)

	wantManagedAssignmentConflict(t, f.svc.Delete(ctx, kept.ID, "admin"))
	_, err := f.svc.Update(ctx, kept.ID, UpdateBudgetAssignmentRequest{BudgetID: plain.ID}, "admin")
	wantManagedAssignmentConflict(t, err)
	_, err = f.svc.UpdateAssignments(ctx, managed.ID, UpdateBudgetAssignmentsRequest{SubjectType: store.BudgetSubjectUser, Remove: []string{alice}}, "admin")
	wantManagedAssignmentConflict(t, err)
	_, err = f.svc.UpdateAssignments(ctx, plain.ID, UpdateBudgetAssignmentsRequest{SubjectType: store.BudgetSubjectUser, Add: []string{alice}}, "admin")
	wantManagedAssignmentConflict(t, err)
	_, err = f.svc.Create(ctx, CreateBudgetAssignmentRequest{SubjectType: store.BudgetSubjectUser, SubjectID: alice, BudgetID: plain.ID}, "admin")
	wantManagedAssignmentConflict(t, err)
	if got, err := f.svc.Get(ctx, kept.ID, false); err != nil || got.Budget.ID != managed.ID {
		t.Fatalf("alice's assignment after the refused changes = %+v, %v; want it still on the managed budget", got, err)
	}

	if err := f.svc.Delete(ctx, other.ID, "admin"); err != nil {
		t.Fatalf("bob leaving the managed budget: %v", err)
	}
	if n := f.assignmentCount(t); n != 1 {
		t.Errorf("assignments = %d, want only alice's", n)
	}
}

func TestBudgetAssignmentService_AFailedManagerLookupKeepsTheUserWhereTheyAre(t *testing.T) {
	t.Parallel()
	f := newAssignmentSvc(t)
	ctx := t.Context()
	current := f.userBudget(t, "Current")
	other := f.userBudget(t, "Other")
	alice := f.user(t, "alice", "jit", new("Alice"), new("alice@example.com"))
	bob := f.user(t, "bob", "jit", new("Bob"), new("bob@example.com"))
	kept := f.mustAssign(t, alice, current.ID)
	offline := errors.New("live agents table unreachable")
	f.svc.managers = func(_ context.Context, budgetIDs, userRefs []string) ([]managedBudget, error) {
		if len(userRefs) > 0 {
			return nil, offline
		}
		return nil, nil
	}

	wantOffline := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, offline) {
			t.Errorf("%s = %v, want the failed lookup returned", what, err)
		}
	}
	wantOffline("delete", f.svc.Delete(ctx, kept.ID, "admin"))
	_, err := f.svc.Update(ctx, kept.ID, UpdateBudgetAssignmentRequest{BudgetID: other.ID}, "admin")
	wantOffline("move", err)
	_, err = f.svc.UpdateAssignments(ctx, current.ID, UpdateBudgetAssignmentsRequest{SubjectType: store.BudgetSubjectUser, Remove: []string{alice}}, "admin")
	wantOffline("remove", err)
	_, err = f.svc.Create(ctx, CreateBudgetAssignmentRequest{SubjectType: store.BudgetSubjectUser, SubjectID: bob, BudgetID: other.ID}, "admin")
	wantOffline("create", err)

	if got, err := f.svc.Get(ctx, kept.ID, false); err != nil || got.Budget.ID != current.ID {
		t.Errorf("alice's assignment after the failed lookups = %+v, %v; want it unchanged", got, err)
	}
	if n := f.assignmentCount(t); n != 1 {
		t.Errorf("assignments = %d, want only alice's", n)
	}
}
