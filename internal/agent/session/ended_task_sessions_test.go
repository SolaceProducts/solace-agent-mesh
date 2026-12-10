// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

type endedSessionStore interface {
	Create(ctx context.Context, sess *Session) error
	Get(ctx context.Context, appName, userID, sessionID string) (*Session, error)
	Save(ctx context.Context, sess *Session) error
	SaveCheckpoint(ctx context.Context, cp *TaskCheckpoint) error
	RegisterRunningTask(ctx context.Context, task RunningTask, ownerID string, until time.Time) error
	DeleteEndedTaskSessions(ctx context.Context, after SessionCursor, idleBefore time.Time, pageSize int) (SessionCursor, int, error)
}

func sweepAllPages(t *testing.T, store endedSessionStore, idleBefore time.Time, pageSize int) int {
	t.Helper()
	removed, cursor := 0, SessionCursor{}
	for pages := 0; ; pages++ {
		if pages > 100 {
			t.Fatal("the sweep never reached the end of the sessions table")
		}
		next, n, err := store.DeleteEndedTaskSessions(context.Background(), cursor, idleBefore, pageSize)
		if err != nil {
			t.Fatalf("delete ended task sessions: %v", err)
		}
		removed += n
		if next.AtStart() {
			return removed
		}
		cursor = next
	}
}

func TestOnlyTheSessionsOfTasksNoProcessHoldsAreDeletedOnceIdle(t *testing.T) {
	t.Parallel()
	for name, open := range map[string]func(t *testing.T) endedSessionStore{
		"sql":    func(t *testing.T) endedSessionStore { return newTestSQLStore(t) },
		"memory": func(t *testing.T) endedSessionStore { t.Parallel(); return NewMemoryStore() },
	} {
		t.Run(name, func(t *testing.T) {
			store := open(t)
			ctx := context.Background()
			create := func(marked bool) string {
				sess := &Session{AppName: "app", UserID: "user", SessionID: idgen.New(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
				if marked {
					MarkEndsWithTask(sess)
				}
				if err := store.Create(ctx, sess); err != nil {
					t.Fatalf("create: %v", err)
				}
				return sess.SessionID
			}
			ended, saved, chat, paused, running := create(true), create(true), create(false), create(true), create(true)

			reloaded, err := store.Get(ctx, "app", "user", saved)
			if err != nil || reloaded == nil {
				t.Fatalf("get: %v, %v", reloaded, err)
			}
			reloaded.Metadata["loaded_skills"] = []string{"a"}
			if err = store.Save(ctx, reloaded); err != nil {
				t.Fatalf("save: %v", err)
			}
			if err = store.SaveCheckpoint(ctx, &TaskCheckpoint{TaskID: idgen.New(), AppName: "app", UserID: "user", SessionID: paused, AgentName: "app", PendingCount: 1, OwnerID: "owner"}); err != nil {
				t.Fatalf("save checkpoint: %v", err)
			}
			if err = store.RegisterRunningTask(ctx, RunningTask{TaskID: idgen.New(), AppName: "app", UserID: "user", SessionID: running}, "owner", time.Now().Add(time.Minute)); err != nil {
				t.Fatalf("register running task: %v", err)
			}

			if removed := sweepAllPages(t, store, time.Now().Add(-time.Hour), 2); removed != 0 {
				t.Fatalf("deleted %d sessions updated within the idle time, want 0", removed)
			}
			if removed := sweepAllPages(t, store, time.Now().Add(time.Minute), 2); removed != 2 {
				t.Errorf("deleted %d sessions, want the 2 marked ones no process holds", removed)
			}
			for id, wantKept := range map[string]bool{ended: false, saved: false, chat: true, paused: true, running: true} {
				sess, err := store.Get(ctx, "app", "user", id)
				if err != nil {
					t.Fatalf("get %s: %v", id, err)
				}
				if kept := sess != nil; kept != wantKept {
					t.Errorf("session %s kept = %v, want %v", id, kept, wantKept)
				}
			}
		})
	}
}

func TestTheEndedSessionSweepPagesPastHeldSessionsAndKeepsOnesWithRecentMessages(t *testing.T) {
	store := newTestSQLStore(t)
	ctx := context.Background()
	create := func(marked bool) string {
		sess := &Session{AppName: "app", UserID: "user", SessionID: idgen.New()}
		if marked {
			MarkEndsWithTask(sess)
		}
		if err := store.Create(ctx, sess); err != nil {
			t.Fatalf("create: %v", err)
		}
		return sess.SessionID
	}
	held := []string{create(true), create(true), create(true)}
	for _, id := range held {
		if err := store.RegisterRunningTask(ctx, RunningTask{TaskID: idgen.New(), AppName: "app", UserID: "user", SessionID: id}, "owner", time.Now().Add(time.Minute)); err != nil {
			t.Fatalf("register running task: %v", err)
		}
	}
	orphan, talking, chat := create(true), create(true), create(false)
	if _, err := store.db.ExecContext(ctx, `UPDATE sessions SET updated_at = ?`, time.Now().Add(-2*time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("age the sessions: %v", err)
	}
	if err := store.AppendMessages(ctx, "app", "user", talking, []Message{{Role: "user", Content: "still working", Timestamp: time.Now()}}); err != nil {
		t.Fatalf("append: %v", err)
	}

	if removed := sweepAllPages(t, store, time.Now().Add(-time.Hour), len(held)-1); removed != 1 {
		t.Errorf("deleted %d sessions, want only the idle one no process holds", removed)
	}
	for _, id := range append(held, talking, chat) {
		if sess, err := store.Get(ctx, "app", "user", id); err != nil || sess == nil {
			t.Errorf("session %s was deleted (%v)", id, err)
		}
	}
	if sess, err := store.Get(ctx, "app", "user", orphan); err != nil || sess != nil {
		t.Errorf("the idle session no process holds was kept (%v)", err)
	}
}
