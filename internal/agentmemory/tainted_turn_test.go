// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestATaskThatReadToolResultsCannotForgetOrReplaceANote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		clean := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
		note, _, err := clean.Add(ctx, agentmemory.KindPreference, "Prefers tables")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		tainted := clean.WithOrigin(agentmemory.OriginToolResult)

		if _, forgetErr := tainted.Forget(ctx, note.ID); !errors.Is(forgetErr, agentmemory.ErrToolResultTask) {
			t.Errorf("Forget by a task that read tool results = %v, want ErrToolResultTask", forgetErr)
		}
		if _, supersedeErr := tainted.Supersede(ctx, note.ID, agentmemory.KindPreference, "Prefers charts"); !errors.Is(supersedeErr, agentmemory.ErrToolResultTask) {
			t.Errorf("Supersede by a task that read tool results = %v, want ErrToolResultTask", supersedeErr)
		}

		view, err := svc.UserMemory(ctx, "alice", agentmemory.Config{})
		if err != nil || len(view.Entries) != 1 || view.Entries[0].Content != "Prefers tables" {
			t.Errorf("notes after the refused changes = %+v, %v; want the original note untouched", view.Entries, err)
		}
		if _, supersedeErr := clean.Supersede(ctx, note.ID, agentmemory.KindPreference, "Prefers charts"); supersedeErr != nil {
			t.Errorf("Supersede by a task that read no tool result = %v, want it to work", supersedeErr)
		}
	})
}

func TestATaskThatReadToolResultsCanStillSaveANewNote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		tainted := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}).WithOrigin(agentmemory.OriginToolResult)

		entry, _, err := tainted.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil || entry.Origin != agentmemory.OriginToolResult {
			t.Errorf("Add by a task that read tool results = %+v, %v; want a tool_result note kept", entry, err)
		}
	})
}

func TestARefusedChangeByATaskThatReadToolResultsIsLoggedWithIdsOnly(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	ctx := t.Context()
	clean := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
	note, _, err := clean.Add(ctx, agentmemory.KindPreference, "Prefers tables")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	tainted := clean.WithOrigin(agentmemory.OriginToolResult)

	_, _, _ = tainted.Patch(ctx, note.ID, "tables", "charts")
	_, _ = tainted.Supersede(ctx, note.ID, agentmemory.KindPreference, "Prefers charts")
	_, _ = tainted.Forget(ctx, note.ID)

	got := map[string]map[string]any{}
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		rec := map[string]any{}
		if json.Unmarshal([]byte(line), &rec) == nil && rec["msg"] == "agent memory change refused: the task has read tool results" {
			got[rec["action"].(string)] = rec
		}
	}
	for _, action := range []string{"patch", "supersede", "forget"} {
		rec := got[action]
		if rec == nil || rec["level"] != "WARN" || rec["entryID"] != note.ID || rec["sessionID"] != "s1" || rec["taskID"] != "t1" {
			t.Errorf("refusal line for %s = %v, want a Warn naming the entry, session and task", action, rec)
		}
	}
	for _, secret := range []string{"Prefers tables", "Prefers charts", "charts"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the log carries note text %q", secret)
		}
	}
}

func TestOnlyAToolResultOriginIsHeldToAddingNotes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		clean := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
		note, _, err := clean.Add(ctx, agentmemory.KindPreference, "Prefers tables")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		background := clean.WithOrigin(agentmemory.OriginBackground)

		next, err := background.Supersede(ctx, note.ID, agentmemory.KindPreference, "Prefers charts")
		if err != nil {
			t.Fatalf("Supersede by a background pass = %v, want it allowed: distillation replaces notes", err)
		}
		if _, _, err = background.Patch(ctx, next.ID, "charts", "bar charts"); err != nil {
			t.Errorf("Patch by a background pass = %v, want it allowed", err)
		}
	})
}
