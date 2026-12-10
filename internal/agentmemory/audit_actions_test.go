// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type auditRow struct {
	action    agentmemory.AuditAction
	actorType agentmemory.ActorType
	actorID   string
	scope     agentmemory.ScopeKind
	entry     bool
}

func TestEveryKindOfChangeLeavesOneAuditEventWithItsActorAndScope(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		limits := agentmemory.Config{}
		agentH := svc.ForUser(ctx, "alice", "a", limits, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
		acmeH := svc.ForUser(ctx, "alice", "a", limits, agentmemory.Source{SessionID: "s1", TaskID: "t1", ProjectID: "acme"})

		note, _, err := agentH.Add(ctx, agentmemory.KindPreference, "Prefers tables")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if _, _, patchErr := agentH.Patch(ctx, note.ID, "tables", "charts"); patchErr != nil {
			t.Fatalf("Patch: %v", patchErr)
		}
		if _, supersedeErr := agentH.Supersede(ctx, note.ID, agentmemory.KindPreference, "Prefers short answers"); supersedeErr != nil {
			t.Fatalf("Supersede: %v", supersedeErr)
		}
		mine, err := svc.AddByPerson(ctx, "alice", limits, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		edited, err := svc.EditByPerson(ctx, "alice", limits, mine.ID, mine.Version, "", "Works in Porto")
		if err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		if deleteErr := svc.DeleteByPerson(ctx, "alice", edited.ID); deleteErr != nil {
			t.Fatalf("DeleteByPerson: %v", deleteErr)
		}
		inProject, _, err := acmeH.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo(project): %v", err)
		}
		if err = svc.DeleteProjectEntry(ctx, "olga", "acme", inProject.ID); err != nil {
			t.Fatalf("DeleteProjectEntry: %v", err)
		}
		var proposals []agentmemory.Entry
		for _, text := range []string{"Usage data lives in the usage table", "Refunds go through the billing desk", "Invoices are due in 30 days"} {
			p, _, addErr := agentH.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, text)
			if addErr != nil {
				t.Fatalf("AddTo(agent): %v", addErr)
			}
			proposals = append(proposals, p)
		}
		approved, err := svc.ReviewKnowledge(ctx, "rita", limits, "a", proposals[0].ID, proposals[0].Version, true)
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		if _, err = svc.ReviewKnowledge(ctx, "rita", limits, "a", approved.ID, approved.Version, false); err != nil {
			t.Fatalf("revoke: %v", err)
		}
		if _, err = svc.ReviewKnowledge(ctx, "rita", limits, "a", proposals[1].ID, proposals[1].Version, false); err != nil {
			t.Fatalf("reject: %v", err)
		}
		if err = svc.SetEnabled(ctx, "alice", false); err != nil {
			t.Fatalf("SetEnabled(false): %v", err)
		}
		if err = svc.SetEnabled(ctx, "alice", true); err != nil {
			t.Fatalf("SetEnabled(true): %v", err)
		}
		if _, err = svc.Erase(ctx, "alice"); err != nil {
			t.Fatalf("Erase: %v", err)
		}
		trail, err := svc.AuditTrail(ctx, "alice", 100)
		if err != nil {
			t.Fatalf("AuditTrail: %v", err)
		}

		want := []auditRow{
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeUser, true},
			{agentmemory.AuditPatch, agentmemory.ActorAgent, "a", agentmemory.ScopeUser, true},
			{agentmemory.AuditSupersede, agentmemory.ActorAgent, "a", agentmemory.ScopeUser, true},
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeUser, true},
			{agentmemory.AuditAdd, agentmemory.ActorHuman, "alice", agentmemory.ScopeUser, true},
			{agentmemory.AuditSupersede, agentmemory.ActorHuman, "alice", agentmemory.ScopeUser, true},
			{agentmemory.AuditAdd, agentmemory.ActorHuman, "alice", agentmemory.ScopeUser, true},
			{agentmemory.AuditDelete, agentmemory.ActorHuman, "alice", agentmemory.ScopeUser, true},
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeProject, true},
			{agentmemory.AuditDelete, agentmemory.ActorHuman, "olga", agentmemory.ScopeProject, true},
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeAgent, true},
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeAgent, true},
			{agentmemory.AuditAdd, agentmemory.ActorAgent, "a", agentmemory.ScopeAgent, true},
			{agentmemory.AuditApprove, agentmemory.ActorHuman, "rita", agentmemory.ScopeAgent, true},
			{agentmemory.AuditRevoke, agentmemory.ActorHuman, "rita", agentmemory.ScopeAgent, true},
			{agentmemory.AuditReject, agentmemory.ActorHuman, "rita", agentmemory.ScopeAgent, true},
			{agentmemory.AuditDisable, agentmemory.ActorHuman, "alice", "", false},
			{agentmemory.AuditEnable, agentmemory.ActorHuman, "alice", "", false},
			{agentmemory.AuditErase, agentmemory.ActorHuman, "alice", "", false},
		}
		if len(trail) != len(want) {
			t.Fatalf("alice's trail has %d events, want %d: %+v", len(trail), len(want), trail)
		}
		for i, row := range want {
			got := trail[len(trail)-1-i]
			if got.Action != row.action || got.ActorType != row.actorType || got.ActorID != row.actorID ||
				got.Scope.Kind != row.scope || (got.EntryID != "") != row.entry {
				t.Errorf("event %d = %s by %s %q in scope %q with entry %v; want %s by %s %q in scope %q with entry %v", i,
					got.Action, got.ActorType, got.ActorID, got.Scope.Kind, got.EntryID != "",
					row.action, row.actorType, row.actorID, row.scope, row.entry)
			}
		}
	})
}

func TestTheAuditWireStringsAreFixed(t *testing.T) {
	t.Parallel()
	for want, got := range map[string]string{
		"add": string(agentmemory.AuditAdd), "patch": string(agentmemory.AuditPatch), "supersede": string(agentmemory.AuditSupersede),
		"delete": string(agentmemory.AuditDelete), "approve": string(agentmemory.AuditApprove), "reject": string(agentmemory.AuditReject),
		"revoke": string(agentmemory.AuditRevoke), "erase": string(agentmemory.AuditErase), "disable": string(agentmemory.AuditDisable),
		"enable": string(agentmemory.AuditEnable), "agent": string(agentmemory.ActorAgent), "human": string(agentmemory.ActorHuman),
	} {
		if got != want {
			t.Errorf("the stored string for %q is %q", want, got)
		}
	}
}
