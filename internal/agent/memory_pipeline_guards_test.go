// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type scriptedLLM struct {
	calls atomic.Int32
	chat  func(ctx context.Context) (*llm.ChatResponse, error)
}

func (s *scriptedLLM) ChatCompletion(ctx context.Context, _ *llm.ChatRequest) (*llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.calls.Add(1)
	return s.chat(ctx)
}

func (s *scriptedLLM) ChatCompletionStream(context.Context, *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	return nil, errors.New("streaming is not scripted")
}

type scriptedSessions struct {
	session.Store
	get func(ctx context.Context, sessionID string) error
}

func (s scriptedSessions) Get(ctx context.Context, appName, userID, sessionID string) (*session.Session, error) {
	if err := s.get(ctx, sessionID); err != nil {
		return nil, err
	}
	return s.Store.Get(ctx, appName, userID, sessionID)
}

type listFailingStore struct{ agentmemory.Store }

func (listFailingStore) UserSessions(context.Context, agentmemory.SessionQuery) ([]agentmemory.Watermark, error) {
	return nil, errors.New("session list unavailable")
}

func capturedLogs(agent *Agent) *bytes.Buffer {
	logs := &bytes.Buffer{}
	agent.logger = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return logs
}

func logRecordsOf(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func findLog(records []map[string]any, msg string) map[string]any {
	for _, rec := range records {
		if rec["msg"] == msg {
			return rec
		}
	}
	return nil
}

func pastFixture(t *testing.T) (*Agent, *agentmemory.Service, *agentmemory.Handle) {
	t.Helper()
	agent, _, memory := newMemoryTestAgent(t, true)
	seen := time.Now().Add(-time.Hour)
	for _, id := range []string{"one", "two"} {
		seedPastSession(t, agent, memory,
			agentmemory.Watermark{SessionID: id, UserID: "alice", SessionUserID: "alice", LastSeenAt: seen},
			session.Message{Role: "user", Content: "I said something in session " + id, Timestamp: seen})
	}
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
	return agent, memory, h
}

func TestPastConversationsReportWhetherEverySessionWasRead(t *testing.T) {
	t.Parallel()
	t.Run("every session read", func(t *testing.T) {
		t.Parallel()
		agent, _, h := pastFixture(t)
		said, complete := agent.pastConversations(t.Context(), h)
		if !complete || len(said) != 2 {
			t.Errorf("pastConversations = %d passages, complete %v; want both read and complete", len(said), complete)
		}
	})
	t.Run("no handle", func(t *testing.T) {
		t.Parallel()
		agent, _, _ := pastFixture(t)
		if said, complete := agent.pastConversations(t.Context(), nil); said != nil || !complete {
			t.Errorf("pastConversations without a handle = %v, %v; want nothing and complete", said, complete)
		}
	})
	t.Run("one session fails to load", func(t *testing.T) {
		t.Parallel()
		agent, _, h := pastFixture(t)
		svc := agent.svc.(*mockServices)
		svc.sessions = scriptedSessions{Store: svc.sessions, get: func(_ context.Context, id string) error {
			if id == "one" {
				return errors.New("session row unreadable")
			}
			return nil
		}}
		logs := capturedLogs(agent)
		said, complete := agent.pastConversations(t.Context(), h)
		if complete || len(said) != 1 || !strings.Contains(said[0].Text, "session two") {
			t.Errorf("pastConversations = %+v, complete %v; want the readable session and an incomplete flag", said, complete)
		}
		records := logRecordsOf(t, logs)
		if rec := findLog(records, "agent memory past session not loaded"); rec == nil || rec["level"] != "WARN" || rec["sessionID"] != "one" {
			t.Errorf("per-session log = %v; logs: %s", rec, logs.String())
		}
		if rec := findLog(records, "agent memory past sessions skipped"); rec == nil || rec["skipped"] != float64(1) || rec["of"] != float64(2) {
			t.Errorf("summary log = %v; logs: %s", rec, logs.String())
		}
	})
	t.Run("the session list cannot be read", func(t *testing.T) {
		t.Parallel()
		agent, memory, _ := pastFixture(t)
		broken := agentmemory.NewService(listFailingStore{memoryStoreOf(memory)}, slog.New(slog.DiscardHandler))
		h := broken.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
		if said, complete := agent.pastConversations(t.Context(), h); said != nil || complete {
			t.Errorf("pastConversations with an unreadable list = %v, complete %v; want nothing and an incomplete flag", said, complete)
		}
	})
	t.Run("loading takes too long", func(t *testing.T) {
		t.Parallel()
		agent, _, h := pastFixture(t)
		agent.memoryTimeouts.pastConversations = 50 * time.Millisecond
		svc := agent.svc.(*mockServices)
		svc.sessions = scriptedSessions{Store: svc.sessions, get: func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		logs := capturedLogs(agent)
		start := time.Now()
		said, complete := agent.pastConversations(t.Context(), h)
		if complete || len(said) != 0 || time.Since(start) > 5*time.Second {
			t.Errorf("pastConversations that timed out = %d passages, complete %v after %v; want an incomplete answer within the deadline", len(said), complete, time.Since(start))
		}
		records := logRecordsOf(t, logs)
		if rec := findLog(records, "agent memory past session not loaded"); rec != nil {
			t.Errorf("a deadline was logged once per session: %v", rec)
		}
		if rec := findLog(records, "agent memory past sessions skipped"); rec == nil || rec["timedOut"] != true {
			t.Errorf("summary log = %v; want one line saying the deadline cut the read short; logs: %s", rec, logs.String())
		}
	})
}

func TestDistillSessionReportsASessionItCannotLoad(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	svc := agent.svc.(*mockServices)
	svc.sessions = scriptedSessions{Store: svc.sessions, get: func(context.Context, string) error { return errors.New("session store down") }}
	if err := agent.DistillSession(t.Context(), w); err == nil || !strings.Contains(err.Error(), "load session") {
		t.Errorf("DistillSession with an unreadable session = %v, want the load error so an attempt is charged and the session backs off", err)
	}
}

func TestACompletePassMarksTheSessionDistilledAndAPartialOneDoesNot(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	due, err := memory.Watermarks().DueSessions(t.Context(), []string{"test-agent"}, time.Now(), time.Now(), 10)
	if err != nil || len(due) != 0 {
		t.Errorf("sessions due after a complete pass = %d, %v; want none: the pass distilled everything the session held", len(due), err)
	}
}

func preCompactionAgent(t *testing.T, client *scriptedLLM) (*Agent, *agentmemory.Service, []session.Message, *bytes.Buffer) {
	t.Helper()
	agent, _, memory := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	agent.svc.(*mockServices).llmMap[""] = client
	logs := capturedLogs(agent)
	start := time.Now().Add(-2 * time.Hour)
	span := []session.Message{{Role: "user", Content: "Use metric units from now on.", Timestamp: start.Add(time.Minute)}}
	return agent, memory, span, logs
}

func touchPreCompaction(t *testing.T, memory *agentmemory.Service) {
	t.Helper()
	start := time.Now().Add(-2 * time.Hour)
	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start.Add(time.Minute),
	}); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
}

func TestASessionThatWasNeverRecordedIsNotDistilledBeforeCompaction(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) {
		return extractionResponse(addPreferenceProposal), nil
	}}
	agent, memory, span, logs := preCompactionAgent(t, client)
	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	if calls := client.calls.Load(); calls != 0 {
		t.Errorf("model calls for a session no watermark records = %d, want none", calls)
	}
	if view, err := memory.UserMemory(t.Context(), "alice", agentmemory.Config{}); err != nil || len(view.Entries) != 0 {
		t.Errorf("alice's memory = %+v, %v; want no note written for an unrecorded session", view.Entries, err)
	}
	if rec := findLog(logRecordsOf(t, logs), "agent memory session not recorded, so not distilled before compaction"); rec == nil || rec["level"] != "DEBUG" {
		t.Errorf("no Debug line saying why nothing was distilled: %s", logs.String())
	}
}

func TestAPanicInExtractionBeforeCompactionIsRecoveredAndLoggedWithAStackButNoValue(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) { panic("model client exploded with sk-secret-value") }}
	agent, memory, span, logs := preCompactionAgent(t, client)
	touchPreCompaction(t, memory)
	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	rec := findLog(logRecordsOf(t, logs), "agent memory pre-compaction extraction panicked")
	if rec == nil || rec["level"] != "ERROR" || rec["panic"] != "string" || rec["sessionID"] != "s1" || rec["agentName"] != "test-agent" {
		t.Fatalf("panic log = %v; logs: %s", rec, logs.String())
	}
	if stack, _ := rec["stack"].(string); !strings.Contains(stack, "goroutine") {
		t.Errorf("panic log carries no stack: %v", rec)
	}
	if strings.Contains(logs.String(), "sk-secret-value") {
		t.Errorf("the panic value reached the log: %s", logs.String())
	}
}

func TestExtractionBeforeCompactionIsCutOffAtItsTimeout(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(ctx context.Context) (*llm.ChatResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	agent, memory, span, logs := preCompactionAgent(t, client)
	agent.memoryTimeouts.preCompaction = 50 * time.Millisecond
	touchPreCompaction(t, memory)
	start := time.Now()
	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()
	if time.Since(start) > 5*time.Second {
		t.Errorf("the pre-compaction extraction ran for %v: it has its own timeout", time.Since(start))
	}
	if rec := findLog(logRecordsOf(t, logs), "agent memory not distilled before compaction"); rec == nil || rec["level"] != "WARN" {
		t.Errorf("timeout log = %v; logs: %s", rec, logs.String())
	}
}

func TestExtractionBeforeCompactionEndsWithTheAgentsLifetime(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) { return extractionResponse(`{"proposals": []}`), nil }}
	agent, memory, span, _ := preCompactionAgent(t, client)
	touchPreCompaction(t, memory)
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	agent.ctx = stopped
	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()
	if n := client.calls.Load(); n != 0 {
		t.Errorf("extraction calls after the agent stopped = %d, want 0", n)
	}
}

func TestExtractionBeforeCompactionNeedsARecordedSession(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) { return extractionResponse(`{"proposals": []}`), nil }}
	agent, memory, span, logs := preCompactionAgent(t, client)
	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s-unrecorded"}), span, nil)
	agent.wg.Wait()
	if n := client.calls.Load(); n != 0 {
		t.Errorf("extraction calls for a session with no watermark = %d, want 0", n)
	}
	for _, rec := range logRecordsOf(t, logs) {
		if rec["level"] == "WARN" || rec["level"] == "ERROR" {
			t.Errorf("a session that was never recorded logged %v", rec)
		}
	}
}
