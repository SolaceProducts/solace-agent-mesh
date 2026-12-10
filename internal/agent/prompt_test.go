// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestPromptBuilderEmpty(t *testing.T) {
	pb := NewPromptBuilder()
	if pb.Build() != "" {
		t.Errorf("empty builder should produce empty string")
	}
}

func TestPromptBuilderInstruction(t *testing.T) {
	pb := NewPromptBuilder()
	pb.AddInstruction("You are a helpful assistant.")
	result := pb.Build()

	if !strings.Contains(result, "You are a helpful assistant.") {
		t.Errorf("missing instruction in prompt: %s", result)
	}
	if !strings.Contains(result, "## Instructions") {
		t.Errorf("missing section header: %s", result)
	}
}

func TestPromptBuilderSkipsEmpty(t *testing.T) {
	pb := NewPromptBuilder()
	pb.AddInstruction("")
	pb.AddGlobalInstruction("")
	pb.AddContext("Test", "")
	if pb.Build() != "" {
		t.Errorf("should skip empty sections")
	}
}

func TestPromptBuilderMultipleSections(t *testing.T) {
	pb := NewPromptBuilder()
	pb.AddInstruction("You are a search agent.")
	pb.AddGlobalInstruction("Always be concise.")
	pb.AddContext("Current Time", "2024-01-01T00:00:00Z")

	result := pb.Build()
	if !strings.Contains(result, "## Instructions") {
		t.Error("missing Instructions section")
	}
	if !strings.Contains(result, "## Global Instructions") {
		t.Error("missing Global Instructions section")
	}
	if !strings.Contains(result, "## Current Time") {
		t.Error("missing Current Time section")
	}

	iIdx := strings.Index(result, "## Instructions")
	gIdx := strings.Index(result, "## Global Instructions")
	if iIdx >= gIdx {
		t.Error("Instructions should appear before Global Instructions")
	}
}

const largeTableRule = "table of more than 20 rows"

func TestLargeTableRuleNeedsArtifactContentTemplatesAndADisplayingGateway(t *testing.T) {
	cases := []struct {
		name                   string
		includeArtifactContent bool
		templatesEnabled       bool
		displaysTemplates      bool
		want                   bool
	}{
		{"artifact content, templates and display on", true, true, true, true},
		{"templates disabled", true, false, true, false},
		{"artifact content off", false, true, true, false},
		{"root gateway does not display templates", true, true, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agent, _, _ := newTestAgent()
			agent.cfg.EnableEmbedResolution = new(true)
			agent.cfg.EnableTemplateInstructions = new(c.templatesEnabled)
			agent.cfg.EnableArtifactContentInstruction = new(c.includeArtifactContent)
			prompt := agent.buildSystemPrompt(t.Context(), nil, gatewayContext{DisplaysTemplates: c.displaysTemplates}, promptSkillState{}, false)
			if got := strings.Contains(prompt, largeTableRule); got != c.want {
				t.Errorf("large-table rule present = %v, want %v", got, c.want)
			}
		})
	}
}

func TestLargeTableRulePointsAtTemplatesAndNamesTools(t *testing.T) {
	_, rule, found := strings.Cut(embedsGuide(true, true), largeTableRule)
	if !found {
		t.Fatal("large-table rule missing")
	}
	for _, want := range []string{BlockPrefixTemplateLiquid, "`query_data_with_sql`", "`execute_python_code`"} {
		if !strings.Contains(rule, want) {
			t.Errorf("large-table rule does not mention %q", want)
		}
	}
}

func TestSetupTaskPromptCarriesLargeTableRuleOnlyWhereTemplatesDisplay(t *testing.T) {
	for _, displays := range []bool{true, false} {
		t.Run(fmt.Sprintf("displays=%v", displays), func(t *testing.T) {
			agent, _, _ := newTestAgent()
			agent.cfg.EnableEmbedResolution = new(true)
			agent.cfg.EnableTemplateInstructions = new(true)
			agent.cfg.EnableArtifactContentInstruction = new(true)
			msg := newUserMessage("hi")
			if displays {
				msg.Metadata = map[string]any{a2a.MetadataDisplaysTemplateSignals: true}
			}

			state, _, earlyResp, err := agent.setupTask(t.Context(), "task-1", msg, a2a.UserProperties{UserID: "alice"}, taskDelivery{})
			if err != nil || earlyResp != nil {
				t.Fatalf("setupTask: err=%v earlyResp=%+v", err, earlyResp)
			}
			if len(state.Messages) == 0 || state.Messages[0].Role != "system" {
				t.Fatalf("first message is not the system prompt: %+v", state.Messages)
			}
			if got := strings.Contains(state.Messages[0].Content, largeTableRule); got != displays {
				t.Errorf("large-table rule present = %v, want %v", got, displays)
			}
		})
	}
}

func buildSystemPromptOnce(t *testing.T) string {
	t.Helper()
	a := New(AgentConfig{Name: "prefix-agent", Model: "test-model", Namespace: "test-ns", MaxLLMCalls: 3})
	svc := newMockServices(newMockLLM(), newMemSessionStore())
	a.svc = svc
	if err := a.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	for _, n := range []string{"zeta", "alpha", "mike", "kilo", "echo", "tango"} {
		if err := a.tools.Register(&testBuiltinTool{
			name:         n,
			description:  "test tool " + n,
			instructions: "Use " + n + " only when appropriate.",
		}); err != nil {
			t.Fatalf("Register(%s): %v", n, err)
		}
	}
	return a.buildSystemPrompt(context.Background(), nil, gatewayContext{}, promptSkillState{}, false)
}

func TestSystemPromptStableAcrossBuilds(t *testing.T) {
	ref := buildSystemPromptOnce(t)
	for i := range 200 {
		got := buildSystemPromptOnce(t)
		if got != ref {
			j := 0
			for j < len(ref) && j < len(got) && ref[j] == got[j] {
				j++
			}
			lo := max(0, j-60)
			t.Fatalf("system prompt diverged across independent builds (iteration %d, byte %d):\n ref: %q\n got: %q",
				i, j, ref[lo:min(len(ref), j+80)], got[lo:min(len(got), j+80)])
		}
	}
}

func TestResumeTaskExecutionPromptCarriesLargeTableRuleOnlyWhereTemplatesDisplay(t *testing.T) {
	for _, displays := range []bool{true, false} {
		t.Run(fmt.Sprintf("displays=%v", displays), func(t *testing.T) {
			agent, mock, store := newTestAgent(&llm.ChatResponse{Content: "done", FinishReason: "stop"})
			agent.cfg.EnableEmbedResolution = new(true)
			agent.cfg.EnableTemplateInstructions = new(true)
			agent.cfg.EnableArtifactContentInstruction = new(true)
			agent.runCtx = t.Context()
			if err := store.Create(t.Context(), &session.Session{AppName: agent.cfg.Name, UserID: "alice", SessionID: "s-resume", ContextID: "s-resume"}); err != nil {
				t.Fatal(err)
			}
			state := newTestTaskState(agent)
			state.TaskID = "task-resume"
			state.EffectiveSessionID = "s-resume"
			state.UserProps.UserID = "alice"
			state.DisplaysTemplateSignals = displays
			state.PausedAssistantMsg = assistantMsgWithOneToolCall("call-r1", "peer", `{}`)
			state.SyncResults[0] = tool.OK("peer answered")
			state.Messages = []llm.ChatMessage{{Role: "system", Content: "stale"}, {Role: "user", Content: "ask peer"}, state.PausedAssistantMsg}
			agent.pausedTasks.Store(state)

			agent.resumeTaskExecution(state)

			calls := mock.getCalls()
			if len(calls) == 0 {
				t.Fatal("the resumed task made no LLM call")
			}
			system := calls[0].Messages[0]
			if system.Role != "system" {
				t.Fatalf("first message of the LLM request is %q, want the system prompt", system.Role)
			}
			if got := strings.Contains(system.Content, largeTableRule); got != displays {
				t.Errorf("large-table rule present = %v, want %v", got, displays)
			}
		})
	}
}

func TestShapeToolsKeepsEveryToolAndPeerFiles(t *testing.T) {
	defs := []llm.ToolDefinition{
		{Name: "unload_skill"}, {Name: "list_skill_resources"},
		{Name: "peer_finance", Parameters: map[string]any{"type": "object", "properties": map[string]any{"task_description": map[string]any{}}}},
	}

	got := shapeTools(slices.Clone(defs))

	if len(got) != 3 {
		t.Fatalf("tools = %v, want all three", got)
	}
	props, _ := got[2].Parameters["properties"].(map[string]any)
	if props["task_description"] == nil || props["artifacts"] == nil {
		t.Errorf("peer tool parameters = %v, want task_description and artifacts", got[2].Parameters)
	}
}

var testStubBatchBytes = llm.ToolResultStubBatchBytes("gemini", "")

const (
	kib                  = 1024
	restorableTestBytes  = 200 * kib
	restorableTestFile   = "tool_result_0123456789ab.json"
	restorableTestPrefix = "a"
	triggerBytes         = (stubTriggerTokens - stubNextResultMargin) * 4
	clearStepBytes       = 80_000
)

func toolTurn(id string, size int) []llm.ChatMessage {
	return []llm.ChatMessage{
		{Role: "user", Content: "q " + id},
		{Role: "tool", Content: strings.Repeat("r", size), ContentBlocks: []llm.ContentBlock{{Type: "text"}}, ToolCallID: id, WithheldBytes: 99},
		{Role: "assistant", Content: "answer " + id},
	}
}

func keptResults() []llm.ChatMessage {
	return slices.Concat(toolTurn("kept1", 10), toolTurn("kept2", 10), toolTurn("kept3", 10))
}

func padTurn() []llm.ChatMessage {
	return []llm.ChatMessage{{Role: "user", Content: strings.Repeat("p", triggerBytes)}, {Role: "assistant", Content: "ok"}}
}

func triggeredHistory(sizes ...int) []llm.ChatMessage {
	history := padTurn()
	for i, size := range sizes {
		history = slices.Concat(history, toolTurn(fmt.Sprintf("c%d", i), size))
	}
	return slices.Concat(history, keptResults())
}

func namedToolTurn(id, toolName, content string, ref *llm.ResultArtifactRef) []llm.ChatMessage {
	return []llm.ChatMessage{
		{Role: "user", Content: "q " + id},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: id, Name: toolName, Arguments: `{"x":1}`}}},
		{Role: "tool", Content: content, ToolCallID: id, ResultArtifact: ref},
		{Role: "assistant", Content: "answer " + id},
	}
}

func restorableContent() string {
	return restorableTestPrefix + strings.Repeat("é", restorableTestBytes/2)
}

func restorableRef(content string) *llm.ResultArtifactRef {
	return &llm.ResultArtifactRef{Filename: restorableTestFile, Version: 2, Bytes: int64(len(content))}
}

func stubbedIDs(history []llm.ChatMessage) []string {
	var ids []string
	for _, m := range history {
		if m.Role == "tool" && m.Content == stubbedToolResult {
			ids = append(ids, m.ToolCallID)
		}
	}
	return ids
}

func requireOnlyToolOutputChanged(t *testing.T, before, after []llm.ChatMessage) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("history has %d messages after stubbing, want %d", len(after), len(before))
	}
	for i := range before {
		if before[i].Role == "tool" {
			if after[i].ToolCallID != before[i].ToolCallID {
				t.Errorf("message %d lost its call id: %+v", i, after[i])
			}
			continue
		}
		if !reflect.DeepEqual(before[i], after[i]) {
			t.Errorf("message %d changed from %+v to %+v, want only tool output to change", i, before[i], after[i])
		}
	}
}

func TestStubToolResultsWaitsForALargeHistory(t *testing.T) {
	withOldResult := func(size int) []llm.ChatMessage {
		return slices.Concat(
			[]llm.ChatMessage{{Role: "user", Content: "q c0"}, {Role: "tool", Content: strings.Repeat("r", size), ToolCallID: "c0"}, {Role: "assistant", Content: "answer c0"}},
			keptResults(),
		)
	}
	fixedBytes := int(promptTextBytes(withOldResult(0)))
	cases := []struct {
		name string
		size int
		want []string
	}{
		{"one byte under 100,000 estimated tokens clears nothing", triggerBytes - fixedBytes - 1, nil},
		{"exactly 100,000 estimated tokens clears", triggerBytes - fixedBytes, []string{"c0"}},
		{"a small history clears nothing", 3 * kib, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stubToolResults(withOldResult(tc.size), stubPolicy{})

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestStubToolResultsNeverClearsTheThreeMostRecentResults(t *testing.T) {
	cases := []struct {
		name  string
		sizes []int
		want  []string
	}{
		{"three results are all kept", []int{200 * kib, 200 * kib, 200 * kib}, nil},
		{"the fourth from the end is the newest one cleared", []int{200 * kib, 200 * kib, 200 * kib, 200 * kib}, []string{"c0"}},
		{"six results clear only the three oldest", []int{100 * kib, 100 * kib, 100 * kib, 100 * kib, 100 * kib, 100 * kib}, []string{"c0", "c1", "c2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var history []llm.ChatMessage
			for i, size := range tc.sizes {
				history = slices.Concat(history, toolTurn(fmt.Sprintf("c%d", i), size))
			}

			got := stubToolResults(history, stubPolicy{})

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
			requireOnlyToolOutputChanged(t, history, got)
		})
	}
}

func TestStubToolResultsKeepsBookedBytesOfWhatItKeepsAndBooksWhatTheNoteKeepsOut(t *testing.T) {
	history := slices.Concat(toolTurn("c0", 200*kib), toolTurn("c1", 200*kib), toolTurn("c2", 200*kib), toolTurn("c3", 200*kib))

	got := stubToolResults(history, stubPolicy{})

	for i, m := range got {
		if m.Role != "tool" {
			continue
		}
		want, wantBlocks := int64(99), 1
		if m.Content == stubbedToolResult {
			want, wantBlocks = 99+int64(len(history[i].Content))-placeholderBytes, 0
		}
		if m.WithheldBytes != want || len(m.ContentBlocks) != wantBlocks {
			t.Errorf("result %s books %d withheld bytes with %d blocks, want %d with %d", m.ToolCallID, m.WithheldBytes, len(m.ContentBlocks), want, wantBlocks)
		}
	}
	if history[1].Content != strings.Repeat("r", 200*kib) {
		t.Error("the input history must not change")
	}
}

func TestStubToolResultsStepEdges(t *testing.T) {
	cases := []struct {
		name  string
		sizes []int
		batch int
		want  []string
	}{
		{"results under one step clear nothing", []int{40_000, 39_999}, 0, nil},
		{"exactly one step clears every result starting inside it", []int{40_000, 40_000}, 0, []string{"c0", "c1"}},
		{"a result starting past the boundary stays", []int{50_000, 50_000, 50_000}, 0, []string{"c0", "c1"}},
		{"a single result of at least a step is cleared", []int{100_000}, 0, []string{"c0"}},
		{"results under the minimum are never counted or cleared", []int{stubMinResultBytes - 1, 100_000}, 0, []string{"c1"}},
		{"a result of exactly the minimum counts", []int{stubMinResultBytes, 100_000}, 0, []string{"c0", "c1"}},
		{"the Gemini batch is smaller than a step and changes nothing", []int{50_000, 50_000, 50_000}, testStubBatchBytes, []string{"c0", "c1"}},
		{"a batch larger than a step widens it", []int{50_000, 50_000, 50_000}, 160_000, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			history := triggeredHistory(tc.sizes...)

			got := stubToolResults(history, stubPolicy{batchBytes: tc.batch})

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestStubToolResultsOnlyGrowsBetweenStepBoundaries(t *testing.T) {
	const turns = 30
	const resultSize = 10 * kib
	var history, previous []llm.ChatMessage
	rewrites := 0
	for turn := range turns {
		earlier := len(history)
		history = slices.Concat(history, toolTurn(fmt.Sprintf("c%d", turn), resultSize))
		got := stubToolResults(slices.Concat(padTurn(), history, keptResults()), stubPolicy{})
		if previous != nil {
			for _, id := range stubbedIDs(previous) {
				if !slices.Contains(stubbedIDs(got), id) {
					t.Fatalf("turn %d un-clears %s, which an earlier turn already cleared", turn, id)
				}
			}
			offset := len(padTurn())
			if !slices.EqualFunc(previous[offset:offset+earlier], got[offset:offset+earlier], func(a, b llm.ChatMessage) bool { return a.Content == b.Content }) {
				rewrites++
			}
		}
		previous = got
	}
	if maxRewrites := turns * resultSize / clearStepBytes; rewrites == 0 || rewrites > maxRewrites {
		t.Errorf("earlier history changed on %d of %d turns, want between 1 and %d: once per step of results", rewrites, turns, maxRewrites)
	}
}

func TestStubToolResultsLeavesAReferenceToTheSavedResult(t *testing.T) {
	content := restorableContent()
	history := slices.Concat(padTurn(), namedToolTurn("c0", "lookup", content, restorableRef(content)), keptResults())
	at := len(padTurn()) + 2
	want := "[The result of lookup (204801 bytes) is left out to save space. It was saved as artifact \"tool_result_0123456789ab.json\" version 2; read it with load_artifact, or search it with artifact_grep if available, and call lookup again only if the user asks for current data. It began: aééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééééé]"

	first := stubToolResults(history, stubPolicy{})
	second := stubToolResults(history, stubPolicy{})

	if first[at].Content != want {
		t.Errorf("reference =\n%s\nwant\n%s", first[at].Content, want)
	}
	if second[at].Content != first[at].Content {
		t.Error("the same history must clear to the same bytes every request, or the prompt cache misses")
	}
	if history[at].Content != content {
		t.Error("the input history must not change")
	}
	requireOnlyToolOutputChanged(t, history, first)
}

func TestStubToolResultsWithoutASavedResult(t *testing.T) {
	big := strings.Repeat("r", restorableTestBytes)
	cases := []struct {
		name string
		turn []llm.ChatMessage
		want string
	}{
		{"a tool with no saved copy gets the plain note", namedToolTurn("c0", "lookup", big, nil), stubbedToolResult},
		{"a result whose call is not in the history gets the plain note", toolTurn("c0", restorableTestBytes), stubbedToolResult},
		{
			"load_artifact says the same read can be repeated", namedToolTurn("c0", "load_artifact", big, nil),
			"[The output of load_artifact is left out to save space. It reads from a saved artifact, so repeat the same call if you need it again.]",
		},
		{
			"artifact_grep says the same read can be repeated", namedToolTurn("c0", "artifact_grep", big, nil),
			"[The output of artifact_grep is left out to save space. It reads from a saved artifact, so repeat the same call if you need it again.]",
		},
		{
			"query_data_with_sql says the same read can be repeated", namedToolTurn("c0", "query_data_with_sql", big, nil),
			"[The output of query_data_with_sql is left out to save space. It reads from a saved artifact, so repeat the same call if you need it again.]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stubToolResults(slices.Concat(padTurn(), tc.turn, keptResults()), stubPolicy{})

			for _, m := range got {
				if m.ToolCallID == "c0" && m.Content != tc.want {
					t.Errorf("result replayed as %q, want %q", m.Content, tc.want)
				}
			}
		})
	}
}

func TestBuildMessagesReplaysASavedResultAsAReference(t *testing.T) {
	agent, _, _ := newTestAgent()
	content := restorableContent()
	rows := llmMessagesToSessionMessages(slices.Concat(
		padTurn(), namedToolTurn("c0", "lookup", content, restorableRef(content)), keptResults(),
	), "task-1")
	sess := &session.Session{SessionID: "sess", Messages: rows}

	messages, _ := agent.buildMessages(context.Background(), nil, sess, "next", gatewayContext{})

	var replayed string
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID == "c0" {
			replayed = m.Content
		}
	}
	for _, want := range []string{"The result of lookup", `artifact "tool_result_0123456789ab.json" version 2`, "call lookup again only if the user asks for current data"} {
		if !strings.Contains(replayed, want) {
			t.Errorf("replayed result %q lacks %q", replayed, want)
		}
	}
}

func TestWorkflowNodeReminderNamesTheExactPrefix(t *testing.T) {
	text := workflowNodeReminder("check", "Stockout Sweep", "wf_out.json", nil)
	for _, want := range []string{BlockPrefixSaveArtifact, `filename="wf_out.json"`, "none"} {
		if !strings.Contains(text, want) {
			t.Errorf("workflow instructions missing %q:\n%s", want, text)
		}
	}
}

func TestPromptWithEmbedsOnTeachesTheChatEmbeds(t *testing.T) {
	cfg := deployedTestConfig(AgentConfig{Name: "nw-agent", SystemPrompt: "Base.", Model: "test-model"})
	on := true
	cfg.EnableEmbedResolution = &on
	ag := New(cfg)

	got := ag.buildSystemPrompt(t.Context(), nil, gatewayContext{}, promptSkillState{}, false)

	for _, want := range []string{"## Embeds", EmbedOpen + "math:", EmbedOpen + "datetime:", EmbedOpen + "status_update:"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt with embeds on missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Using Dynamic Embeds") {
		t.Error("the prompt must not carry the full embed guide")
	}
}

var coldTestStart = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

func timedTurn(id string, size int, at time.Time) []llm.ChatMessage {
	turn := toolTurn(id, size)
	for i := range turn {
		turn[i].Timestamp = at
	}
	return turn
}

func timedHistory(sizes []int, gaps []time.Duration) []llm.ChatMessage {
	var history []llm.ChatMessage
	at := coldTestStart
	for i, size := range sizes {
		if i > 0 {
			at = at.Add(gaps[i-1])
		}
		history = slices.Concat(history, timedTurn(fmt.Sprintf("c%d", i), size, at))
	}
	return history
}

func evenGaps(n int, gap time.Duration) []time.Duration {
	gaps := make([]time.Duration, n)
	for i := range gaps {
		gaps[i] = gap
	}
	return gaps
}

func lastStamp(history []llm.ChatMessage) time.Time {
	return history[len(history)-1].Timestamp
}

func TestStubToolResultsClearsAtColdStartsOnlyWithTheFlag(t *testing.T) {
	const ttl = 5 * time.Minute
	oneMinute := evenGaps(4, time.Minute)
	coldBeforeLast := []time.Duration{time.Minute, time.Minute, time.Minute, 10 * time.Minute}
	sizes := []int{30 * kib, 30 * kib, 30 * kib, 30 * kib, 30 * kib}
	cases := []struct {
		name  string
		flag  bool
		sizes []int
		gaps  []time.Duration
		ttl   time.Duration
		idle  time.Duration
		want  []string
	}{
		{"a warm request clears nothing", true, sizes, oneMinute, ttl, time.Minute, nil},
		{"a cold current request clears everything outside the three newest results", true, sizes, oneMinute, ttl, ttl + time.Second, []string{"c0", "c1"}},
		{"the same cold request clears nothing with the flag off", false, sizes, oneMinute, ttl, ttl + time.Second, nil},
		{"a gap of exactly the TTL is still warm", true, sizes, oneMinute, ttl, ttl, nil},
		{"a cold request inside the history clears what precedes the three results before it", true, sizes, coldBeforeLast, ttl, time.Minute, []string{"c0"}},
		{"a TTL of zero makes every request cold", true, sizes, oneMinute, 0, time.Second, []string{"c0", "c1"}},
		{"a one hour TTL keeps a ten minute gap warm", true, sizes, evenGaps(4, 10*time.Minute), time.Hour, 10 * time.Minute, nil},
		{"a one hour TTL goes cold after two hours", true, sizes, evenGaps(4, 10*time.Minute), time.Hour, 2 * time.Hour, []string{"c0", "c1"}},
		{
			"results under the minimum are never cleared", true,
			[]int{stubMinResultBytes - 1, 30 * kib, 30 * kib, 30 * kib, 30 * kib}, oneMinute, ttl, time.Hour, []string{"c1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			history := timedHistory(tc.sizes, tc.gaps)

			got := stubToolResults(history, stubPolicy{clearOnColdCache: tc.flag, cacheTTL: tc.ttl, now: lastStamp(history).Add(tc.idle)})

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestStubToolResultsNeverTreatsMissingTimestampsAsCold(t *testing.T) {
	stamped := timedHistory([]int{30 * kib, 30 * kib, 30 * kib, 30 * kib, 30 * kib}, evenGaps(4, time.Minute))
	unstamped := slices.Concat(toolTurn("c0", 30*kib), toolTurn("c1", 30*kib), toolTurn("c2", 30*kib), toolTurn("c3", 30*kib), toolTurn("c4", 30*kib))
	cases := []struct {
		name    string
		history []llm.ChatMessage
		policy  stubPolicy
	}{
		{"history without timestamps and a TTL of zero", unstamped, stubPolicy{clearOnColdCache: true, now: coldTestStart.Add(24 * time.Hour)}},
		{"history without timestamps and a warm TTL", unstamped, stubPolicy{clearOnColdCache: true, cacheTTL: time.Minute, now: coldTestStart.Add(24 * time.Hour)}},
		{"stamped history and a policy without a clock under a warm TTL", stamped, stubPolicy{clearOnColdCache: true, cacheTTL: time.Hour}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if ids := stubbedIDs(stubToolResults(tc.history, tc.policy)); len(ids) != 0 {
				t.Errorf("cleared %v, want none", ids)
			}
		})
	}
}

func TestStubToolResultsWarmRequestsAfterAColdOneReplayTheSameHistory(t *testing.T) {
	const ttl = 5 * time.Minute
	gaps := []time.Duration{time.Minute, time.Minute, time.Minute, 10 * time.Minute, time.Minute, time.Minute}
	sizes := []int{30 * kib, 30 * kib, 30 * kib, 30 * kib, 30 * kib, 30 * kib, 30 * kib}
	full := timedHistory(sizes, gaps)
	var previous []llm.ChatMessage
	for turns := 5; turns <= len(sizes); turns++ {
		history := full[:turns*3]
		got := stubToolResults(history, stubPolicy{clearOnColdCache: true, cacheTTL: ttl, now: lastStamp(history).Add(time.Minute)})
		cleared := stubbedIDs(got)
		if !slices.Equal(cleared, []string{"c0"}) {
			t.Fatalf("with %d requests the warm request cleared %v, want only c0, the result before the three results ahead of the cold start", turns, cleared)
		}
		if previous != nil && !slices.EqualFunc(previous, got[:len(previous)], func(a, b llm.ChatMessage) bool { return a.Content == b.Content }) {
			t.Fatalf("with %d requests the earlier history changed bytes, which would miss the prompt cache", turns)
		}
		previous = got
	}
}

func TestStubToolResultsColdClearingAddsToTheSizeTrigger(t *testing.T) {
	gaps := []time.Duration{time.Minute, time.Minute, time.Minute, 10 * time.Minute, time.Minute, time.Minute}
	history := timedHistory([]int{150_000, 150_000, 150_000, 20_000, 20_000, 20_000, 10}, gaps)
	now := lastStamp(history).Add(time.Minute)
	cases := []struct {
		name string
		flag bool
		want []string
	}{
		{"with the flag off only the size trigger clears", false, []string{"c0", "c1", "c2"}},
		{"with the flag on the cold start also clears what the size trigger kept", true, []string{"c0", "c1", "c2", "c3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stubToolResults(history, stubPolicy{clearOnColdCache: tc.flag, cacheTTL: 5 * time.Minute, now: now})

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
		})
	}
}

func TestBuildMessagesClearsAtAColdStartUsingTheStoredTimestamps(t *testing.T) {
	agent, _, _ := newTestAgent()
	rows := llmMessagesToSessionMessages(slices.Concat(
		namedToolTurn("c0", "lookup", strings.Repeat("r", 4*kib), nil), keptResults(),
	), "task-1")
	for i := range rows {
		rows[i].Timestamp = coldTestStart
	}
	sess := &session.Session{SessionID: "sess", Messages: rows}
	turns := historyTurns{stubs: stubPolicy{clearOnColdCache: true, cacheTTL: 5 * time.Minute, now: coldTestStart.Add(time.Hour)}}

	messages, _ := agent.buildMessagesForTask(context.Background(), nil, sess, turns, "next", gatewayContext{})

	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID == "c0" && m.Content != stubbedToolResult {
			t.Errorf("c0 replayed as %.60q, want it cleared by the cold request", m.Content)
		}
	}
}

func TestStubToolResultsTriggersEarlierOnAModelWithAPromptPriceTier(t *testing.T) {
	const (
		tierTokens        = 100_000
		padBytes          = 55_000 * 4
		oldResultBytes    = 100 * kib
		overheadTokens    = 80_000
		doubledTierTokens = 2 * tierTokens
	)
	history := slices.Concat(
		[]llm.ChatMessage{{Role: "user", Content: strings.Repeat("p", padBytes)}, {Role: "assistant", Content: "ok"}},
		toolTurn("c0", oldResultBytes),
		keptResults(),
	)
	cases := []struct {
		name   string
		policy stubPolicy
		want   []string
	}{
		{"a model without a tier waits for 100,000 projected tokens", stubPolicy{}, nil},
		{"a tiered model clears at 85 percent of the tier", stubPolicy{tierTokens: tierTokens}, []string{"c0"}},
		{"the system prompt and tool definitions count toward the projection", stubPolicy{tierTokens: doubledTierTokens, overheadBytes: overheadTokens * 4}, []string{"c0"}},
		{"a tier far above the projection clears nothing", stubPolicy{tierTokens: 4 * tierTokens}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stubToolResults(history, tc.policy)

			if ids := stubbedIDs(got); !slices.Equal(ids, tc.want) {
				t.Errorf("cleared %v, want %v", ids, tc.want)
			}
		})
	}
}
