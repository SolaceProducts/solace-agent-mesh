// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"encoding/json"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

var declaredBubbleKeys = map[string]bool{"type": true, "text": true, "id": true, "isError": true, "parts": true}

func TestScheduledExecutionHistoryReadsBackAsV2Bubbles(t *testing.T) {
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	core := NewGatewayCore(&recordingAdapter{}, map[string]any{
		"namespace":         "test-ns",
		"gateway_id":        "test-gw",
		"session_service":   map[string]any{"type": "sql", "database_url": store.TestSQLiteDBURL(t)},
		"scheduler_service": map[string]any{"enabled": true},
	})
	core.SetServices(runtime.NewRuntime(brk, nil).Services())
	ctx := t.Context()
	if err := core.Init(ctx, nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() { _ = core.Stop(ctx) }()
	svc := core.ScheduledTasks()
	if svc == nil {
		t.Fatal("ScheduledTasks() should not be nil")
	}

	sessionID := idgen.New()
	name := "Run"
	if err := store.NewSessionRepo(core.Store()).Create(ctx, &store.Session{ID: sessionID, Name: &name, UserID: "user-1", Source: new(string)}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	task := &store.ScheduledTask{
		ID: "task-1", Name: "Digest", TargetAgentName: "agent1", CreatedBy: "user-1",
		TaskMessage: `[{"type":"text","text":"Generate a monthly report"}]`,
	}
	completed := &a2a.Task{
		ID: "a2a-ok",
		Status: a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: &a2a.Message{
			Kind: "message", Role: a2a.RoleAgent,
			Parts: []a2a.Part{
				{Kind: "text", Text: "Report generated."},
				{Kind: "file", File: &a2a.FileContent{Name: "report.pdf", URI: "artifact://" + sessionID + "/report.pdf"}},
			},
		}},
	}
	svc.saveChatTask(ctx, task, sessionID, "a2a-ok", completed, "", nil)
	svc.saveChatTask(ctx, task, sessionID, "a2a-err", nil, "Task execution failed", nil)

	for _, tc := range []struct {
		taskID    string
		wantTypes []string
		wantError bool
	}{
		{"a2a-ok", []string{"user", "agent"}, false},
		{"a2a-err", []string{"user", "agent"}, true},
	} {
		ct, err := store.NewChatTaskRepo(core.Store()).GetByID(ctx, tc.taskID)
		if err != nil || ct == nil {
			t.Fatalf("%s: chat task = %v, %v", tc.taskID, ct, err)
		}

		bubbles := decodeAsTheV2ChatTasksRouteDoes(t, tc.taskID, ct.MessageBubbles)
		if len(bubbles) != len(tc.wantTypes) {
			t.Fatalf("%s: %d bubbles, want %d", tc.taskID, len(bubbles), len(tc.wantTypes))
		}
		for i, b := range bubbles {
			if b.Type != tc.wantTypes[i] || b.ID == "" || b.Text == "" {
				t.Errorf("%s bubble %d: type %q id %q text %q, want type %q with an id and text", tc.taskID, i, b.Type, b.ID, b.Text, tc.wantTypes[i])
			}
			wire := marshalBubble(t, b)
			for key := range wire {
				if !declaredBubbleKeys[key] {
					t.Errorf("%s bubble %d: v2 returns undeclared key %q, so it was kept as an extension", tc.taskID, i, key)
				}
			}
			if b.Type != "agent" {
				continue
			}
			if parts, ok := wire["parts"].([]any); !ok || len(parts) == 0 {
				t.Errorf("%s agent bubble: parts = %v, want a non-empty list", tc.taskID, wire["parts"])
			}
			if b.IsError == nil || *b.IsError != tc.wantError {
				t.Errorf("%s agent bubble: isError = %v, want %v", tc.taskID, b.IsError, tc.wantError)
			}
		}

		var metadata chatv2.ChatTaskMetadata
		if ct.TaskMetadata == nil || json.Unmarshal([]byte(*ct.TaskMetadata), &metadata) != nil || metadata.AgentName != "agent1" {
			t.Errorf("%s: metadata = %v, want it to decode with agentName agent1", tc.taskID, ct.TaskMetadata)
		}
	}
}

func decodeAsTheV2ChatTasksRouteDoes(t *testing.T, taskID, stored string) []chatv2.Bubble {
	t.Helper()
	var bubbles []chatv2.Bubble
	if err := json.Unmarshal([]byte(stored), &bubbles); err != nil {
		t.Fatalf("%s: v2 cannot decode the scheduler's bubbles %s: %v", taskID, stored, err)
	}
	return bubbles
}

func marshalBubble(t *testing.T, b chatv2.Bubble) map[string]any {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal bubble: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal marshalled bubble %s: %v", raw, err)
	}
	return wire
}
