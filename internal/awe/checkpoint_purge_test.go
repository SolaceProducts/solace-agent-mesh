// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func TestPurgeRemovesDayOldCheckpointsInBatches(t *testing.T) {
	store := session.NewMemoryStore()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())

	ctx := t.Context()
	twoDays, aMinute := time.Now().Add(-48*time.Hour), time.Now().Add(-time.Minute)
	abandoned := make([]string, 0, checkpointPurgeBatch+3)
	for range checkpointPurgeBatch + 3 {
		id := idgen.New()
		abandoned = append(abandoned, id)
		if err := store.SaveCheckpoint(ctx, &session.TaskCheckpoint{TaskID: id, AgentName: "renamed", OwnerID: "gone", LeaseExpiresAt: &twoDays}); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	if err := store.SaveCheckpoint(ctx, &session.TaskCheckpoint{TaskID: "lapsed-a-minute", AgentName: "live", OwnerID: "gone", LeaseExpiresAt: &aMinute}); err != nil {
		t.Fatalf("save: %v", err)
	}

	exe.purgeAbandonedCheckpoints(ctx)

	for _, id := range abandoned {
		if cp, _ := store.GetCheckpoint(ctx, id); cp != nil {
			t.Fatalf("a checkpoint nobody took over for two days was kept past the first batch")
		}
	}
	if cp, _ := store.GetCheckpoint(ctx, "lapsed-a-minute"); cp == nil {
		t.Fatal("a checkpoint a surviving process is about to take over was purged")
	}
}

func TestPurgeRemovesDayOldTaskRestartCounts(t *testing.T) {
	store := session.NewMemoryStore()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())
	ctx := t.Context()
	if _, err := store.RecordTaskRestart(ctx, "old", "agent-a", time.Now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordTaskRestart(ctx, "recent", "agent-a", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	exe.purgeTaskRestarts(ctx)

	if got, _ := store.RecordTaskRestart(ctx, "old", "agent-a", time.Now()); got != 1 {
		t.Errorf("restart of a task last restarted two days ago = %d, want its old count purged", got)
	}
	if got, _ := store.RecordTaskRestart(ctx, "recent", "agent-a", time.Now()); got != 2 {
		t.Errorf("restart of a task restarted a minute ago = %d, want its count kept", got)
	}
}

type failingRestartPurge struct {
	session.Store
}

func (failingRestartPurge) PurgeTaskRestarts(context.Context, time.Time) (int, error) {
	return 0, errors.New("database unavailable")
}

func TestAFailedRestartCountPurgeIsLoggedAndRetriedLater(t *testing.T) {
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(failingRestartPurge{session.NewMemoryStore()})).Services())
	var logs bytes.Buffer
	exe.logger = slog.New(slog.NewTextHandler(&logs, nil))

	exe.purgeTaskRestarts(t.Context())

	if !strings.Contains(logs.String(), "failed to remove old task restart counts") || !strings.Contains(logs.String(), "database unavailable") {
		t.Errorf("logs = %q, want the purge failure reported", logs.String())
	}
}

func TestPurgingRestartCountsWithoutASessionStoreDoesNothing(t *testing.T) {
	(&Executor{}).purgeTaskRestarts(t.Context())
	NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil).Services()).purgeTaskRestarts(t.Context())
}

func TestTheHourlyPurgeRemovesOldRestartCounts(t *testing.T) {
	store := session.NewMemoryStore()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())

	synctest.Test(t, func(t *testing.T) {
		if _, err := store.RecordTaskRestart(t.Context(), "old", "agent-a", time.Now().Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			exe.checkpointPurgeLoop(ctx)
			close(done)
		}()
		time.Sleep(checkpointPurgeEvery + time.Second)
		synctest.Wait()
		cancel()
		<-done
	})

	if got, _ := store.RecordTaskRestart(t.Context(), "old", "agent-a", time.Now()); got != 1 {
		t.Errorf("restart after an hourly purge = %d, want the two-day-old count removed", got)
	}
}

func TestPurgeRemovesTheIdleSessionsOfTasksThatEndedElsewhereInBatches(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())
	ctx := t.Context()
	create := func(updated time.Time) string {
		sess := &session.Session{AppName: "agent-a", UserID: "user", SessionID: idgen.New(), CreatedAt: updated, UpdatedAt: updated}
		session.MarkEndsWithTask(sess)
		if err := store.Create(ctx, sess); err != nil {
			t.Fatalf("create: %v", err)
		}
		return sess.SessionID
	}
	twoHours := time.Now().Add(-2 * time.Hour)
	ended := make([]string, 0, checkpointPurgeBatch+3)
	for range checkpointPurgeBatch + 3 {
		ended = append(ended, create(twoHours))
	}
	recent, running := create(time.Now().Add(-time.Minute)), create(twoHours)
	if err := store.RegisterRunningTask(ctx, session.RunningTask{TaskID: idgen.New(), AppName: "agent-a", UserID: "user", SessionID: running}, "owner", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	exe.deleteEndedTaskSessions(ctx)

	for _, id := range ended {
		if sess, _ := store.Get(ctx, "agent-a", "user", id); sess != nil {
			t.Fatal("an idle session of a task no process holds was kept past the first batch")
		}
	}
	for name, id := range map[string]string{"updated a minute ago": recent, "of a running task": running} {
		if sess, _ := store.Get(ctx, "agent-a", "user", id); sess == nil {
			t.Errorf("the session %s was deleted", name)
		}
	}
}
