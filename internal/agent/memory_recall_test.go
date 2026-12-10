// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

var errWholeSessionRead = errors.New("whole session read")

type userTurnsOnlyStore struct{ *session.SQLStore }

func (userTurnsOnlyStore) Get(context.Context, string, string, string) (*session.Session, error) {
	return nil, errWholeSessionRead
}

func pastConversationsFrom(t *testing.T, agent *Agent, memory *agentmemory.Service, kept, gone string, at time.Time) ([]agentmemory.Passage, bool) {
	t.Helper()
	seen := at.Add(time.Hour)
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: kept, UserID: "alice", SessionUserID: "alice", LastSeenAt: seen},
		session.Message{Role: "user", Content: "Book the Lisbon trip", Timestamp: at},
		session.Message{Role: "assistant", Content: "Which dates?", Timestamp: at.Add(time.Second)},
		session.Message{Role: "tool", Content: "flight list", Timestamp: at.Add(2 * time.Second)},
		session.Message{Role: "user", Content: "The first week of June", Timestamp: at.Add(3 * time.Second)})
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: gone, UserID: "alice", SessionUserID: "alice", LastSeenAt: seen.Add(-time.Minute)},
		session.Message{Role: "user", Content: "Forget this conversation", Timestamp: at})
	if err := agent.svc.Sessions().Delete(t.Context(), "test-agent", "alice", gone); err != nil {
		t.Fatalf("Delete(%s): %v", gone, err)
	}
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: idgen.New()})
	return agent.pastConversationsLogged(t.Context(), h, slog.New(slog.DiscardHandler))
}

func TestPastConversationsReadOnlyUserTurnsWhenTheStoreCanAndFindWhatWholeSessionReadsFind(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 5, 8, 9, 0, 0, 0, time.UTC)
	kept, gone := idgen.New(), idgen.New()
	want := []agentmemory.Passage{
		{SessionID: kept, At: at, Text: "Book the Lisbon trip"},
		{SessionID: kept, At: at.Add(3 * time.Second), Text: "The first week of June"},
	}

	wholeSessions, _, wholeMemory := newMemoryTestAgent(t, true)
	gotWhole, okWhole := pastConversationsFrom(t, wholeSessions, wholeMemory, kept, gone, at)
	if diff := cmp.Diff(want, gotWhole); diff != "" || !okWhole {
		t.Errorf("pastConversations over whole sessions = ok %v, mismatch (-want +got):\n%s", okWhole, diff)
	}

	userTurns, _, userTurnsMemory := newMemoryTestAgent(t, true)
	userTurns.svc.(*mockServices).sessions = userTurnsOnlyStore{realSQLStore(t).(*session.SQLStore)}
	gotUserTurns, okUserTurns := pastConversationsFrom(t, userTurns, userTurnsMemory, kept, gone, at)
	if diff := cmp.Diff(want, gotUserTurns); diff != "" || !okUserTurns {
		t.Errorf("pastConversations over user turns only = ok %v, mismatch (-want +got):\n%s", okUserTurns, diff)
	}
}

type noteReadCounter struct {
	agentmemory.Store
	mu       sync.Mutex
	settings int
	lists    int
}

func (c *noteReadCounter) Settings(ctx context.Context, userID string) (agentmemory.UserSettings, error) {
	c.mu.Lock()
	c.settings++
	c.mu.Unlock()
	return c.Store.Settings(ctx, userID)
}

func (c *noteReadCounter) ListLive(ctx context.Context, scope agentmemory.Scope, agentName string, now time.Time) ([]agentmemory.Entry, error) {
	c.mu.Lock()
	c.lists++
	c.mu.Unlock()
	return c.Store.ListLive(ctx, scope, agentName, now)
}

func (c *noteReadCounter) take() (settings, lists int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	settings, lists = c.settings, c.lists
	c.settings, c.lists = 0, 0
	return settings, lists
}

func TestATaskReadsTheNotesOnceForItsDigestAndRecall(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true, stop("one"), stop("two"))
	counter := &noteReadCounter{Store: agentmemory.NewInMemoryStore()}
	memory := agentmemory.NewService(counter, slog.New(slog.DiscardHandler))
	agent.svc.(*mockServices).agentMemory = memory
	remember(t, memory, "user-1", "Says hello in Portuguese")
	counter.take()

	for _, task := range []string{"task-builds-the-digest", "task-renders-the-stored-digest"} {
		runTurn(t, agent, task, "ctx-1", "user-1")
		if settings, lists := counter.take(); settings != 3 || lists != 2 {
			t.Errorf("%s: store reads = %d settings, %d lists; want 3 settings (handle, notes, past sessions) and 2 lists (user and agent notes)", task, settings, lists)
		}
	}
}

func TestPastConversationsReportASessionWhoseUserTurnsCannotBeRead(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	store := realSQLStore(t).(*session.SQLStore)
	agent.svc.(*mockServices).sessions = userTurnsOnlyStore{store}
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: idgen.New(), UserID: "alice", SessionUserID: "alice", LastSeenAt: time.Now()},
		session.Message{Role: "user", Content: "Book the Lisbon trip", Timestamp: time.Now()})
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: idgen.New()})
	said, ok := agent.pastConversationsLogged(t.Context(), h, slog.New(slog.DiscardHandler))
	if said != nil || ok {
		t.Errorf("pastConversations with an unreadable session = %+v, ok %v; want none, not ok", said, ok)
	}
}

func seedPastSession(t *testing.T, agent *Agent, memory *agentmemory.Service, w agentmemory.Watermark, msgs ...session.Message) {
	t.Helper()
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: "test-agent", UserID: w.SessionUserID, SessionID: w.SessionID, Messages: msgs,
	}); err != nil {
		t.Fatal(err)
	}
	w.AgentName = "test-agent"
	if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
		t.Fatal(err)
	}
}

func TestRecallFindsWhatTheUserSaidInTheirOwnEarlierSessions(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	ctx := t.Context()
	seen := time.Now().Add(-time.Hour)
	said := func(role, content string) session.Message {
		return session.Message{Role: role, Content: content, Timestamp: seen}
	}
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: "own", UserID: "alice", SessionUserID: "alice", LastSeenAt: seen},
		said("user", "Here is my chat log for your records.\n[8 May 2023]\nCaroline: I went to the LGBTQ support group yesterday."),
		said("tool", "tool output: the support group roster lists every member"),
		said("assistant", "The support group sounds lovely."))
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: "bobs", UserID: "bob", SessionUserID: "bob", LastSeenAt: seen},
		said("user", "Bob's support group meets on Fridays."))
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: "acme", UserID: "alice", SessionUserID: "alice", ProjectID: "acme", LastSeenAt: seen},
		said("user", "The Acme support group contract renews in May."))
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: "carols", UserID: "alice", SessionUserID: "carol", LastSeenAt: seen},
		said("user", "Carol's support group is private."))
	remember(t, memory, "alice", "Goes to a support group on Tuesdays")

	h := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
	text := agent.recallForMessage(ctx, h, memoryNotes(ctx, h), &session.Session{}, "When did I go to the support group?", slog.Default())

	for _, want := range []string{"What may bear on this message", "support group on Tuesdays",
		"LGBTQ support group yesterday", "[8 May 2023]", "Here is my chat log"} {
		if !strings.Contains(text, want) {
			t.Errorf("recall lacks %q:\n%s", want, text)
		}
	}
	for _, leak := range []string{"roster", "sounds lovely", "Bob's", "Acme", "Carol's"} {
		if strings.Contains(text, leak) {
			t.Errorf("recall reached %q, which it must not:\n%s", leak, text)
		}
	}
}

func TestRecallLeavesOutWhatTheDigestHolds(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	ctx := t.Context()
	remember(t, memory, "alice", "Prefers tables for quarterly numbers")
	h := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
	sess := &session.Session{}
	if digest := sessionMemoryDigest(ctx, h, memoryNotes(ctx, h), sess, true, slog.Default()); !strings.Contains(digest, "Prefers tables") {
		t.Fatalf("digest = %q", digest)
	}
	if got := agent.recallForMessage(ctx, h, memoryNotes(ctx, h), sess, "show quarterly numbers", slog.Default()); got != "" {
		t.Fatalf("recall repeated the digest:\n%s", got)
	}
	off := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{RecallLimit: -1}, agentmemory.Source{})
	if got := agent.recallForMessage(ctx, off, memoryNotes(ctx, off), &session.Session{}, "quarterly numbers", slog.Default()); got != "" {
		t.Fatalf("recall turned off still recalled:\n%s", got)
	}
}
