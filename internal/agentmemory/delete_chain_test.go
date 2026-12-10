// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type recordingSkipStore struct {
	agentmemory.Store
	failFor string

	mu    sync.Mutex
	calls [][2]string
}

func (r *recordingSkipStore) SkipSessionThrough(ctx context.Context, sessionID, userID string, through time.Time) (bool, error) {
	r.mu.Lock()
	r.calls = append(r.calls, [2]string{sessionID, userID})
	r.mu.Unlock()
	if sessionID == r.failFor {
		return false, errors.New("database is locked")
	}
	return r.Store.SkipSessionThrough(ctx, sessionID, userID, through)
}

func TestStoreDeleteReportsEveryVersionOfTheChainOnceWhateverTheOrder(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		first, _, err := sessionHandle(t, svc, "a1").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		second, err := sessionHandle(t, svc, "a2").Supersede(ctx, first.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 4")
		if err != nil {
			t.Fatalf("Supersede 1: %v", err)
		}
		third, err := sessionHandle(t, svc, "a3").Supersede(ctx, second.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 5")
		if err != nil {
			t.Fatalf("Supersede 2: %v", err)
		}

		removed, err := store.Delete(ctx, agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}, third.ID)

		if err != nil {
			t.Fatalf("Delete: %v", err)
		}
		type version struct{ id, session, author string }
		var got []version
		for _, e := range removed {
			got = append(got, version{e.ID, e.SourceSessionID, e.AuthorID})
		}
		want := []version{{first.ID, "a1", "alice"}, {second.ID, "a2", "alice"}, {third.ID, "a3", "alice"}}
		cmpVersion := func(a, b version) int { return strings.Compare(a.id, b.id) }
		slices.SortFunc(got, cmpVersion)
		slices.SortFunc(want, cmpVersion)
		if !slices.Equal(got, want) {
			t.Errorf("Delete returned %+v, want every version once with its source session and author: %+v", got, want)
		}
	})
}

func TestTheAgentForgettingTheHeadOfAChainSkipsTheSessionOfEveryVersion(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		sc := seedSkipScenario(t, store)
		touchSessionOf(t, store, "z", "alice", sc.start)
		inZ := sessionHandle(t, sc.svc, "z")
		second, err := inZ.Supersede(ctx, sc.note.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 4")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}

		if _, err = inZ.Forget(ctx, second.ID); err != nil {
			t.Fatalf("Forget: %v", err)
		}

		for _, session := range []string{"x", "z"} {
			if got := watermarkOf(t, store, session, "alice").DistilledThrough; !got.Equal(sc.deletedAt) {
				t.Errorf("watermark of session %s = %v, want %v: both versions came from it", session, got, sc.deletedAt)
			}
		}
	})
}

func TestDeletingTheHeadOfAProjectChainSkipsTheSessionOfEveryVersion(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		start := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
		deletedAt := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Millisecond)
		inProject := func(session string) *agentmemory.Handle {
			return svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: session, TaskID: "t-" + session, ProjectID: "acme"})
		}
		first, _, err := inProject("x").AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo: %v", err)
		}
		second, err := inProject("z").Supersede(ctx, first.ID, agentmemory.KindFact, "Acme budget is frozen to Q3")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}
		touchSessionOf(t, store, "x", "alice", start)
		touchSessionOf(t, store, "z", "alice", start)
		svc.SetClock(func() time.Time { return deletedAt })

		if err = svc.DeleteProjectEntry(ctx, "olga", "acme", second.ID); err != nil {
			t.Fatalf("DeleteProjectEntry: %v", err)
		}

		for _, session := range []string{"x", "z"} {
			if got := watermarkOf(t, store, session, "alice").DistilledThrough; !got.Equal(deletedAt) {
				t.Errorf("watermark of session %s = %v, want %v", session, got, deletedAt)
			}
		}
	})
}

func TestEditingWithAStaleVersionMovesNoWatermark(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		sc := seedSkipScenario(t, store)

		_, err := sc.svc.EditByPerson(t.Context(), "alice", agentmemory.Config{}, sc.note.ID, sc.note.Version+7, agentmemory.KindFact, "Globex pilot uses the red rack")

		if !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Fatalf("EditByPerson with a stale version = %v, want ErrOptimisticLock", err)
		}
		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(sc.start) {
			t.Errorf("watermark after a refused edit = %v, want it untouched at %v", got, sc.start)
		}
	})
}

func TestASkipThatFailsForOneSessionStillSkipsTheOthersAndSkipsEachSessionOnce(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		recorder := &recordingSkipStore{Store: store, failFor: "x"}
		svc := agentmemory.NewService(recorder, slog.New(slog.DiscardHandler))
		start := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
		deletedAt := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Millisecond)
		first, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		second, err := sessionHandle(t, svc, "z").Supersede(ctx, first.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 4")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}
		third, err := sessionHandle(t, svc, "z").Supersede(ctx, second.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 5")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}
		touchSessionOf(t, store, "x", "alice", start)
		touchSessionOf(t, store, "z", "alice", start)
		svc.SetClock(func() time.Time { return deletedAt })
		note, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson of a note with no source session: %v", err)
		}
		if len(recorder.calls) != 0 {
			t.Fatalf("skip calls for a note with no source session = %v, want none", recorder.calls)
		}

		if err = svc.DeleteByPerson(ctx, "alice", third.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		slices.SortFunc(recorder.calls, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
		if want := [][2]string{{"x", "alice"}, {"z", "alice"}}; !slices.Equal(recorder.calls, want) {
			t.Errorf("skip calls = %v, want one per distinct session and author: %v", recorder.calls, want)
		}
		if got := watermarkOf(t, store, "z", "alice").DistilledThrough; !got.Equal(deletedAt) {
			t.Errorf("watermark of the session whose skip worked = %v, want %v", got, deletedAt)
		}
		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(start) {
			t.Errorf("watermark of the session whose skip failed = %v, want it untouched at %v", got, start)
		}
	})
}

func TestTheSkipLineNamesTheKindOfChangeAndIsLoggedOnlyWhenAWatermarkMoved(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		edited, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		forgotten, _, err := sessionHandle(t, svc, "y").Add(ctx, agentmemory.KindFact, "Acme renews in May")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		past := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
		touchSessionOf(t, store, "x", "alice", past)
		touchSessionOf(t, store, "y", "alice", past)

		if _, err = svc.EditByPerson(ctx, "alice", agentmemory.Config{}, edited.ID, edited.Version, agentmemory.KindFact, "Globex pilot uses the red rack"); err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		if _, err = sessionHandle(t, svc, "y").Forget(ctx, forgotten.ID); err != nil {
			t.Fatalf("Forget: %v", err)
		}
		withoutRow, _, err := sessionHandle(t, svc, "nowhere").Add(ctx, agentmemory.KindFact, "Prefers metric units")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if err = svc.DeleteByPerson(ctx, "alice", withoutRow.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		chainHead, _, err := sessionHandle(t, svc, "p").Add(ctx, agentmemory.KindFact, "Acme renews in May")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		chainTail, err := sessionHandle(t, svc, "q").Supersede(ctx, chainHead.ID, agentmemory.KindFact, "Acme renews in June")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}
		touchSessionOf(t, store, "p", "alice", past)
		touchSessionOf(t, store, "q", "alice", past)
		if err = svc.DeleteByPerson(ctx, "alice", chainTail.ID); err != nil {
			t.Fatalf("DeleteByPerson of a chain: %v", err)
		}

		seen := map[string]string{}
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			rec := map[string]any{}
			if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "agent memory session skipped" {
				seen[rec["sessionID"].(string)] = rec["change"].(string) + ":" + rec["entryID"].(string)
			}
		}
		want := map[string]string{"x": "edit:" + edited.ID, "y": "forget:" + forgotten.ID, "p": "delete:" + chainTail.ID, "q": "delete:" + chainTail.ID}
		if !maps.Equal(seen, want) {
			t.Errorf("skip lines = %v, want %v and none for the session with no watermark row", seen, want)
		}
	})
}

func TestADeleteWhoseRowsCannotBeReadBackSaysTheRowsMayBeGone(t *testing.T) {
	t.Parallel()
	db, err := dbutil.Open(testTemplate.Clone(t), slog.Default())
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if db.Dialect() != "sqlite" {
		t.Skip("the unreadable row is made by writing text into an integer column, which only SQLite's type affinity allows; Postgres rejects the write")
	}
	store := agentmemory.NewSQLStore(db)
	ctx := t.Context()
	svc := newService(store)
	first, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	second, err := sessionHandle(t, svc, "z").Supersede(ctx, first.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 4")
	if err != nil {
		t.Fatalf("Supersede: %v", err)
	}
	corruptVersionOf(t, db, first.ID)

	err = svc.DeleteByPerson(ctx, "alice", second.ID)

	if err == nil || !strings.Contains(err.Error(), "delete agent memory") || !strings.Contains(err.Error(), "may already be gone") {
		t.Errorf("DeleteByPerson with an unreadable row = %v, want a wrapped error that says the rows may already be gone", err)
	}
}

func corruptVersionOf(t *testing.T, db *dbutil.DB, id string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE agent_memories SET version = 'abc' WHERE id = ?`, id); err != nil {
		t.Fatalf("corrupt the version of %s: %v", id, err)
	}
}

func TestAFailedSkipAfterAForgetIsLoggedWithTheHandlesFieldsAndAfterADeleteWithTheServices(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		svc := agentmemory.NewService(skipFailingStore{Store: store}, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		forgotten, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		deleted, _, err := sessionHandle(t, svc, "y").Add(ctx, agentmemory.KindFact, "Acme renews in May")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if _, err = sessionHandle(t, svc, "x").Forget(ctx, forgotten.ID); err != nil {
			t.Fatalf("Forget: %v", err)
		}
		if err = svc.DeleteByPerson(ctx, "alice", deleted.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		warns := map[string]map[string]any{}
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			rec := map[string]any{}
			if json.Unmarshal([]byte(line), &rec) == nil && rec["level"] == "WARN" {
				warns[rec["change"].(string)] = rec
			}
		}
		if warns["forget"] == nil || warns["forget"]["agentName"] != "a" {
			t.Errorf("forget warning = %v, want it logged through the handle's logger, which carries the agent name", warns["forget"])
		}
		if warns["delete"] == nil || warns["delete"]["agentName"] != nil {
			t.Errorf("delete warning = %v, want it logged through the service's logger", warns["delete"])
		}
	})
}
