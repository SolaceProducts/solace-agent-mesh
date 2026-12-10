// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func newHandleIn(t *testing.T, svc *agentmemory.Service, user, project string) *agentmemory.Handle {
	t.Helper()
	h := svc.ForUser(t.Context(), user, "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s-" + user, ProjectID: project})
	if h == nil {
		t.Fatalf("ForUser(%s) = nil", user)
	}
	return h
}

func TestEraseTouchesOnlyTheErasedUser(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		aliceH, bobH := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		if _, _, err := aliceH.Add(ctx, agentmemory.KindFact, "Works in Lisbon"); err != nil {
			t.Fatalf("alice Add: %v", err)
		}
		if _, _, err := aliceH.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen"); err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}
		bobNote, _, err := bobH.Add(ctx, agentmemory.KindFact, "Works in Porto")
		if err != nil {
			t.Fatalf("bob Add: %v", err)
		}
		bobProject, _, err := bobH.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme renews in May")
		if err != nil {
			t.Fatalf("bob AddTo(project): %v", err)
		}
		for _, user := range []string{"alice", "bob"} {
			w := agentmemory.Watermark{SessionID: "s-" + user, AgentName: "a", UserID: user, SessionUserID: user, LastSeenAt: time.Now()}
			if stepErr := store.TouchSession(ctx, w); stepErr != nil {
				t.Fatalf("TouchSession(%s): %v", user, stepErr)
			}
		}

		n, err := svc.Erase(ctx, "alice")
		if err != nil || n != 2 {
			t.Fatalf("Erase(alice) = %d, %v; want her two notes", n, err)
		}

		expectPresent(t, store, bobScope, bobNote.ID, "bob's note")
		expectPresent(t, store, agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}, bobProject.ID, "bob's project note")
		if _, stepErr := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-alice", AgentName: "a", UserID: "alice"}); !errors.Is(stepErr, agentmemory.ErrNotFound) {
			t.Errorf("GetWatermark(alice's session) = %v, want ErrNotFound", stepErr)
		}
		if _, stepErr := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-bob", AgentName: "a", UserID: "bob"}); stepErr != nil {
			t.Errorf("GetWatermark(bob's session) = %v, want it kept", stepErr)
		}
		trail, err := svc.AuditTrail(ctx, "alice", 50)
		if err != nil {
			t.Fatalf("AuditTrail(alice): %v", err)
		}
		erasures := 0
		for _, ev := range trail {
			if ev.Action == agentmemory.AuditErase && ev.ActorID == "alice" {
				erasures++
			}
		}
		if erasures != 1 {
			t.Errorf("erase audit events for alice = %d, want 1", erasures)
		}
		bobSettings, err := store.Settings(ctx, "bob")
		if err != nil || !bobSettings.ErasedAt.IsZero() {
			t.Errorf("Settings(bob) after alice's erasure = %+v, %v; want no erasure", bobSettings, err)
		}
	})
}

func TestOptingOutDoesNotReachOtherUsers(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		if err := svc.SetEnabled(ctx, "alice", false); err != nil {
			t.Fatalf("SetEnabled(alice, false): %v", err)
		}
		aliceSettings, err := store.Settings(ctx, "alice")
		if err != nil || !aliceSettings.Disabled {
			t.Fatalf("Settings(alice) = %+v, %v; want disabled", aliceSettings, err)
		}
		bobSettings, err := store.Settings(ctx, "bob")
		if err != nil || bobSettings.Disabled {
			t.Fatalf("Settings(bob) = %+v, %v; want enabled", bobSettings, err)
		}
		if svc.ForUser(ctx, "bob", "a", agentmemory.Config{}, agentmemory.Source{}) == nil {
			t.Error("ForUser(bob) = nil after alice opted out, want a handle")
		}
		if svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{}) != nil {
			t.Error("ForUser(alice) returned a handle after she opted out")
		}
	})
}

func TestTurningMemoryBackOnSkipsWhatWasSaidWhileItWasOff(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		past := time.Now().Add(-time.Hour)
		for _, user := range []string{"alice", "bob"} {
			w := agentmemory.Watermark{SessionID: "s-" + user, AgentName: "a", UserID: user, SessionUserID: user, DistilledThrough: past, LastSeenAt: past}
			if err := store.TouchSession(ctx, w); err != nil {
				t.Fatalf("TouchSession(%s): %v", user, err)
			}
		}
		if err := svc.SetEnabled(ctx, "alice", true); err != nil {
			t.Fatalf("SetEnabled(alice, true) when memory was never off: %v", err)
		}
		if w, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-alice", AgentName: "a", UserID: "alice"}); err != nil || !w.DistilledThrough.Equal(past.UTC().Truncate(time.Microsecond)) && !w.DistilledThrough.Equal(past) {
			t.Errorf("alice's watermark after enabling memory that was never off = %+v, %v; want it unchanged at %v", w, err, past)
		}

		if err := svc.SetEnabled(ctx, "alice", false); err != nil {
			t.Fatalf("SetEnabled(alice, false): %v", err)
		}
		time.Sleep(2 * time.Millisecond)
		reEnabled := time.Now()
		if err := svc.SetEnabled(ctx, "alice", true); err != nil {
			t.Fatalf("SetEnabled(alice, true): %v", err)
		}
		alice, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-alice", AgentName: "a", UserID: "alice"})
		if err != nil || alice.DistilledThrough.Before(reEnabled.Add(-time.Second)) {
			t.Errorf("alice's watermark after turning memory back on = %v, %v; want it at the re-enable instant %v", alice.DistilledThrough, err, reEnabled)
		}
		bob, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-bob", AgentName: "a", UserID: "bob"})
		if err != nil || bob.DistilledThrough.After(past.Add(time.Second)) {
			t.Errorf("bob's watermark after alice turned memory back on = %v, %v; want it untouched at %v", bob.DistilledThrough, err, past)
		}
	})
}

type failingSettingsStore struct{ agentmemory.Store }

func (failingSettingsStore) Settings(context.Context, string) (agentmemory.UserSettings, error) {
	return agentmemory.UserSettings{}, errors.New("settings table unavailable")
}

func TestUnreadableSettingsKeepMemoryOffAndAreReported(t *testing.T) {
	t.Parallel()
	svc := newService(failingSettingsStore{agentmemory.NewInMemoryStore()})
	ctx := t.Context()
	if h := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{}); h != nil {
		t.Error("ForUser with unreadable settings returned a handle, want none")
	}
	h, err := svc.ForSession(ctx, agentmemory.Watermark{SessionID: "s1", AgentName: "a", UserID: "alice"}, agentmemory.Config{}, time.Now())
	if err == nil || h != nil {
		t.Errorf("ForSession with unreadable settings = %v, %v; want no handle and the error, so the caller does not treat it as an opt-out", h, err)
	}
}

func TestOptingOutStopsReadsInATaskAlreadyRunning(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "")
		if _, _, err := h.Add(ctx, agentmemory.KindPreference, "Prefers prices in euros"); err != nil {
			t.Fatalf("Add: %v", err)
		}
		if err := svc.SetEnabled(ctx, "alice", false); err != nil {
			t.Fatalf("SetEnabled(false): %v", err)
		}
		if hits, err := h.Search(ctx, "prices euros", "", 5); !errors.Is(err, agentmemory.ErrErased) || len(hits) != 0 {
			t.Errorf("Search after the opt-out = %d hits, %v; want none and ErrErased, so the tool can say memory is off instead of that nothing matched", len(hits), err)
		}
		if hits, err := h.Recall(ctx, "prices euros", nil); err != nil || len(hits) != 0 {
			t.Errorf("Recall after the opt-out = %d hits, %v; want none", len(hits), err)
		}
		if d, err := h.BuildDigest(ctx); err != nil || d.Text != "" {
			t.Errorf("BuildDigest after the opt-out = %q, %v; want empty", d.Text, err)
		}
	})
}

func TestRecallLeavesOutNotesLearnedFromToolResults(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newHandleIn(t, newService(store), "alice", "")
		if _, _, err := h.WithOrigin(agentmemory.OriginToolResult).Add(ctx, agentmemory.KindFact, "Invoices go to the finance mailbox"); err != nil {
			t.Fatalf("Add from a tool-result turn: %v", err)
		}
		if _, _, err := h.Add(ctx, agentmemory.KindFact, "Invoices are approved by the controller"); err != nil {
			t.Fatalf("Add: %v", err)
		}
		hits, err := h.Recall(ctx, "who handles invoices", nil)
		if err != nil || len(hits) != 1 || hits[0].Origin == agentmemory.OriginToolResult {
			t.Errorf("Recall(invoices) = %+v, %v; want only the note from the user's turn", hits, err)
		}
		if found, err := h.Search(ctx, "invoices", "", 5); err != nil || len(found) != 2 {
			t.Errorf("Search(invoices) = %d hits, %v; want both notes findable", len(found), err)
		}
	})
}

func TestAgentProposalsAreCappedPerAuthor(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", ""), newHandleIn(t, svc, "bob", "")
		var last agentmemory.Entry
		for i := range agentmemory.MaxPendingProposalsPerAuthor {
			e, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, fmt.Sprintf("Report %d lives in the billing table", i))
			if err != nil {
				t.Fatalf("AddTo(agent) proposal %d: %v", i, err)
			}
			last = e
		}
		if _, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "One proposal too many lives in the billing table"); !errors.Is(err, agentmemory.ErrTooManyProposals) {
			t.Errorf("proposal %d from alice = %v, want ErrTooManyProposals", agentmemory.MaxPendingProposalsPerAuthor+1, err)
		}
		if _, _, err := bob.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Bob's report lives in the billing table"); err != nil {
			t.Errorf("first proposal from bob = %v, want it accepted: the cap is per author", err)
		}
		if _, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "a", last.ID, last.Version, false); err != nil {
			t.Fatalf("ReviewKnowledge(reject): %v", err)
		}
		if _, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Another report lives in the billing table"); err != nil {
			t.Errorf("proposal after a reviewer decided one = %v, want it accepted: only pending proposals count", err)
		}
	})
}

func TestReviewQueueIsBounded(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		authors := agentmemory.ReviewQueueLimit/agentmemory.MaxPendingProposalsPerAuthor + 1
		for a := range authors {
			h := newHandleIn(t, svc, fmt.Sprintf("author%d", a), "")
			for i := range agentmemory.MaxPendingProposalsPerAuthor {
				if _, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, fmt.Sprintf("Report %d of author %d lives in the billing table", i, a)); err != nil {
					t.Fatalf("AddTo(agent) author %d proposal %d: %v", a, i, err)
				}
			}
		}
		queue, err := svc.PendingKnowledge(ctx)
		if err != nil || len(queue) != agentmemory.ReviewQueueLimit {
			t.Errorf("PendingKnowledge with %d proposals waiting = %d rows, %v; want %d", authors*agentmemory.MaxPendingProposalsPerAuthor, len(queue), err, agentmemory.ReviewQueueLimit)
		}
	})
}

func TestProjectNotesBelongToTheirAuthorsAndTheOwner(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		projectScope := agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}
		note, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}

		if _, _, patchErr := bob.Patch(ctx, note.ID, "frozen to Q2", "frozen to Q3 by Dana Whitfield"); !errors.Is(patchErr, agentmemory.ErrNotYourNote) {
			t.Errorf("bob Patch of alice's project note = %v, want ErrNotYourNote", patchErr)
		}
		expectPresent(t, store, projectScope, note.ID, "alice's note after bob's refused patch")
		mine, _, err := bob.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget moved to Q3 after the call with Dana Whitfield")
		if err != nil {
			t.Fatalf("bob AddTo(project): %v", err)
		}
		if _, _, patchErr := bob.Patch(ctx, mine.ID, "Q3", "Q4"); patchErr != nil {
			t.Errorf("bob Patch of his own project note: %v", patchErr)
		}

		again, _, err := bob.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme renews in May")
		if err != nil {
			t.Fatalf("bob AddTo(project): %v", err)
		}
		if _, err := alice.Forget(ctx, again.ID); !errors.Is(err, agentmemory.ErrNotYourNote) {
			t.Errorf("alice Forget of bob's project note = %v, want ErrNotYourNote", err)
		}
		if err := svc.DeleteProjectEntry(ctx, "alice", "acme", again.ID); err != nil {
			t.Errorf("the project owner's DeleteProjectEntry of bob's note: %v", err)
		}
		expectGone(t, store, projectScope, again.ID, "bob's note after the owner deleted it")
	})
}

func TestErasingAProjectMemberRemovesTheirWordsAndOnlyTheirs(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		if _, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2"); err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}
		if _, _, err := bob.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme moved to Q3 after the call with Dana Whitfield"); err != nil {
			t.Fatalf("bob AddTo(project): %v", err)
		}
		if _, err := svc.Erase(ctx, "bob"); err != nil {
			t.Fatalf("Erase(bob): %v", err)
		}
		if hits, err := alice.Search(ctx, "Dana Whitfield", "", 5); err != nil || len(hits) != 0 {
			t.Errorf("Search for bob's words after bob's erasure = %d hits, %v; want none", len(hits), err)
		}
		if hits, err := alice.Search(ctx, "budget frozen", "", 5); err != nil || len(hits) != 1 {
			t.Errorf("Search for alice's words after bob's erasure = %d hits, %v; want her note kept", len(hits), err)
		}
	})
}

func TestPeopleAreHeldToTheLimitsOfTheAgent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		tight := agentmemory.Config{MaxEntries: 1, MaxEntryChars: 20}
		first, err := svc.AddByPerson(ctx, "alice", tight, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson(first): %v", err)
		}
		var full *agentmemory.FullError
		if _, stepErr := svc.AddByPerson(ctx, "alice", tight, agentmemory.KindFact, "Works in Porto"); !errors.As(stepErr, &full) {
			t.Errorf("second AddByPerson with MaxEntries 1 = %v, want a FullError", stepErr)
		}
		if _, stepErr := svc.EditByPerson(ctx, "alice", tight, first.ID, first.Version, "", "Works in the Lisbon office on Tuesdays"); !errors.Is(stepErr, agentmemory.ErrContentTooLong) {
			t.Errorf("EditByPerson past MaxEntryChars 20 = %v, want ErrContentTooLong", stepErr)
		}
		view, err := svc.UserMemory(ctx, "alice", tight)
		if err != nil || view.Limits.MaxEntries != 1 || view.Limits.MaxEntryChars != 20 {
			t.Errorf("UserMemory limits = %+v, %v; want the agent's MaxEntries 1 and MaxEntryChars 20", view.Limits, err)
		}
		roomy, err := svc.UserMemory(ctx, "alice", agentmemory.Config{MaxEntries: 1000})
		if err != nil || roomy.Limits.MaxEntries != 1000 || roomy.Limits.MaxEntryChars != agentmemory.DefaultMaxEntryChars {
			t.Errorf("UserMemory with MaxEntries 1000 = %+v, %v; want 1000 and the default entry length", roomy.Limits, err)
		}
	})
}

func TestRenderedDigestDropsNotesThatAreGone(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "")
		kept, _, err := h.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add(kept): %v", err)
		}
		dropped, _, err := h.Add(ctx, agentmemory.KindFact, "Owns the EMEA region")
		if err != nil {
			t.Fatalf("Add(dropped): %v", err)
		}
		built, err := h.BuildDigest(ctx)
		if err != nil || len(built.EntryIDs) != 2 {
			t.Fatalf("BuildDigest = %+v, %v; want both notes", built, err)
		}
		later, _, err := h.Add(ctx, agentmemory.KindFact, "Prefers metric units")
		if err != nil {
			t.Fatalf("Add(later): %v", err)
		}
		if stepErr := svc.DeleteByPerson(ctx, "alice", dropped.ID); stepErr != nil {
			t.Fatalf("DeleteByPerson(%s): %v", dropped.ID, stepErr)
		}

		rendered, err := h.RenderDigest(ctx, built.EntryIDs, 3)
		if err != nil {
			t.Fatalf("RenderDigest: %v", err)
		}
		switch {
		case strings.Contains(rendered.Text, "EMEA"):
			t.Errorf("rendered digest still carries the deleted note:\n%s", rendered.Text)
		case !strings.Contains(rendered.Text, "Lisbon"):
			t.Errorf("rendered digest lost a note that is still there:\n%s", rendered.Text)
		case strings.Contains(rendered.Text, "metric"):
			t.Errorf("rendered digest picked up note %s saved after it was built:\n%s", later.ID, rendered.Text)
		case len(rendered.EntryIDs) != 1 || rendered.EntryIDs[0] != kept.ID || rendered.Omitted != 3:
			t.Errorf("rendered digest ids = %v omitted = %d; want [%s] and the 3 carried over", rendered.EntryIDs, rendered.Omitted, kept.ID)
		}
	})
}

type flakyAuditStore struct {
	agentmemory.Store
	failures int
	calls    int
}

func (s *flakyAuditStore) RecordAudit(ctx context.Context, ev agentmemory.AuditEvent) error {
	s.calls++
	if s.calls <= s.failures {
		return errors.New("audit table unavailable")
	}
	return s.Store.RecordAudit(ctx, ev)
}

func TestAuditEventsAreRetriedOnceAndFailuresAreLoggedAtError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		failures     int
		wantRecorded bool
		wantError    bool
	}{
		{"one failure is retried", 1, true, false},
		{"two failures are given up on", 2, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			store := &flakyAuditStore{Store: agentmemory.NewInMemoryStore(), failures: tc.failures}
			svc := agentmemory.NewService(store, logger)
			if err := svc.SetEnabled(t.Context(), "alice", false); err != nil {
				t.Fatalf("SetEnabled: %v", err)
			}
			trail, err := store.ListAudit(t.Context(), "alice", 10)
			if err != nil {
				t.Fatalf("ListAudit: %v", err)
			}
			if recorded := len(trail) == 1; recorded != tc.wantRecorded {
				t.Errorf("audit events recorded = %d after %d failures, want recorded = %v", len(trail), tc.failures, tc.wantRecorded)
			}
			if logged := strings.Contains(logs.String(), `"level":"ERROR"`); logged != tc.wantError {
				t.Errorf("error logged = %v after %d failures, want %v; logs: %s", logged, tc.failures, tc.wantError, logs.String())
			}
		})
	}
}
