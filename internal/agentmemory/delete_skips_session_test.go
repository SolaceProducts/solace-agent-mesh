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
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func watermarkOf(t *testing.T, store agentmemory.Store, session, user string) agentmemory.Watermark {
	t.Helper()
	w, err := store.GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: session, AgentName: "a", UserID: user})
	if err != nil {
		t.Fatalf("GetWatermark(%s, %s): %v", session, user, err)
	}
	return w
}

func touchSessionOf(t *testing.T, store agentmemory.Store, session, user string, through time.Time) {
	t.Helper()
	if err := store.TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: session, AgentName: "a", UserID: user, SessionUserID: user, DistilledThrough: through, LastSeenAt: through,
	}); err != nil {
		t.Fatalf("TouchSession(%s): %v", session, err)
	}
}

func sessionHandle(t *testing.T, svc *agentmemory.Service, session string) *agentmemory.Handle {
	t.Helper()
	return svc.ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: session, TaskID: "t-" + session})
}

type skipScenario struct {
	svc       *agentmemory.Service
	handle    *agentmemory.Handle
	note      agentmemory.Entry
	start     time.Time
	deletedAt time.Time
}

func seedSkipScenario(t *testing.T, store agentmemory.Store) skipScenario {
	t.Helper()
	ctx := t.Context()
	sc := skipScenario{
		svc:       newService(store),
		start:     time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond),
		deletedAt: time.Now().Add(30 * time.Minute).UTC().Truncate(time.Millisecond),
	}
	sc.handle = sessionHandle(t, sc.svc, "x")
	note, _, err := sc.handle.Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	sc.note = note
	touchSessionOf(t, store, "x", "alice", sc.start)
	touchSessionOf(t, store, "y", "alice", sc.start)
	touchSessionOf(t, store, "x", "bob", sc.start)
	sc.svc.SetClock(func() time.Time { return sc.deletedAt })
	return sc
}

func assertOnlyTheSourceSessionWasSkipped(t *testing.T, store agentmemory.Store, sc skipScenario) {
	t.Helper()
	if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(sc.deletedAt) {
		t.Errorf("watermark of the session the note came from = %v, want it moved to the time of the delete %v", got, sc.deletedAt)
	}
	if got := watermarkOf(t, store, "y", "alice").DistilledThrough; !got.Equal(sc.start) {
		t.Errorf("watermark of another session of the user = %v, want it untouched at %v", got, sc.start)
	}
	if got := watermarkOf(t, store, "x", "bob").DistilledThrough; !got.Equal(sc.start) {
		t.Errorf("watermark of the same session id for another user = %v, want it untouched at %v", got, sc.start)
	}
}

func TestDeletingANoteByAPersonSkipsTheRestOfTheSessionItWasSavedIn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		sc := seedSkipScenario(t, store)

		if err := sc.svc.DeleteByPerson(t.Context(), "alice", sc.note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		assertOnlyTheSourceSessionWasSkipped(t, store, sc)
	})
}

func TestTheAgentForgettingANoteSkipsTheRestOfTheSessionItWasSavedIn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		sc := seedSkipScenario(t, store)

		if _, err := sc.handle.Forget(t.Context(), sc.note.ID); err != nil {
			t.Fatalf("Forget: %v", err)
		}

		assertOnlyTheSourceSessionWasSkipped(t, store, sc)
	})
}

func TestDeletingANoteNeverMovesAWatermarkBackwards(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := sessionHandle(t, svc, "x")
		note, _, err := h.Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		ahead := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
		touchSessionOf(t, store, "x", "alice", ahead)

		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(ahead) {
			t.Errorf("watermark = %v, want it kept at %v: a delete never moves it back", got, ahead)
		}
	})
}

func TestDeletingAProjectNoteSkipsTheSessionOfItsAuthor(t *testing.T) {
	t.Parallel()
	start := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
	deletedAt := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Millisecond)
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		author := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "x", TaskID: "t1", ProjectID: "acme"})
		note, _, err := author.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo: %v", err)
		}
		touchSessionOf(t, store, "x", "alice", start)
		svc.SetClock(func() time.Time { return deletedAt })

		if err = svc.DeleteProjectEntry(ctx, "olga", "acme", note.ID); err != nil {
			t.Fatalf("DeleteProjectEntry: %v", err)
		}

		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(deletedAt) {
			t.Errorf("watermark of the author's session = %v, want it moved to the time of the delete %v", got, deletedAt)
		}
	})
}

func TestDeletingANoteWithNoSourceSessionLeavesEveryWatermarkAlone(t *testing.T) {
	t.Parallel()
	start := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		note, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		touchSessionOf(t, store, "x", "alice", start)

		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(start) {
			t.Errorf("watermark = %v, want it untouched at %v", got, start)
		}
	})
}

func TestDeletingANoteSkipsASessionNoPassHasEverRead(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := sessionHandle(t, svc, "x")
		note, _, err := h.Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		seen := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		if err = store.TouchSession(ctx, agentmemory.Watermark{SessionID: "x", AgentName: "a", UserID: "alice", SessionUserID: "alice", LastSeenAt: seen}); err != nil {
			t.Fatalf("TouchSession: %v", err)
		}
		deletedAt := time.Now().Add(time.Minute).UTC().Truncate(time.Millisecond)
		svc.SetClock(func() time.Time { return deletedAt })
		due, err := store.DueSessions(ctx, []string{"a"}, time.Now(), time.Now(), 10)
		if err != nil || len(due) != 1 {
			t.Fatalf("DueSessions before the delete = %d sessions, %v; want the session due", len(due), err)
		}

		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(deletedAt) {
			t.Errorf("watermark of a session that was never distilled = %v, want %v", got, deletedAt)
		}
		if due, err = store.DueSessions(ctx, []string{"a"}, time.Now(), time.Now(), 10); err != nil || len(due) != 0 {
			t.Errorf("DueSessions after the delete = %d sessions, %v; want the session no longer due", len(due), err)
		}
	})
}

func TestAPassHoldingTheOldWatermarkCannotAdvanceItAfterASkip(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		sc := seedSkipScenario(t, store)
		if err := sc.svc.DeleteByPerson(t.Context(), "alice", sc.note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		advanced, err := store.AdvanceWatermark(t.Context(),
			agentmemory.WatermarkKey{SessionID: "x", AgentName: "a", UserID: "alice"}, sc.start, sc.start.Add(time.Minute), time.Time{})

		if err != nil || advanced {
			t.Errorf("AdvanceWatermark from the pre-delete value = %v, %v; want it refused", advanced, err)
		}
		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(sc.deletedAt) {
			t.Errorf("watermark = %v, want it kept at the delete time %v", got, sc.deletedAt)
		}
	})
}

func TestEditingAnAgentNoteByAPersonSkipsTheSessionItWasSavedIn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		sc := seedSkipScenario(t, store)

		if _, err := sc.svc.EditByPerson(t.Context(), "alice", agentmemory.Config{}, sc.note.ID, sc.note.Version, agentmemory.KindFact, "Globex pilot uses the red rack"); err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}

		assertOnlyTheSourceSessionWasSkipped(t, store, sc)
	})
}

func TestDeletingANoteEditedAcrossSessionsSkipsTheSessionOfEveryVersion(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		sc := seedSkipScenario(t, store)
		touchSessionOf(t, store, "z", "alice", sc.start)
		second, err := sessionHandle(t, sc.svc, "z").Supersede(ctx, sc.note.ID, agentmemory.KindFact, "Globex pilot uses the blue rack in room 4")
		if err != nil {
			t.Fatalf("Supersede in the second session: %v", err)
		}

		if err = sc.svc.DeleteByPerson(ctx, "alice", second.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		for _, session := range []string{"x", "z"} {
			if got := watermarkOf(t, store, session, "alice").DistilledThrough; !got.Equal(sc.deletedAt) {
				t.Errorf("watermark of session %s = %v, want %v: both versions came from it", session, got, sc.deletedAt)
			}
		}
		if got := watermarkOf(t, store, "y", "alice").DistilledThrough; !got.Equal(sc.start) {
			t.Errorf("watermark of an unrelated session = %v, want it untouched at %v", got, sc.start)
		}
	})
}

func TestDeletingAPersonsEditOfAnAgentNoteStillSkipsTheAgentNotesSession(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		sc := seedSkipScenario(t, store)
		edited, err := sc.svc.EditByPerson(ctx, "alice", agentmemory.Config{}, sc.note.ID, sc.note.Version, agentmemory.KindFact, "Globex pilot uses the red rack")
		if err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		later := sc.deletedAt.Add(time.Hour)
		sc.svc.SetClock(func() time.Time { return later })

		if err = sc.svc.DeleteByPerson(ctx, "alice", edited.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		if got := watermarkOf(t, store, "x", "alice").DistilledThrough; !got.Equal(later) {
			t.Errorf("watermark = %v, want it moved to the delete %v: the removed older version came from this session", got, later)
		}
	})
}

type skipFailingStore struct {
	agentmemory.Store
}

func (skipFailingStore) SkipSessionThrough(context.Context, string, string, time.Time) (bool, error) {
	return false, errors.New("database is locked")
}

func TestAFailedSkipStillDeletesTheNoteAndWarnsThatItMayBeLearnedAgain(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		svc := agentmemory.NewService(skipFailingStore{Store: store}, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		note, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}

		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson with a failing skip = %v, want the delete to stand", err)
		}

		if _, err = store.Get(ctx, agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}, note.ID); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Errorf("note after the delete = %v, want it gone", err)
		}
		var warn map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			rec := map[string]any{}
			if json.Unmarshal([]byte(line), &rec) == nil && rec["level"] == "WARN" {
				warn = rec
			}
		}
		if warn == nil || !strings.Contains(warn["msg"].(string), "may be learned again") || warn["sessionID"] != "x" || warn["entryID"] != note.ID || warn["change"] != "delete" {
			t.Errorf("warning = %v, want one that says the note may be learned again and names the change, the session and the entry; logs: %s", warn, logs.String())
		}
		if strings.Contains(logs.String(), "agent memory session skipped") {
			t.Errorf("a skip that failed was also logged as done: %s", logs.String())
		}
	})
}

func TestASessionSkippedAfterADeleteIsLoggedWithoutNoteText(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		note, _, err := sessionHandle(t, svc, "x").Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		touchSessionOf(t, store, "x", "alice", time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond))

		if err = svc.DeleteByPerson(ctx, "alice", note.ID); err != nil {
			t.Fatalf("DeleteByPerson: %v", err)
		}

		var done map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			rec := map[string]any{}
			if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "agent memory session skipped" {
				done = rec
			}
		}
		if done == nil || done["level"] != "DEBUG" || done["sessionID"] != "x" || done["entryID"] != note.ID || done["change"] != "delete" {
			t.Errorf("skip line = %v, want a Debug naming the session and the entry; logs: %s", done, logs.String())
		}
		for key, value := range done {
			if strings.Contains(fmt.Sprint(value), "blue rack") {
				t.Errorf("the skip line carries note text under %q", key)
			}
		}
	})
}
