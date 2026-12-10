// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestASessionAnotherPersonTookOverIsNeitherListedNorCountedAgainstTheLimit(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		base := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		touch := func(session, sessionUser string, seen time.Time) {
			t.Helper()
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: session, AgentName: "support", UserID: "alice",
				SessionUserID: sessionUser, DistilledThrough: seen, LastSeenAt: seen}); err != nil {
				t.Fatalf("TouchSession(%s): %v", session, err)
			}
		}
		touch("taken-over", "mallory", base.Add(2*time.Hour))
		touch("hers-newer", "alice", base.Add(time.Hour))
		touch("hers-older", "alice", base)

		got, err := store.UserSessions(ctx, agentmemory.SessionQuery{AgentName: "support", UserID: "alice", AnyProject: true, Limit: 2})
		if err != nil || len(got) != 2 || got[0].SessionID != "hers-newer" || got[1].SessionID != "hers-older" {
			t.Fatalf("user sessions = %+v, %v; want her two own sessions, with the taken-over one filtered before the limit", got, err)
		}
	})
}

func TestTheWatermarkKeepsThePlatformRowOfItsUser(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		seen := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
		const row = "0192e3a4-5b6c-7d8e-9f01-23456789abcd"
		if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "s1", AgentName: "support", UserID: "alice",
			SessionUserID: "alice", UserUUID: row, DistilledThrough: seen, LastSeenAt: seen}); err != nil {
			t.Fatalf("TouchSession(s1) with a platform row: %v", err)
		}
		got, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "support", UserID: "alice"})
		if err != nil || got.UserUUID != row {
			t.Fatalf("watermark = %+v, %v; want the platform row id kept for background spend", got, err)
		}
	})
}

func TestAPartialAdvanceLeavesTheSessionDueAndACompleteOneDoesNot(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		start := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		last := start.Add(time.Hour)
		if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "s1", AgentName: "support", UserID: "alice",
			SessionUserID: "alice", DistilledThrough: start, LastSeenAt: last}); err != nil {
			t.Fatalf("TouchSession(s1): %v", err)
		}
		due := func() int {
			t.Helper()
			sessions, err := store.DueSessions(ctx, []string{"support"}, time.Now(), time.Now(), 10)
			if err != nil {
				t.Fatalf("DueSessions: %v", err)
			}
			return len(sessions)
		}
		if ok, err := store.AdvanceWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "support", UserID: "alice"}, start, start.Add(30*time.Minute), time.Time{}); err != nil || !ok {
			t.Fatalf("partial AdvanceWatermark = %v, %v", ok, err)
		}
		if n := due(); n != 1 {
			t.Fatalf("due after a partial advance = %d, want 1", n)
		}
		if ok, err := store.AdvanceWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "support", UserID: "alice"}, start.Add(30*time.Minute), last, last); err != nil || !ok {
			t.Fatalf("complete AdvanceWatermark = %v, %v", ok, err)
		}
		if n := due(); n != 0 {
			t.Fatalf("due after a complete advance = %d, want 0", n)
		}
	})
}

func TestTheWatermarkTableRefusesTwoRowsForOneSessionAgentAndUser(t *testing.T) {
	t.Parallel()
	store := newSQLStore(t)
	ctx := t.Context()
	if err := agentmemory.InsertRawWatermark(ctx, store, "s1", "support", "alice"); err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if err := agentmemory.InsertRawWatermark(ctx, store, "s1", "support", "bob"); err != nil {
		t.Errorf("a second user's row for the same session = %v, want it accepted", err)
	}
	if err := agentmemory.InsertRawWatermark(ctx, store, "s1", "support", "alice"); err == nil {
		t.Error("a second row for the same session, agent and user was accepted, so the key does not include the user or is missing")
	}
}

func TestTouchingASessionAgainKeepsWhatWasAlreadyDistilled(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		start := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		key := agentmemory.WatermarkKey{SessionID: "s1", AgentName: "support", UserID: "alice"}
		touch := func(through, seen time.Time) {
			t.Helper()
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "s1", AgentName: "support", UserID: "alice",
				SessionUserID: "alice", DistilledThrough: through, LastSeenAt: seen}); err != nil {
				t.Fatalf("TouchSession: %v", err)
			}
		}
		touch(start, start)
		distilled := start.Add(10 * time.Minute)
		if ok, err := store.AdvanceWatermark(ctx, key, start, distilled, distilled); err != nil || !ok {
			t.Fatalf("AdvanceWatermark = %v, %v", ok, err)
		}

		touch(start.Add(2*time.Hour), start.Add(2*time.Hour))

		w, err := store.GetWatermark(ctx, key)
		if err != nil || !w.DistilledThrough.Equal(distilled) {
			t.Errorf("distilled through after the session was touched again = %v, %v; want it kept at %v so earlier turns are still distilled", w.DistilledThrough, err, distilled)
		}
		if !w.LastSeenAt.Equal(start.Add(2 * time.Hour)) {
			t.Errorf("last seen after the second touch = %v, want it moved", w.LastSeenAt)
		}
	})
}

func TestTwoUsersOfOneSessionAreEachDueAndDistilledOnTheirOwn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		start := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		for _, user := range []string{"alice", "bob"} {
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "shared", AgentName: "support", UserID: user,
				SessionUserID: user, DistilledThrough: start, LastSeenAt: start.Add(time.Minute)}); err != nil {
				t.Fatalf("TouchSession(%s): %v", user, err)
			}
		}
		dueUsers := func() []string {
			t.Helper()
			due, err := store.DueSessions(ctx, []string{"support"}, time.Now(), time.Now(), 10)
			if err != nil {
				t.Fatalf("DueSessions: %v", err)
			}
			users := make([]string, len(due))
			for i, w := range due {
				users[i] = w.UserID
			}
			slices.Sort(users)
			return users
		}
		if got := dueUsers(); !slices.Equal(got, []string{"alice", "bob"}) {
			t.Fatalf("users due for one shared session id = %v, want both", got)
		}
		bobKey := agentmemory.WatermarkKey{SessionID: "shared", AgentName: "support", UserID: "bob"}
		if ok, err := store.AdvanceWatermark(ctx, bobKey, start, start.Add(time.Minute), start.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("AdvanceWatermark(bob) = %v, %v", ok, err)
		}
		if got := dueUsers(); !slices.Equal(got, []string{"alice"}) {
			t.Errorf("users due after bob's pass completed = %v, want only alice", got)
		}
	})
}

func TestTwoUsersInTheSameSessionIdKeepTheirOwnWatermarks(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		seen := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
		for _, user := range []string{"alice", "bob"} {
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "shared-context", AgentName: "support", UserID: user,
				SessionUserID: user, DistilledThrough: seen, LastSeenAt: seen}); err != nil {
				t.Fatalf("TouchSession(%s): %v", user, err)
			}
		}
		for _, user := range []string{"alice", "bob"} {
			got, err := store.UserSessions(ctx, agentmemory.SessionQuery{AgentName: "support", UserID: user, AnyProject: true, Limit: 10})
			if err != nil || len(got) != 1 {
				t.Errorf("sessions of %s after another user touched the same session id = %+v, %v; want her own one", user, got, err)
			}
		}
		aliceKey := agentmemory.WatermarkKey{SessionID: "shared-context", AgentName: "support", UserID: "alice"}
		bobKey := agentmemory.WatermarkKey{SessionID: "shared-context", AgentName: "support", UserID: "bob"}
		if ok, err := store.AdvanceWatermark(ctx, aliceKey, seen, seen.Add(time.Minute), seen); err != nil || !ok {
			t.Fatalf("AdvanceWatermark(alice) = %v, %v", ok, err)
		}
		if err := store.RecordDistillAttempt(ctx, aliceKey, 3, seen, seen.Add(time.Hour)); err != nil {
			t.Fatalf("RecordDistillAttempt(alice): %v", err)
		}
		bob, err := store.GetWatermark(ctx, bobKey)
		if err != nil || !bob.DistilledThrough.Equal(seen) || bob.Attempts != 0 {
			t.Errorf("bob's watermark after alice's was advanced and failed = %+v, %v; want it untouched", bob, err)
		}
		if err := store.DeleteWatermark(ctx, aliceKey); err != nil {
			t.Fatalf("DeleteWatermark(alice): %v", err)
		}
		if _, err := store.GetWatermark(ctx, bobKey); err != nil {
			t.Errorf("bob's watermark after alice's was deleted = %v, want it kept", err)
		}
	})
}
