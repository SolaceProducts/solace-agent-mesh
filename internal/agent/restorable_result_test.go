// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const emptyResultJSONBytes = len(`{"message":"","status":"success"}`)

func messageOfEncodedSize(size int) string {
	return strings.Repeat("x", size-emptyResultJSONBytes)
}

func restorableFixture(t *testing.T, readers ...string) (*Agent, *tool.Context) {
	t.Helper()
	agent, toolCtx := toolResultProcessorFixture(t)
	agent.tools = tool.NewSet()
	for _, name := range readers {
		if err := agent.tools.Register(&testBuiltinTool{name: name}); err != nil {
			t.Fatalf("registering %s: %v", name, err)
		}
	}
	return agent, toolCtx
}

func TestBuildToolResultMessage_SavesOnlyWhenTheAgentCanReadTheResultBack(t *testing.T) {
	cases := map[string]struct {
		readers   []string
		wantSaved bool
	}{
		"with load_artifact":                {[]string{loadArtifactToolName}, true},
		"with only artifact_grep":           {[]string{"artifact_grep"}, true},
		"with only query_data_with_sql":     {[]string{"query_data_with_sql"}, false},
		"without the artifact tools at all": {nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			agent, toolCtx := restorableFixture(t, tc.readers...)

			msg := agent.buildToolResultMessage(context.Background(), tool.OK(strings.Repeat("x", 4096)), toolCtx, nil, llm.ToolCall{ID: "c1", Name: "lookup"})

			if saved := msg.ResultArtifact != nil; saved != tc.wantSaved {
				t.Errorf("reference = %+v, want saved = %v", msg.ResultArtifact, tc.wantSaved)
			}
		})
	}
}

func TestBuildToolResultMessage_SavesTheResultTheModelSawForLaterReading(t *testing.T) {
	cases := []struct {
		name      string
		toolName  string
		result    *tool.Result
		ceiling   int
		wantSaved bool
	}{
		{"a result of exactly the minimum size is saved", "lookup", tool.OK(messageOfEncodedSize(2048)), 0, true},
		{"a result one byte under the minimum is not", "lookup", tool.OK(messageOfEncodedSize(2047)), 0, false},
		{"an error result is not", "lookup", tool.Error(strings.Repeat("x", 4096)), 0, false},
		{"a validation failure is not", "lookup", &tool.Result{Status: tool.StatusSuccess, ValidationError: strings.Repeat("x", 4096)}, 0, false},
		{"load_artifact output is not", "load_artifact", tool.OK(strings.Repeat("x", 4096)), 0, false},
		{"artifact_grep output is not", "artifact_grep", tool.OK(strings.Repeat("x", 4096)), 0, false},
		{"query_data_with_sql output is not", "query_data_with_sql", tool.OK(strings.Repeat("x", 4096)), 0, false},
		{"a result spilled over the ceiling is not saved twice", "lookup", tool.OK(strings.Repeat("x", 20_000)), 8192, false},
		{
			"a result with a data object routed to an artifact is not saved twice", "lookup",
			&tool.Result{
				Status: tool.StatusSuccess, Message: "rows", Data: map[string]any{"note": strings.Repeat("n", 3000)},
				DataObjects: []tool.DataObject{{Name: "rows.json", Content: []byte(strings.Repeat("r", 20_000)), MIMEType: "application/json"}},
			},
			0, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent, toolCtx := restorableFixture(t, loadArtifactToolName)
			agent.cfg.ToolOutputLLMReturnMaxBytes = tc.ceiling

			msg := agent.buildToolResultMessage(context.Background(), tc.result, toolCtx, nil, llm.ToolCall{ID: "c1", Name: tc.toolName})

			if saved := msg.ResultArtifact != nil; saved != tc.wantSaved {
				t.Errorf("reference = %+v, want saved = %v", msg.ResultArtifact, tc.wantSaved)
			}
		})
	}
}

func TestBuildToolResultMessage_SavedArtifactHoldsExactlyWhatTheModelSaw(t *testing.T) {
	agent, toolCtx := restorableFixture(t, loadArtifactToolName)

	msg := agent.buildToolResultMessage(context.Background(), tool.OK(strings.Repeat("x", 4096)), toolCtx, nil, llm.ToolCall{ID: "c1", Name: "lookup"})

	ref := msg.ResultArtifact
	if ref == nil {
		t.Fatal("no reference to a saved result")
	}
	if !strings.HasPrefix(ref.Filename, "tool_result_") || !strings.HasSuffix(ref.Filename, ".json") || ref.Bytes != int64(len(msg.Content)) {
		t.Errorf("reference = %+v, want a tool_result_*.json file of %d bytes", ref, len(msg.Content))
	}
	if !strings.HasPrefix(msg.Content, `{"message":"xxx`) {
		t.Errorf("model text = %.40q, want the full result", msg.Content)
	}
	content, mimeType, err := toolCtx.ArtifactService.Inner.Load(context.Background(),
		toolCtx.ArtifactService.Resolve("test-agent", "user-1", "sess-1", ref.Filename), &ref.Version)
	if err != nil {
		t.Fatalf("load saved result: %v", err)
	}
	if string(content) != msg.Content || mimeType != "application/json" {
		t.Errorf("saved %d bytes as %q, want the model's %d bytes as application/json", len(content), mimeType, len(msg.Content))
	}
	meta := artifact.LoadCompanionMetadata(context.Background(), toolCtx.ArtifactService, "test-agent", "user-1", "sess-1", ref.Filename, &ref.Version)
	if tags, _ := meta["tags"].([]any); len(tags) != 1 || tags[0] != a2a.ArtifactTagWorking {
		t.Errorf("tags = %v, want only the working tag so the file stays out of the user's file list", meta["tags"])
	}
}

func TestBuildToolResultMessage_RebuildingTheSameResultReusesTheSavedVersion(t *testing.T) {
	agent, toolCtx := restorableFixture(t, loadArtifactToolName)
	build := func(id string) *llm.ResultArtifactRef {
		return agent.buildToolResultMessage(context.Background(), tool.OK(strings.Repeat("x", 4096)), toolCtx, nil, llm.ToolCall{ID: id, Name: "lookup"}).ResultArtifact
	}

	first, second := build("c1"), build("c2")

	if first == nil || second == nil || *first != *second {
		t.Fatalf("references = %+v and %+v, want the same file, version and size", first, second)
	}
	versions, err := toolCtx.ArtifactService.Inner.ListVersions(context.Background(),
		toolCtx.ArtifactService.Resolve("test-agent", "user-1", "sess-1", first.Filename))
	if err != nil || len(versions) != 1 {
		t.Errorf("ListVersions(%s) = %v, %v, want exactly one saved version", first.Filename, versions, err)
	}
}

func TestBuildToolResultMessage_WithoutAWritableArtifactStoreKeepsTheTextAndNoReference(t *testing.T) {
	result := tool.OK(strings.Repeat("x", 4096))
	agent, _ := restorableFixture(t, loadArtifactToolName)
	failing, _ := newTestAgentWithFailingArtifactStore(t, errors.New("disk full"))
	failing.tools = agent.tools
	failingCtx := &tool.Context{ArtifactService: newFailingArtifactSvc(errors.New("disk full")), AgentName: "test-agent", UserID: "user-1", SessionID: "sess-1"}

	cases := map[string]struct {
		agent *Agent
		ctx   *tool.Context
	}{
		"no artifact service":     {agent, &tool.Context{}},
		"no tool context":         {agent, nil},
		"a store that fails save": {failing, failingCtx},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			msg := tc.agent.buildToolResultMessage(context.Background(), result, tc.ctx, nil, llm.ToolCall{ID: "c1", Name: "lookup"})

			if msg.ResultArtifact != nil || !strings.HasPrefix(msg.Content, `{"message":"xxx`) {
				t.Errorf("reference = %+v, text = %.40q, want no reference and the full text", msg.ResultArtifact, msg.Content)
			}
		})
	}
}

func TestResultArtifactSurvivesTheSessionRows(t *testing.T) {
	ref := &llm.ResultArtifactRef{Filename: "tool_result_0123456789ab.json", Version: 3, Bytes: 4096}

	rows := llmMessagesToSessionMessages([]llm.ChatMessage{{Role: "tool", ToolCallID: "c1", ToolName: "lookup", Content: "x", ResultArtifact: ref}}, "task-1")
	back := sessionMessagesToChat(rows)

	if got := rows[0].ResultArtifact; got == nil || *got != (session.ResultArtifactRef{Filename: ref.Filename, Version: 3, Bytes: 4096}) {
		t.Errorf("session row reference = %+v, want %+v", got, ref)
	}
	if got := back[0].ResultArtifact; got == nil || *got != *ref {
		t.Errorf("replayed reference = %+v, want %+v", got, ref)
	}
}

func TestSavedResultReferenceReachesTheStoredRowAndTheReplayedNoteWithoutAnyUserVisibleEvent(t *testing.T) {
	const turns = 5
	agent, toolCtx := restorableFixture(t, loadArtifactToolName)
	mb := broker.NewDevBroker()
	if err := mb.Connect(t.Context()); err != nil {
		t.Fatalf("Connect dev broker: %v", err)
	}
	defer func() { _ = mb.Disconnect(t.Context()) }()
	statusTopic := "test-ns/a2a/v1/gateway/status/test-gw/task-1"
	sp := NewStatusPublisher(mb, StatusPublisherConfig{StatusTopic: statusTopic, TaskID: "task-1", ContextID: "ctx-1", AgentName: "test-agent", ClientID: "client-1", UserID: "user-1"}, slog.Default())
	events, err := mb.CreateQueue("status-events", broker.QueueOptions{})
	if err != nil {
		t.Fatalf("CreateQueue(status-events): %v", err)
	}
	if err = mb.Subscribe(events, statusTopic); err != nil {
		t.Fatalf("Subscribe(%q): %v", statusTopic, err)
	}

	var live []llm.ChatMessage
	for i := range turns {
		id := string(rune('a' + i))
		call := llm.ToolCall{ID: id, Name: "lookup", Arguments: "{}"}
		result := tool.OK(strings.Repeat(id, 4096))
		live = append(live,
			llm.ChatMessage{Role: "user", Content: "question " + id},
			llm.ChatMessage{Role: "assistant", ToolCalls: []llm.ToolCall{call}},
			agent.buildToolResultMessage(t.Context(), result, toolCtx, sp, call),
			llm.ChatMessage{Role: "assistant", Content: "answer " + id},
		)
	}
	store := session.NewMemoryStore()
	if err = store.Create(t.Context(), &session.Session{AppName: "app", UserID: "user-1", SessionID: "sess-1"}); err != nil {
		t.Fatalf("Create session sess-1: %v", err)
	}
	if err = store.AppendMessages(t.Context(), "app", "user-1", "sess-1", llmMessagesToSessionMessages(live, "task-1")); err != nil {
		t.Fatalf("AppendMessages: %v", err)
	}

	reloaded, err := store.Get(t.Context(), "app", "user-1", "sess-1")
	if err != nil {
		t.Fatalf("Get after the append: %v", err)
	}
	replayed := sessionMessagesToChat(reloaded.Messages)
	cold := stubPolicy{clearOnColdCache: true, cacheTTL: 5 * time.Minute, now: time.Now().Add(time.Hour)}
	stubbed := stubToolResults(replayed, cold)

	for i, m := range live {
		if m.Role != "tool" {
			continue
		}
		wantStubbed := i < len(live)-stubKeepRecentResults*4
		if got := stubbed[i].Content != m.Content; got != wantStubbed {
			t.Errorf("result %s replaced = %v, want %v", m.ToolCallID, got, wantStubbed)
		}
		if wantStubbed && !strings.Contains(stubbed[i].Content, m.ResultArtifact.Filename) {
			t.Errorf("note for %s = %.200q, want it to name %s", m.ToolCallID, stubbed[i].Content, m.ResultArtifact.Filename)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if msg, err := mb.Receive(ctx, events); err == nil {
		t.Errorf("saving %d results published %d bytes to the status topic, want no event", turns, len(msg.Payload))
	}
}

func TestStubToolResultsPointsAtTheSavedFileOnlyWhenTheAgentCanStillReadIt(t *testing.T) {
	content := strings.Repeat("x", 4096)
	ref := &llm.ResultArtifactRef{Filename: "tool_result_0123456789ab.json", Version: 2, Bytes: 4096}
	history := slices.Concat(namedToolTurn("c0", "lookup", content, ref), keptResults())
	for i := range history {
		history[i].Timestamp = time.Unix(1_700_000_000, 0)
	}
	cold := stubPolicy{clearOnColdCache: true, cacheTTL: time.Minute, now: time.Unix(1_700_100_000, 0)}
	cases := map[string]struct {
		unreadable bool
		want       string
	}{
		"readable":   {false, "tool_result_0123456789ab.json"},
		"unreadable": {true, stubbedToolResult},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			policy := cold
			policy.refsUnreadable = tc.unreadable

			got := stubToolResults(history, policy)[2].Content

			if tc.unreadable && got != tc.want || !tc.unreadable && !strings.Contains(got, tc.want) {
				t.Errorf("note = %.200q, want %q", got, tc.want)
			}
		})
	}
}
