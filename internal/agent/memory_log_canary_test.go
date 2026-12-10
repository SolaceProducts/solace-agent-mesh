// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

const transcriptCanary = "TRANSCRIPT-CANARY-the-user-said-their-salary-is-1234"

func providerEchoesTheTranscript() *scriptedLLM {
	return &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) {
		return nil, &llm.Error{Message: "bad request: could not process " + transcriptCanary, StatusCode: 400}
	}}
}

func TestADistillFailureNeverLogsTextTheProviderEchoedBack(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	var serviceLogs bytes.Buffer
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.NewJSONHandler(&serviceLogs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	svc := agent.svc.(*mockServices)
	svc.agentMemory = memory
	svc.llmMap[""] = providerEchoesTheTranscript()
	agentLogs := capturedLogs(agent)
	start := time.Now().Add(-2 * time.Hour)
	if err := svc.Sessions().Create(t.Context(), &session.Session{AppName: "test-agent", UserID: "alice", SessionID: "s1", Messages: []session.Message{
		{Role: "user", Content: "My salary is 1234 and I prefer metric units.", Timestamp: start.Add(time.Minute)},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start}); err != nil {
		t.Fatal(err)
	}
	memory.RegisterDistiller("test-agent", agent)

	if _, err := memory.DistillDue(t.Context()); err != nil {
		t.Logf("DistillDue: %v", err)
	}

	for name, logs := range map[string]string{"service": serviceLogs.String(), "agent": agentLogs.String()} {
		if strings.Contains(logs, transcriptCanary) {
			t.Errorf("the %s log carries the text the provider echoed back: %s", name, logs)
		}
	}
	rec := findLog(logRecordsOf(t, &serviceLogs), "agent memory session not distilled")
	if rec == nil || rec["level"] != "WARN" {
		t.Fatalf("no failure line for the session: %s", serviceLogs.String())
	}
	if text, _ := rec["error"].(string); !strings.Contains(text, "extraction") || !strings.Contains(text, "400") {
		t.Errorf("failure reason = %q, want a stable reason that names the step and the provider status", rec["error"])
	}
}

func TestAPreCompactionFailureNeverLogsTextTheProviderEchoedBack(t *testing.T) {
	t.Parallel()
	agent, memory, span, logs := preCompactionAgent(t, providerEchoesTheTranscript())
	touchPreCompaction(t, memory)

	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	if strings.Contains(logs.String(), transcriptCanary) {
		t.Errorf("the log carries the text the provider echoed back: %s", logs.String())
	}
	rec := findLog(logRecordsOf(t, logs), "agent memory not distilled before compaction")
	if rec == nil || rec["level"] != "WARN" {
		t.Fatalf("no failure line: %s", logs.String())
	}
	if text, _ := rec["error"].(string); !strings.Contains(text, "extraction") || !strings.Contains(text, "400") {
		t.Errorf("failure reason = %q, want a stable reason that names the step and the provider status", rec["error"])
	}
}
