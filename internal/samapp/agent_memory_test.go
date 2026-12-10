// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package samapp

import (
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

func TestCreateAgentMemoryStore_FollowsTheSessionStore(t *testing.T) {
	for _, sessions := range []session.Store{nil, session.NewMemoryStore()} {
		store, err := CreateAgentMemoryStore(t.Context(), sessions)
		if err != nil {
			t.Fatalf("%T: %v", sessions, err)
		}
		if _, ok := store.(*agentmemory.InMemoryStore); !ok {
			t.Fatalf("%T sessions: got %T, want the in-memory store", sessions, store)
		}
	}

	db, err := dbutil.Open("sqlite:///"+filepath.Join(t.TempDir(), "sessions.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := session.NewSQLStore(db)
	if migrateErr := sessions.Migrate(t.Context()); migrateErr != nil {
		t.Fatal(migrateErr)
	}
	store, err := CreateAgentMemoryStore(t.Context(), sessions)
	if err != nil {
		t.Fatalf("sql sessions: %v", err)
	}
	if _, ok := store.(*agentmemory.SQLStore); !ok {
		t.Fatalf("sql sessions: got %T, want the SQL store", store)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.RawDB().PingContext(t.Context()); err != nil {
		t.Fatalf("closing the memory store closed the session database: %v", err)
	}
}
