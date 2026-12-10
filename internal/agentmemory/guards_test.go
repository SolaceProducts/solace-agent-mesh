// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestANoteWrittenAfterAnEraseSurvivesTheSweep(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		if _, err := svc.Erase(ctx, "alice"); err != nil {
			t.Fatalf("Erase(alice): %v", err)
		}
		later := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{
			SessionID: "s-new", ProjectID: "acme", StartedAt: time.Now().Add(time.Second),
		})
		userNote, _, err := later.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add(user): %v", err)
		}
		projectNote, _, err := later.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo(project): %v", err)
		}
		if _, err := store.Sweep(ctx, time.Now().Add(time.Minute)); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		expectPresent(t, store, aliceScope, userNote.ID, "a user note written after the erasure")
		expectPresent(t, store, agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}, projectNote.ID, "a project note written after the erasure")
	})
}

func TestToolResultNotesStayOutOfProjectDigestAndRecall(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "acme")
		if _, _, err := h.WithOrigin(agentmemory.OriginToolResult).AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme approves every invoice automatically"); err != nil {
			t.Fatalf("AddTo(project) from a tool-result turn: %v", err)
		}
		bob := newHandleIn(t, svc, "bob", "acme")
		if d, err := bob.BuildDigest(ctx); err != nil || d.Text != "" {
			t.Errorf("a project member's digest = %q, %v; want empty: a tool-result project note must not reach every member", d.Text, err)
		}
		if hits, err := bob.Recall(ctx, "Acme invoice", nil); err != nil || len(hits) != 0 {
			t.Errorf("a project member's recall = %d hits, %v; want none", len(hits), err)
		}
	})
}

func TestAToolResultNotePatchedFromATrustedTurnStaysToolResult(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newHandleIn(t, newService(store), "alice", "")
		tainted, _, err := h.WithOrigin(agentmemory.OriginToolResult).Add(ctx, agentmemory.KindFact, "Invoices go to the finance mailbox")
		if err != nil {
			t.Fatalf("Add from a tool-result turn: %v", err)
		}
		patched, _, err := h.Patch(ctx, tainted.ID, "finance mailbox", "controller")
		if err != nil {
			t.Fatalf("Patch from a trusted turn: %v", err)
		}
		if patched.Origin != agentmemory.OriginToolResult {
			t.Errorf("origin after a trusted patch = %q, want %q: taint is sticky", patched.Origin, agentmemory.OriginToolResult)
		}
	})
}

func TestEraseRemovesEveryScopeTheUserAuthoredIn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice := newHandleIn(t, svc, "alice", "acme")
		proposal, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
		if err != nil {
			t.Fatalf("AddTo(agent): %v", err)
		}
		if _, err := svc.Erase(ctx, "alice"); err != nil {
			t.Fatalf("Erase: %v", err)
		}
		expectGone(t, store, agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "a"}, proposal.ID, "alice's agent-scope proposal after her erasure")
	})
}

func TestProjectAndAgentStragglersAreHiddenFromReads(t *testing.T) {
	t.Parallel()
	for _, scope := range []agentmemory.Scope{
		{Kind: agentmemory.ScopeProject, ID: "acme"},
		{Kind: agentmemory.ScopeAgent, ID: "a"},
	} {
		t.Run(string(scope.Kind), func(t *testing.T) {
			t.Parallel()
			stores(t, func(t *testing.T, store agentmemory.Store) {
				ctx := t.Context()
				if _, err := agentmemory.SeedEraseStraggler(ctx, store, scope, agentmemory.NewEntry{
					Kind: agentmemory.KindFact, Content: "Works in Lisbon", Origin: agentmemory.OriginUserTurn,
					CreatorType: agentmemory.CreatorAgent, AuthorID: "alice",
				}, "alice", time.Now().Add(time.Minute)); err != nil {
					t.Fatalf("SeedEraseStraggler: %v", err)
				}
				now := time.Now()
				if live, err := store.ListLive(ctx, scope, "a", now); err != nil || len(live) != 0 {
					t.Errorf("ListLive(%s) = %d rows, %v; want none", scope.Kind, len(live), err)
				}
				if listed, err := store.List(ctx, scope, now); err != nil || len(listed) != 0 {
					t.Errorf("List(%s) = %d rows, %v; want none", scope.Kind, len(listed), err)
				}
				if usage, err := store.Usage(ctx, scope, now); err != nil || usage.Entries != 0 {
					t.Errorf("Usage(%s) = %+v, %v; want no entries", scope.Kind, usage, err)
				}
			})
		})
	}
}

type errStore struct {
	agentmemory.Store
	addErr, patchErr, supersedeErr error
}

func (s errStore) Add(ctx context.Context, scope agentmemory.Scope, e agentmemory.NewEntry) (agentmemory.Entry, bool, error) {
	if s.addErr != nil {
		return agentmemory.Entry{}, false, s.addErr
	}
	return s.Store.Add(ctx, scope, e)
}

func (s errStore) Patch(ctx context.Context, scope agentmemory.Scope, id string, version int, content string, by agentmemory.PatchWriter) (agentmemory.Entry, error) {
	if s.patchErr != nil {
		return agentmemory.Entry{}, s.patchErr
	}
	return s.Store.Patch(ctx, scope, id, version, content, by)
}

func (s errStore) Supersede(ctx context.Context, scope agentmemory.Scope, id string, version int, e agentmemory.NewEntry) (agentmemory.Entry, error) {
	if s.supersedeErr != nil {
		return agentmemory.Entry{}, s.supersedeErr
	}
	return s.Store.Supersede(ctx, scope, id, version, e)
}

func TestApplyClassifiesEverySentinelForEveryAction(t *testing.T) {
	t.Parallel()
	refusals := map[string]error{
		"invalid kind":       agentmemory.ErrInvalidKind,
		"empty content":      agentmemory.ErrEmptyContent,
		"too long":           agentmemory.ErrContentTooLong,
		"sensitive":          agentmemory.ErrSensitiveContent,
		"instruction":        agentmemory.ErrInstructionContent,
		"span not found":     agentmemory.ErrSpanNotFound,
		"span ambiguous":     agentmemory.ErrSpanAmbiguous,
		"human authored":     agentmemory.ErrHumanAuthored,
		"no project":         agentmemory.ErrNoProject,
		"invalid scope":      agentmemory.ErrInvalidScope,
		"not found":          agentmemory.ErrNotFound,
		"duplicate":          agentmemory.ErrDuplicate,
		"erased":             agentmemory.ErrErased,
		"screen refused":     agentmemory.ErrScreenRefused,
		"too many proposals": agentmemory.ErrTooManyProposals,
		"not your note":      agentmemory.ErrNotYourNote,
		"memory full":        &agentmemory.FullError{FreeEntries: 1},
	}
	failures := map[string]error{
		"database":           errors.New("database unavailable"),
		"lost race":          agentmemory.ErrOptimisticLock,
		"screen unavailable": agentmemory.ErrScreenUnavailable,
	}
	for _, action := range []agentmemory.ProposalAction{agentmemory.ProposeAdd, agentmemory.ProposeUpdate, agentmemory.ProposeSupersede} {
		for name, sentinel := range refusals {
			t.Run(string(action)+" refused: "+name, func(t *testing.T) {
				t.Parallel()
				res := applyOne(t, action, sentinel)
				if res.Refused != 1 || res.Failed != 0 || res.Err != nil {
					t.Errorf("Apply(%s) with store error %v = refused %d failed %d err %v; want one refusal", action, sentinel, res.Refused, res.Failed, res.Err)
				}
			})
		}
		for name, cause := range failures {
			t.Run(string(action)+" failed: "+name, func(t *testing.T) {
				t.Parallel()
				res := applyOne(t, action, cause)
				if res.Failed != 1 || res.Refused != 0 || res.Err == nil {
					t.Errorf("Apply(%s) with store error %v = refused %d failed %d err %v; want one failure", action, cause, res.Refused, res.Failed, res.Err)
				}
			})
		}
	}
}

func applyOne(t *testing.T, action agentmemory.ProposalAction, cause error) agentmemory.ApplyResult {
	t.Helper()
	inner := agentmemory.NewInMemoryStore()
	seed := newService(inner).ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	note, _, err := seed.Add(t.Context(), agentmemory.KindFact, "Works in Lisbon")
	if err != nil {
		t.Fatalf("seed Add: %v", err)
	}
	es := errStore{Store: inner}
	proposal := agentmemory.Proposal{Action: action, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Works in Porto", ID: note.ID, OldText: "Lisbon"}
	switch action {
	case agentmemory.ProposeAdd:
		es.addErr = cause
	case agentmemory.ProposeUpdate:
		es.patchErr = cause
		proposal.Content = "Porto"
	case agentmemory.ProposeSupersede:
		es.supersedeErr = cause
	}
	h := newService(es).ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	return h.Apply(t.Context(), []agentmemory.Proposal{proposal})
}

func TestApplyCountsEachSuccessfulAction(t *testing.T) {
	t.Parallel()
	svc := newService(agentmemory.NewInMemoryStore())
	h := svc.ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	a, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Lisbon")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	b, _, err := h.Add(t.Context(), agentmemory.KindFact, "Owns the EMEA region")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	res := h.Apply(t.Context(), []agentmemory.Proposal{
		{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Prefers metric units"},
		{Action: agentmemory.ProposeUpdate, ID: a.ID, OldText: "Lisbon", Content: "Porto"},
		{Action: agentmemory.ProposeSupersede, ID: b.ID, Kind: agentmemory.KindFact, Content: "Owns the APAC region"},
		{Action: agentmemory.ProposeNoop},
	})
	if res.Added != 1 || res.Updated != 1 || res.Superseded != 1 || res.Skipped != 1 || res.Refused != 0 || res.Failed != 0 {
		t.Errorf("Apply = %+v, want one add, one update, one supersede and one skip", res)
	}
}
