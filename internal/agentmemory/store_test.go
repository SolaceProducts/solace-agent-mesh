// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

var testTemplate *dbtest.Template

func TestMain(m *testing.M) {
	tmpl, err := dbtest.NewTemplateFromURL(
		os.Getenv("SAM_TEST_AGENT_MEMORY_DB_URL"),
		"agentmemory",
		func(u string) error {
			db, openErr := dbutil.Open(u, slog.Default())
			if openErr != nil {
				return openErr
			}
			defer func() { _ = db.Close() }()
			return agentmemory.NewSQLStore(db).Migrate(context.Background())
		},
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dbtest template: %v\n", err)
		os.Exit(1)
	}
	testTemplate = tmpl
	code := m.Run()
	testTemplate.Close()
	os.Exit(code)
}

func newSQLStore(t *testing.T) agentmemory.Store {
	t.Helper()
	db, err := dbutil.Open(testTemplate.Clone(t), slog.Default())
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return agentmemory.NewSQLStore(db)
}

func stores(t *testing.T, fn func(t *testing.T, s agentmemory.Store)) {
	t.Helper()
	t.Run("sql", func(t *testing.T) {
		t.Parallel()
		fn(t, newSQLStore(t))
	})
	t.Run("inmemory", func(t *testing.T) {
		t.Parallel()
		fn(t, agentmemory.NewInMemoryStore())
	})
}

var (
	alice = agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice@example.com"}
	bob   = agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "bob@example.com"}
)

func entry(content string) agentmemory.NewEntry {
	return agentmemory.NewEntry{
		Kind: agentmemory.KindPreference, Content: content,
		Origin: agentmemory.OriginUserTurn, CreatorType: agentmemory.CreatorAgent, AuthorID: "author@example.com",
	}
}

func TestStoreAddDedupesSameContent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		first, created, err := s.Add(ctx, alice, entry("Prefers metric units"))
		if err != nil || !created {
			t.Fatalf("first Add: created=%v err=%v", created, err)
		}
		second, created, err := s.Add(ctx, alice, entry("  prefers   METRIC units "))
		if err != nil || created {
			t.Fatalf("second Add: created=%v err=%v", created, err)
		}
		if second.ID != first.ID {
			t.Fatalf("second Add returned %s, want the existing %s", second.ID, first.ID)
		}
		if _, bobCreated, bobErr := s.Add(ctx, bob, entry("Prefers metric units")); bobErr != nil || !bobCreated {
			t.Fatalf("another user's Add: created=%v err=%v", bobCreated, bobErr)
		}
		u, err := s.Usage(ctx, alice, time.Now())
		if err != nil || u.Entries != 1 {
			t.Fatalf("Usage = %+v, %v; want one entry", u, err)
		}
	})
}

func TestStorePatchNeedsTheWriterItIsFencedFor(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		e, _, err := s.Add(t.Context(), alice, entry("Prefers metric units"))
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		for name, by := range map[string]agentmemory.PatchWriter{
			"no writer":               {},
			"a start time but no one": {StartedAt: time.Now()},
		} {
			if _, err := s.Patch(t.Context(), alice, e.ID, e.Version, "Prefers imperial units", by); !errors.Is(err, agentmemory.ErrInvalidEntry) {
				t.Errorf("Patch with %s = %v, want ErrInvalidEntry: a writer-less patch would skip the erase fence", name, err)
			}
		}
	})
}

func TestStoreConcurrentAddsOfOneFactLeaveOneRow(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		var wg sync.WaitGroup
		ids := make([]string, 8)
		for i := range ids {
			wg.Go(func() {
				e, _, err := s.Add(ctx, alice, entry("Works from Lisbon"))
				if err != nil {
					t.Errorf("Add: %v", err)
					return
				}
				ids[i] = e.ID
			})
		}
		wg.Wait()
		for _, id := range ids[1:] {
			if id != ids[0] {
				t.Fatalf("concurrent Adds returned different ids: %v", ids)
			}
		}
		live, err := s.ListLive(ctx, alice, "", time.Now())
		if err != nil || len(live) != 1 {
			t.Fatalf("ListLive = %d entries, %v; want 1", len(live), err)
		}
	})
}

func TestStorePatchIsVersioned(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		e, _, err := s.Add(ctx, alice, entry("Prefers short answers"))
		if err != nil {
			t.Fatal(err)
		}
		patched, err := s.Patch(ctx, alice, e.ID, e.Version, "Prefers short answers with a table", agentmemory.PatchWriter{AuthorID: "author@example.com", Origin: agentmemory.OriginUserTurn})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		if patched.Version != e.Version+1 || patched.Content != "Prefers short answers with a table" {
			t.Fatalf("patched = %+v", patched)
		}
		if _, err = s.Patch(ctx, alice, e.ID, e.Version, "stale write", agentmemory.PatchWriter{AuthorID: "author@example.com", Origin: agentmemory.OriginUserTurn}); !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Fatalf("stale Patch err = %v, want ErrOptimisticLock", err)
		}
		got, err := s.Get(ctx, alice, e.ID)
		if err != nil || got.Content != "Prefers short answers with a table" {
			t.Fatalf("after stale Patch: %+v, %v", got, err)
		}
	})
}

func TestStoreConcurrentPatchesLeaveOneWinner(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		e, _, err := s.Add(ctx, alice, entry("Team: platform"))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, content := range []string{"Team: platform and SRE", "Team: platform and data"} {
			wg.Go(func() {
				_, errs[i] = s.Patch(ctx, alice, e.ID, e.Version, content, agentmemory.PatchWriter{AuthorID: "author@example.com", Origin: agentmemory.OriginUserTurn})
			})
		}
		wg.Wait()
		wins, losses := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				wins++
			case errors.Is(err, agentmemory.ErrOptimisticLock):
				losses++
			default:
				t.Fatalf("Patch: %v", err)
			}
		}
		if wins != 1 || losses != 1 {
			t.Fatalf("wins=%d losses=%d, want one of each", wins, losses)
		}
	})
}

func TestStorePatchToAnotherEntrysContentIsDuplicate(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		if _, _, err := s.Add(ctx, alice, entry("Likes tea")); err != nil {
			t.Fatal(err)
		}
		e, _, err := s.Add(ctx, alice, entry("Likes coffee"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Patch(ctx, alice, e.ID, e.Version, "likes TEA", agentmemory.PatchWriter{AuthorID: "author@example.com", Origin: agentmemory.OriginUserTurn}); !errors.Is(err, agentmemory.ErrDuplicate) {
			t.Fatalf("Patch err = %v, want ErrDuplicate", err)
		}
	})
}

func TestStoreOtherScopesIDIsNotFound(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		e, _, err := s.Add(ctx, alice, entry("Owns the EMEA region"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get(ctx, bob, e.ID); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Fatalf("Get from bob: %v, want ErrNotFound", err)
		}
		if _, err := s.Patch(ctx, bob, e.ID, e.Version, "x", agentmemory.PatchWriter{AuthorID: "author@example.com", Origin: agentmemory.OriginUserTurn}); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Fatalf("Patch from bob: %v, want ErrNotFound", err)
		}
		if _, err := s.Delete(ctx, bob, e.ID); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Fatalf("Delete from bob: %v, want ErrNotFound", err)
		}
		if _, err := s.Get(ctx, alice, "no-such-id"); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Fatalf("Get unknown id: %v, want ErrNotFound", err)
		}
		if got, err := s.Get(ctx, alice, e.ID); err != nil || got.Content != "Owns the EMEA region" {
			t.Fatalf("alice's entry after bob's attempts: %+v, %v", got, err)
		}
	})
}

func TestStoreListLiveFiltersAgentAndExpiry(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		shared := entry("Shared fact")
		pinned := entry("Only for the billing agent")
		pinned.AgentName = "billing"
		expired := entry("Expired fact")
		expired.ExpiresAt = time.Now().Add(-time.Hour)
		for _, e := range []agentmemory.NewEntry{shared, pinned, expired} {
			if _, _, err := s.Add(ctx, alice, e); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now()
		forSupport, err := s.ListLive(ctx, alice, "support", now)
		if err != nil || len(forSupport) != 1 || forSupport[0].Content != "Shared fact" {
			t.Fatalf("support sees %+v, %v", forSupport, err)
		}
		forBilling, err := s.ListLive(ctx, alice, "billing", now)
		if err != nil || len(forBilling) != 2 {
			t.Fatalf("billing sees %d entries, %v; want 2", len(forBilling), err)
		}
		if again, created, err := s.Add(ctx, alice, entry("Expired fact")); err != nil || !created || !again.ExpiresAt.IsZero() {
			t.Fatalf("re-adding expired content: %+v created=%v err=%v", again, created, err)
		}
	})
}

func TestStoreMarkUsedCountsReads(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, s agentmemory.Store) {
		ctx := t.Context()
		e, _, err := s.Add(ctx, alice, entry("Prefers dark mode"))
		if err != nil {
			t.Fatal(err)
		}
		if err = s.MarkUsed(ctx, alice, []string{e.ID}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err = s.MarkUsed(ctx, bob, []string{e.ID}, time.Now()); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ctx, alice, e.ID)
		if err != nil || got.UseCount != 1 || got.LastUsedAt.IsZero() || got.Version != e.Version {
			t.Fatalf("after MarkUsed: %+v, %v", got, err)
		}
	})
}
