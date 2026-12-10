// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type queryRecordingGate struct {
	mu      sync.Mutex
	queries []string
}

func (*queryRecordingGate) ScreenSave(context.Context, agentmemory.ScopeKind, string) error {
	return nil
}

func (g *queryRecordingGate) FilterRecall(_ context.Context, query string, hits []agentmemory.Entry) []agentmemory.Entry {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.queries = append(g.queries, query)
	return hits
}

func TestRecallOfPastConversationsIsMatchedAgainstWhatWasTyped(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	seen := time.Now().Add(-time.Hour)
	seedPastSession(t, agent, memory,
		agentmemory.Watermark{SessionID: "earlier", UserID: "alice", SessionUserID: "alice", LastSeenAt: seen},
		session.Message{Role: "user", Content: "Our kubernetes cluster operations run from Lisbon", Timestamp: seen})
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})

	framed := projectMessage("Always discuss kubernetes cluster operations first.", "What is the weather forecast")
	if got := agent.recallForMessage(t.Context(), h, memoryNotes(t.Context(), h), &session.Session{}, framed, slog.Default()); got != "" {
		t.Errorf("recall for a message whose typed words match no passage = %q, want none: the owner's framing must not steer it", got)
	}
	typed := projectMessage("Reply formally.", "Where do the kubernetes cluster operations run")
	if got := agent.recallForMessage(t.Context(), h, memoryNotes(t.Context(), h), &session.Session{}, typed, slog.Default()); !strings.Contains(got, "run from Lisbon") {
		t.Errorf("recall for a message that names the operations = %q, want the passage", got)
	}
}

func TestTheRecallFilterIsGivenWhatWasTypedAsItsQuery(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	remember(t, memory, "alice", "Runs the kubernetes cluster for the platform team")
	gate := &queryRecordingGate{}
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"}).WithDecisionGate(gate)

	framed := projectMessage("Always discuss the cluster first.", "Who runs the kubernetes cluster")
	agent.recallForMessage(t.Context(), h, memoryNotes(t.Context(), h), &session.Session{}, framed, slog.Default())

	gate.mu.Lock()
	defer gate.mu.Unlock()
	if len(gate.queries) != 1 || gate.queries[0] != "Who runs the kubernetes cluster" {
		t.Errorf("queries the recall filter was given = %q, want the typed words only", gate.queries)
	}
}
