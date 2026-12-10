// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func TestToolResultArtifactRefSurvivesTheStores(t *testing.T) {
	stores := map[string]func(*testing.T) Store{
		"memory": func(*testing.T) Store { return NewMemoryStore() },
		"sql":    func(t *testing.T) Store { return newTestSQLStore(t) },
	}
	want := ResultArtifactRef{Filename: "tool_result_0123456789ab.json", Version: 3, Bytes: 4096}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			store := open(t)
			ctx := context.Background()
			sessID := idgen.New()
			if err := store.Create(ctx, &Session{AppName: "app", UserID: "u", SessionID: sessID}); err != nil {
				t.Fatalf("create session %s: %v", sessID, err)
			}

			err := store.AppendMessages(ctx, "app", "u", sessID, []Message{
				{Role: "tool", Content: "with", ToolCallResult: ToolCallResult{ToolCallID: "c1", ToolName: "lookup", ResultArtifact: &want}},
				{Role: "tool", Content: "without", ToolCallResult: ToolCallResult{ToolCallID: "c2", ToolName: "lookup"}},
			})
			if err != nil {
				t.Fatalf("AppendMessages(%q, two tool rows): %v", sessID, err)
			}

			got, err := store.Get(ctx, "app", "u", sessID)
			if err != nil {
				t.Fatalf("Get(%q) after the append: %v", sessID, err)
			}
			if ref := got.Messages[0].ResultArtifact; ref == nil || *ref != want {
				t.Errorf("stored reference = %+v, want %+v", ref, want)
			}
			if got.Messages[1].ResultArtifact != nil {
				t.Errorf("a row saved without a reference loads with %+v", got.Messages[1].ResultArtifact)
			}
		})
	}
}

func TestMessageWrittenBeforeResultArtifactRefsStillLoads(t *testing.T) {
	legacy := `{"Role":"tool","Content":"old","ToolCalls":null,"ToolCallID":"c1","ToolName":"lookup","IsError":false}`

	var m Message
	if err := json.Unmarshal([]byte(legacy), &m); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if m.ToolCallID != "c1" || m.Content != "old" || m.ResultArtifact != nil {
		t.Errorf("decoded %+v, want the old fields and no reference", m)
	}
}
