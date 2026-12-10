// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestPurgingAProjectAuditsEachAuthorWhoseNotesWentAndNothingWhenNoneWent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		for _, note := range []struct{ author, text string }{
			{"alice", "Acme budget is frozen to Q2"}, {"alice", "Acme renews in May"}, {"bob", "Acme prefers invoices by email"},
		} {
			h := newHandleIn(t, svc, note.author, "acme")
			if _, _, err := h.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, note.text); err != nil {
				t.Fatalf("AddTo as %s: %v", note.author, err)
			}
		}
		if _, err := svc.PurgeProject(ctx, "alice", "acme"); err != nil {
			t.Fatalf("PurgeProject: %v", err)
		}
		for _, author := range []string{"alice", "bob"} {
			trail, err := svc.AuditTrail(ctx, author, 10)
			if err != nil {
				t.Fatalf("AuditTrail(%s): %v", author, err)
			}
			deletes := 0
			for _, ev := range trail {
				if ev.Action == agentmemory.AuditDelete && ev.Scope.Kind == agentmemory.ScopeProject && ev.ActorID == "alice" && ev.ActorType == agentmemory.ActorHuman {
					deletes++
				}
			}
			if deletes != 1 {
				t.Errorf("%s's trail has %d project-purge events by alice, want one: %+v", author, deletes, trail)
			}
		}

		if n, err := svc.PurgeProject(ctx, "carol", "acme"); err != nil || n != 0 {
			t.Fatalf("second PurgeProject = %d, %v; want nothing left", n, err)
		}
		if trail, err := svc.AuditTrail(ctx, "carol", 10); err != nil || len(trail) != 0 {
			t.Errorf("a purge that deleted nothing left %d audit events for the caller, want none: %+v", len(trail), trail)
		}
	})
}

func TestPurgingAProjectDropsItsWatermarksSoNothingIsDistilledBackIntoIt(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		seen := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		touch := func(session, project string) {
			t.Helper()
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: session, AgentName: "a", UserID: "alice",
				SessionUserID: "alice", ProjectID: project, DistilledThrough: seen.Add(-time.Hour), LastSeenAt: seen}); err != nil {
				t.Fatalf("TouchSession(%s): %v", session, err)
			}
		}
		touch("in-acme", "acme")
		touch("in-globex", "globex")
		touch("plain", "")

		if _, err := svc.PurgeProject(ctx, "alice", "acme"); err != nil {
			t.Fatalf("PurgeProject: %v", err)
		}
		due, err := store.DueSessions(ctx, []string{"a"}, time.Now(), time.Now(), 10)
		if err != nil {
			t.Fatalf("DueSessions after the purge: %v", err)
		}
		got := map[string]bool{}
		for _, w := range due {
			got[w.SessionID] = true
		}
		if got["in-acme"] || !got["in-globex"] || !got["plain"] || len(got) != 2 {
			t.Errorf("sessions still due after the purge = %v; want the other project's and the plain one, not the purged project's", got)
		}
	})
}
