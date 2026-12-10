// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	geminiTestModel = "gemini/gemini-4-neon"
	claudeTestModel = "anthropic/claude-sonnet-5-5"
)

var bigLookupText = strings.Repeat("r", 80*kib)

var smallLookupText = strings.Repeat("s", 20*kib)

func registerLookupTool(t *testing.T, agent *Agent, text string) {
	t.Helper()
	if err := agent.Tools().Register(&testBuiltinTool{
		name:        "lookup",
		description: "returns a fixed result",
		params:      &tool.JSONSchema{Type: "object", Properties: map[string]any{}},
		execFn: func(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
			return &tool.Result{Status: tool.StatusSuccess, Message: text}, nil
		},
	}); err != nil {
		t.Fatalf("register the lookup tool: %v", err)
	}
}

func lookupCall(id string) *llm.ChatResponse {
	return &llm.ChatResponse{FinishReason: "tool_calls", ToolCalls: []llm.ToolCall{{ID: id, Name: "lookup", Arguments: `{}`}}}
}

func stubbingLookupTurns(ids ...string) []*llm.ChatResponse {
	var responses []*llm.ChatResponse
	for _, id := range ids {
		responses = append(responses, lookupCall(id), &llm.ChatResponse{Content: "done", FinishReason: "stop"})
	}
	return responses
}

func replayedToolResults(req llm.ChatRequest) []llm.ChatMessage {
	var results []llm.ChatMessage
	for _, m := range req.Messages {
		if m.Role == "tool" {
			results = append(results, m)
		}
	}
	return results
}

func requireClearedResults(t *testing.T, req llm.ChatRequest, raw string, wantCount int, wantCleared ...string) {
	t.Helper()
	results := replayedToolResults(req)
	if len(results) != wantCount {
		t.Fatalf("request replays %d tool results, want %d: %+v", len(results), wantCount, results)
	}
	for _, m := range results {
		cleared := m.Content == stubbedToolResult
		if want := slices.Contains(wantCleared, m.ToolCallID); cleared != want {
			t.Errorf("tool result %s cleared = %v, want %v", m.ToolCallID, cleared, want)
		}
		if !cleared && !strings.Contains(m.Content, raw) {
			t.Errorf("tool result %s replayed as %.80q, want its raw text", m.ToolCallID, m.Content)
		}
	}
}

func requireTaskSucceeded(t *testing.T, taskID string, resp *a2a.Response, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", taskID, err)
	}
	if resp == nil || resp.Error != nil {
		t.Fatalf("%s: response %+v", taskID, resp)
	}
}

func registryWithColdCacheClearing(on bool) *features.Registry {
	r := features.NewRegistry()
	r.Register(features.Definition{Key: features.KeyToolResultClearOnColdCache, Default: on})
	return r
}

func TestHandleTask_ClearsOldResultsOnlyOnceTheHistoryIsLarge(t *testing.T) {
	agent, mock, _ := newTestAgent(stubbingLookupTurns("c1", "c2", "c3", "c4", "c5", "c6")...)
	registerLookupTool(t, agent, bigLookupText)

	props := a2a.UserProperties{ClientID: "u1", UserID: "u1"}
	for _, taskID := range []string{"task-1", "task-2", "task-3", "task-4", "task-5", "task-6"} {
		resp, err := agent.HandleTask(context.Background(), taskID, newUserMessage("query"), props)
		requireTaskSucceeded(t, taskID, resp, err)
	}

	calls := mock.getCalls()
	if len(calls) != 12 {
		t.Fatalf("LLM calls = %d, want 12", len(calls))
	}
	requireClearedResults(t, calls[8], bigLookupText, 4)
	requireClearedResults(t, calls[10], bigLookupText, 5, "c1", "c2")
}

func TestHandleTask_ColdCacheClearingFollowsTheFlag(t *testing.T) {
	cases := []struct {
		name     string
		flag     bool
		strategy string
		want     []string
	}{
		{"with the flag off a cold cache clears nothing", false, "none", nil},
		{"with the flag on and no caching every request is cold", true, "none", []string{"c1"}},
		{"with the flag on and a warm one hour cache nothing is cleared", true, "1h", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent, mock, _ := newTestAgent(stubbingLookupTurns("c1", "c2", "c3", "c4", "c5")...)
			agent.svc.(*mockServices).featureRegistry = registryWithColdCacheClearing(tc.flag)
			agent.cfg.CacheStrategy = tc.strategy
			registerLookupTool(t, agent, smallLookupText)

			props := a2a.UserProperties{ClientID: "u1", UserID: "u1"}
			for _, taskID := range []string{"task-1", "task-2", "task-3", "task-4", "task-5"} {
				resp, err := agent.HandleTask(context.Background(), taskID, newUserMessage("query"), props)
				requireTaskSucceeded(t, taskID, resp, err)
			}

			calls := mock.getCalls()
			if len(calls) != 10 {
				t.Fatalf("LLM calls = %d, want 10", len(calls))
			}
			requireClearedResults(t, calls[8], smallLookupText, 4, tc.want...)
		})
	}
}

type overflowOnNthStreamLLM struct {
	*mockLLM
	failOn int32
	seen   atomic.Int32
}

func (c *overflowOnNthStreamLLM) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	if c.seen.Add(1) == c.failOn {
		return nil, &llm.Error{StatusCode: 400, Message: "prompt is too long: 213456 tokens > 200000 maximum", Provider: "anthropic"}
	}
	return c.mockLLM.ChatCompletionStream(ctx, req)
}

func TestHandleTask_ContextLimitRetryKeepsTheTasksOwnResultInFull(t *testing.T) {
	const overflowingStream = 4
	client := &overflowOnNthStreamLLM{failOn: overflowingStream, mockLLM: newMockLLM(
		lookupCall("c1"),
		&llm.ChatResponse{Content: "done", FinishReason: "stop"},
		lookupCall("c2"),
		&llm.ChatResponse{Content: "summary", FinishReason: "stop"},
		&llm.ChatResponse{Content: "done again", FinishReason: "stop"},
	)}
	agent := New(AgentConfig{Name: "test-agent", Model: claudeTestModel, Namespace: "test-ns", MaxLLMCalls: 6, CacheStrategy: "1h"})
	agent.cfg.AutoSummarization = &CompactionConfig{Enabled: true, CompactionPercentage: 0.5}
	svc := newMockServices(client, newMemSessionStore())
	agent.svc = svc
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	registerLookupTool(t, agent, bigLookupText)

	props := a2a.UserProperties{ClientID: "u1", UserID: "u1"}
	for _, taskID := range []string{"task-1", "task-2"} {
		resp, err := agent.HandleTask(t.Context(), taskID, newUserMessage("query"), props)
		requireTaskSucceeded(t, taskID, resp, err)
	}

	if got := client.seen.Load(); got <= overflowingStream {
		t.Fatalf("stream calls = %d, so the overflow on call %d never led to a retry", got, overflowingStream)
	}
	calls := client.getCalls()
	retried := calls[len(calls)-1]
	if results := replayedToolResults(retried); len(results) != 1 || results[0].ToolCallID != "c2" {
		t.Fatalf("the retried request replays %+v, want only the task's own result c2: turn 1 is folded into the summary", results)
	}
	requireClearedResults(t, retried, bigLookupText, 1)
}

func TestHandleTask_ContextLimitRetryClearsTheTasksOwnOlderResultsBelowTheTrigger(t *testing.T) {
	const overflowingStream = 7
	client := &overflowOnNthStreamLLM{failOn: overflowingStream, mockLLM: newMockLLM(
		lookupCall("c0"),
		&llm.ChatResponse{Content: "done", FinishReason: "stop"},
		lookupCall("c1"), lookupCall("c2"), lookupCall("c3"), lookupCall("c4"),
		&llm.ChatResponse{Content: "summary", FinishReason: "stop"},
		&llm.ChatResponse{Content: "done again", FinishReason: "stop"},
	)}
	agent := New(AgentConfig{Name: "test-agent", Model: claudeTestModel, Namespace: "test-ns", MaxLLMCalls: 10, CacheStrategy: "1h"})
	agent.cfg.AutoSummarization = &CompactionConfig{Enabled: true, CompactionPercentage: 0.5}
	svc := newMockServices(client, newMemSessionStore())
	agent.svc = svc
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	registerLookupTool(t, agent, smallLookupText)

	props := a2a.UserProperties{ClientID: "u1", UserID: "u1"}
	for _, taskID := range []string{"task-1", "task-2"} {
		resp, err := agent.HandleTask(t.Context(), taskID, newUserMessage("query"), props)
		requireTaskSucceeded(t, taskID, resp, err)
	}

	if got := client.seen.Load(); got <= overflowingStream {
		t.Fatalf("stream calls = %d, so the overflow on call %d never led to a retry", got, overflowingStream)
	}
	calls := client.getCalls()
	var cleared, full []string
	for _, m := range replayedToolResults(calls[len(calls)-1]) {
		if isToolResultNote(m.Content) {
			cleared = append(cleared, m.ToolCallID)
		} else if strings.Contains(m.Content, smallLookupText) {
			full = append(full, m.ToolCallID)
		}
	}
	if !slices.Equal(cleared, []string{"c1"}) || !slices.Equal(full, []string{"c2", "c3", "c4"}) {
		t.Errorf("the retried request cleared %v and kept %v in full, want c1 cleared and c2, c3, c4 in full: the retry clears every result outside the three newest even when the request is under the trigger", cleared, full)
	}
}

func TestAdoptedTaskPromptClearsEarlierResultsOnceTheHistoryIsLarge(t *testing.T) {
	store := session.NewMemoryStore()
	agent, _, _ := replicaOf(t, store, "adopter")
	state := pausedOnPeerCall(t, store, "task-adopted", "sub-adopted")
	var earlier []session.Message
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5", "e6"} {
		earlier = append(earlier,
			session.Message{Role: "user", Content: "look it up " + id, TaskID: "task-" + id},
			session.Message{Role: "assistant", ToolCalls: []session.ToolCall{{ID: id, Name: "lookup", Arguments: "{}"}}, TaskID: "task-" + id},
			session.Message{Role: "tool", Content: bigLookupText, ToolCallResult: session.ToolCallResult{ToolCallID: id, ToolName: "lookup"}, TaskID: "task-" + id},
			session.Message{Role: "assistant", Content: "found them", TaskID: "task-" + id},
		)
	}
	if err := store.AppendMessages(t.Context(), "test-agent", state.UserProps.UserID, state.EffectiveSessionID, earlier); err != nil {
		t.Fatalf("store earlier turns: %v", err)
	}
	storeOwnRows(t, store, state,
		session.Message{Role: "user", Content: "delegate this"},
		session.Message{Role: "assistant", ToolCalls: []session.ToolCall{{ID: "tc-1", Name: "peer_agent"}}},
	)
	adopted, rc := adoptedForRebuild(t, agent, store, state)

	agent.rebuildAdoptedPrompt(t.Context(), adopted, rc)

	requireClearedResults(t, llm.ChatRequest{Messages: adopted.Messages}, bigLookupText, 6, "e1", "e2", "e3")
}

func TestAgentStubBatchBytesFollowsTheAgentsConfiguredModel(t *testing.T) {
	geminiBatch := llm.ToolResultStubBatchBytes("gemini", "")
	tests := []struct {
		configured string
		bare       string
		want       int
	}{
		{"google/acme-tuned", "acme-tuned", geminiBatch},
		{"openai/gemini-3-flash-preview", "gemini-3-flash-preview", geminiBatch},
		{"vertex_ai/gemini-3.6-flash", "gemini-3.6-flash", geminiBatch},
		{"anthropic/claude-sonnet-5-5", "claude-sonnet-5-5", 0},
		{"openai/acme-router", "acme-router", 0},
	}
	for _, tc := range tests {
		agent := New(AgentConfig{Name: "test-agent", Model: tc.bare, OriginalModel: tc.configured})
		if got := agent.taskStubPolicy(t.Context(), nil).batchBytes; got != tc.want {
			t.Errorf("agent configured with %q: batch %d bytes, want %d", tc.configured, got, tc.want)
		}
	}
}

func TestAgentStubBatchBytesFollowsTheModelBoundToItsAlias(t *testing.T) {
	geminiBatch := llm.ToolResultStubBatchBytes("gemini", "")
	reg := newBindingsRegistryForTest(t, nil)
	for alias, model := range map[string]string{"gemini-alias": "google/acme-tuned", "claude-alias": claudeTestModel} {
		if err := reg.UpsertModel(t.Context(), alias, map[string]any{"id": alias + "-v1", "model": model}); err != nil {
			t.Fatalf("UpsertModel %s: %v", alias, err)
		}
	}
	bound := unreadableBindings{reg, map[string]error{"down-alias": errors.New("platform unreachable")}}
	for alias, want := range map[string]int{"gemini-alias": geminiBatch, "claude-alias": 0, "down-alias": 0} {
		t.Run(alias, func(t *testing.T) {
			agent := New(AgentConfig{Name: "test-agent", ModelAlias: alias})
			svc := newMockServices(newMockLLM(), newMemSessionStore())
			svc.bindings = bound
			if err := agent.Init(t.Context(), nil, svc); err != nil {
				t.Fatalf("Init: %v", err)
			}
			if got := agent.taskStubPolicy(t.Context(), nil).batchBytes; got != want {
				t.Errorf("agent bound to %s: batch %d bytes, want %d", alias, got, want)
			}
		})
	}
}

func TestStubPolicyFollowsTheFlagAndTheEffectiveCacheStrategy(t *testing.T) {
	cases := []struct {
		name     string
		flag     bool
		agent    string
		override string
		want     stubPolicy
	}{
		{"with the flag off the policy carries only the batch", false, "5m", "", stubPolicy{}},
		{"no strategy means every request is cold", true, "", "", stubPolicy{clearOnColdCache: true}},
		{"none means every request is cold", true, "none", "", stubPolicy{clearOnColdCache: true}},
		{"5m", true, "5m", "", stubPolicy{clearOnColdCache: true, cacheTTL: 5 * time.Minute}},
		{"1h", true, "1h", "", stubPolicy{clearOnColdCache: true, cacheTTL: time.Hour}},
		{"the task override wins over the agent", true, "5m", "1h", stubPolicy{clearOnColdCache: true, cacheTTL: time.Hour}},
		{"an override of none wins over the agent", true, "1h", "none", stubPolicy{clearOnColdCache: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			agent := New(AgentConfig{Name: "test-agent", Model: claudeTestModel, CacheStrategy: tc.agent})
			svc := newMockServices(newMockLLM(), newMemSessionStore())
			svc.featureRegistry = registryWithColdCacheClearing(tc.flag)
			agent.svc = svc
			agent.clock = func() time.Time { return now }
			if tc.want.clearOnColdCache {
				tc.want.now = now
			}
			tc.want.refsUnreadable = true

			got := agent.taskStubPolicy(t.Context(), &TaskExecutionState{OverrideCacheStrategy: tc.override})

			if got != tc.want {
				t.Errorf("policy = %+v, want %+v", got, tc.want)
			}
		})
	}
}
