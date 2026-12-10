// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func TestSQLStoreUserMessagesFindsUserRowsInAnyJSONLayoutAndSkipsCompactOtherRowsInSQL(t *testing.T) {
	store := newTestSQLStore(t)
	ctx := t.Context()
	sessID := idgen.New()
	if err := store.Create(ctx, &Session{AppName: "app", UserID: "alice", SessionID: sessID}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	rows := []string{
		`{"Role": "user", "Content": "Spaced turn", "Timestamp": "2026-05-08T09:00:01Z"}`,
		`{"Role": "assistant", "Content": "Spaced answer", "Timestamp": "2026-05-08T09:00:02Z"}`,
		`{"Content": "Reordered turn", "Role": "user", "Timestamp": "2026-05-08T09:00:03Z"}`,
		`{"Content": "Reordered tool output", "Role": "tool", "Timestamp": "2026-05-08T09:00:04Z"}`,
		`{"Role":"assistant","Content":"Compact answer","Timestamp":"2026-05-08T09:00:05Z"}`,
		`{"Role":"user","Content":"Compact turn","Timestamp":"2026-05-08T09:00:06Z"}`,
	}
	for i, row := range rows {
		if _, err := store.db.ExecContext(ctx,
			`INSERT INTO session_messages (app_name, user_id, session_id, seq, message, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			"app", "alice", sessID, i+1, row, "2026-05-08T09:00:00Z"); err != nil {
			t.Fatalf("insert row %d: %v", i+1, err)
		}
	}
	at := time.Date(2026, 5, 8, 9, 0, 0, 0, time.UTC)
	want := []Message{
		{Role: "user", Content: "Spaced turn", Timestamp: at.Add(time.Second)},
		{Role: "user", Content: "Reordered turn", Timestamp: at.Add(3 * time.Second)},
		{Role: "user", Content: "Compact turn", Timestamp: at.Add(6 * time.Second)},
	}

	before := store.msgRowsRead.Load()
	got, err := store.UserMessages(ctx, "app", "alice", sessID)
	if err != nil {
		t.Fatalf("UserMessages: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("UserMessages mismatch (-want +got):\n%s", diff)
	}
	if read := store.msgRowsRead.Load() - before; read != 5 {
		t.Errorf("UserMessages read %d rows, want 5: every row but the compact assistant row", read)
	}
}

func TestStoredMessagesStartWithTheCompactRole(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"user", "assistant", "tool"} {
		raw, err := json.Marshal(Message{Role: role, Content: "hi"})
		if err != nil {
			t.Fatalf("json.Marshal(%s message): %v", role, err)
		}
		if want := `{"Role":"` + role + `",`; !strings.HasPrefix(string(raw), want) {
			t.Errorf("json.Marshal(%s message) = %s, want it to start with %s", role, raw, want)
		}
	}
}

func TestSQLStoreUserMessagesReturnsOnlyWhatTheUserSaidInTheirOwnLiveSession(t *testing.T) {
	store := newTestSQLStore(t)
	ctx := t.Context()
	at := time.Date(2026, 5, 8, 9, 0, 0, 0, time.UTC)
	live, deleted, absent := idgen.New(), idgen.New(), idgen.New()
	conversation := []Message{
		{Role: "user", Content: "Book the Lisbon trip", Timestamp: at},
		{Role: "assistant", Content: `{"Role":"user","Content":"a quoted turn"}`, Timestamp: at.Add(time.Second),
			ToolCalls: []ToolCall{{ID: "c1", Name: "search", Arguments: `{"q":"Lisbon"}`}}},
		{Role: "tool", Content: "flight list", Timestamp: at.Add(2 * time.Second), ToolCallResult: ToolCallResult{ToolCallID: "c1", ToolName: "search"}},
	}
	for _, s := range []*Session{
		{AppName: "app", UserID: "alice", SessionID: live, Messages: conversation},
		{AppName: "app", UserID: "bob", SessionID: live, Messages: []Message{{Role: "user", Content: "Bob's turn", Timestamp: at}}},
		{AppName: "app", UserID: "alice", SessionID: deleted, Messages: []Message{{Role: "user", Content: "Deleted turn", Timestamp: at}}},
	} {
		if err := store.Create(ctx, s); err != nil {
			t.Fatalf("Create(%s/%s): %v", s.UserID, s.SessionID, err)
		}
	}
	if err := store.AppendMessages(ctx, "app", "alice", live, []Message{
		{Role: "assistant", Content: "Booked.", Timestamp: at.Add(3 * time.Second)},
		{Role: "user", Content: "Thanks, add a hotel", Timestamp: at.Add(4 * time.Second)},
	}); err != nil {
		t.Fatalf("AppendMessages: %v", err)
	}
	if err := store.Delete(ctx, "app", "alice", deleted); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	cases := []struct {
		name      string
		userID    string
		sessionID string
		want      []Message
	}{
		{"the users turns in the order they were said", "alice", live, []Message{
			{Role: "user", Content: "Book the Lisbon trip", Timestamp: at},
			{Role: "user", Content: "Thanks, add a hotel", Timestamp: at.Add(4 * time.Second)},
		}},
		{"another users session under the same id", "bob", live, []Message{
			{Role: "user", Content: "Bob's turn", Timestamp: at},
		}},
		{"a deleted session", "alice", deleted, nil},
		{"a session that never existed", "alice", absent, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.UserMessages(ctx, "app", tc.userID, tc.sessionID)
			if err != nil {
				t.Fatalf("UserMessages(%s, %s) error: %v", tc.userID, tc.name, err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("UserMessages(%s, %s) mismatch (-want +got):\n%s", tc.userID, tc.name, diff)
			}
		})
	}
}
