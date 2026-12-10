// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func TestALongSessionIsExtractedInChunksFromItsStartSoNoMessageIsSkipped(t *testing.T) {
	t.Parallel()
	noop := extractionResponse(`{"proposals": [{"action": "noop"}]}`)
	agent, mock, memory := newMemoryTestAgent(t, true, noop, noop, noop)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	start := time.Now().Add(-2 * time.Hour)
	filler := strings.Repeat("and then some more words about the plan ", 220)
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: "test-agent", UserID: "alice", SessionID: "s1",
		Messages: []session.Message{
			{Role: "user", Content: "HEAD-ONE " + filler, Timestamp: start.Add(time.Minute)},
			{Role: "user", Content: "HEAD-TWO " + filler, Timestamp: start.Add(2 * time.Minute)},
			{Role: "user", Content: "HEAD-THREE " + filler, Timestamp: start.Add(3 * time.Minute)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	key := agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"}
	w := agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start}
	if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	prompts := func() []string {
		var out []string
		for _, call := range mock.getCalls() {
			out = append(out, call.Messages[1].Content)
		}
		return out
	}

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	afterFirst, err := memory.Watermarks().GetWatermark(t.Context(), key)
	if err != nil {
		t.Fatalf("GetWatermark: %v", err)
	}
	first := prompts()
	if len(first) != 1 || !strings.Contains(first[0], "HEAD-ONE") || strings.Contains(first[0], "HEAD-THREE") {
		t.Fatalf("first extraction covered the wrong messages: %d calls; want one call that starts at HEAD-ONE and stops before HEAD-THREE", len(first))
	}
	if !afterFirst.DistilledThrough.Equal(start.Add(2 * time.Minute)) {
		t.Errorf("watermark after the first chunk = %v, want it at the last message the chunk held (%v)", afterFirst.DistilledThrough, start.Add(2*time.Minute))
	}

	if err = agent.DistillSession(t.Context(), afterFirst); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	second := prompts()
	if len(second) != 2 || !strings.Contains(second[1], "HEAD-THREE") || strings.Contains(second[1], "HEAD-ONE") {
		t.Fatalf("second extraction = %d calls; want the rest, HEAD-THREE, and nothing already read", len(second))
	}
	done, err := memory.Watermarks().GetWatermark(t.Context(), key)
	if err != nil || !done.DistilledThrough.Equal(start.Add(3*time.Minute)) {
		t.Errorf("watermark after the last chunk = %+v, %v; want it at the last message", done, err)
	}
}

func TestAChunkedSessionStaysDueUntilItsLastChunkIsRead(t *testing.T) {
	t.Parallel()
	noop := extractionResponse(`{"proposals": [{"action": "noop"}]}`)
	agent, _, memory := newMemoryTestAgent(t, true, noop, noop)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	start := time.Now().Add(-2 * time.Hour)
	filler := strings.Repeat("and then some more words about the plan ", 220)
	msgs := []session.Message{
		{Role: "user", Content: "ONE " + filler, Timestamp: start.Add(time.Minute)},
		{Role: "user", Content: "TWO " + filler, Timestamp: start.Add(2 * time.Minute)},
		{Role: "user", Content: "THREE " + filler, Timestamp: start.Add(3 * time.Minute)},
	}
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{AppName: "test-agent", UserID: "alice", SessionID: "s1", Messages: msgs}); err != nil {
		t.Fatal(err)
	}
	w := agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start}
	if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
		t.Fatal(err)
	}

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("first pass: %v", err)
	}

	due, err := memory.Watermarks().DueSessions(t.Context(), []string{"test-agent"}, time.Now().Add(-agentmemory.DistillIdle), time.Now(), 10)
	if err != nil || len(due) != 1 {
		t.Errorf("sessions still due after the first chunk = %d, %v; want the session to stay due for its second chunk", len(due), err)
	}
}

func TestATranscriptChunkNeverSplitsAMessageUnlessOneAloneIsTooLong(t *testing.T) {
	t.Parallel()
	small := func(i int) session.Message {
		return session.Message{Role: "user", Content: strings.Repeat("x", 9000), Timestamp: time.Unix(int64(i), 0)}
	}
	exact := func(i, extra int) session.Message {
		return session.Message{Role: "user", Content: strings.Repeat("z", extractionTranscriptMax/2-len("User")-len(": ")-len("\n\n")+extra), Timestamp: time.Unix(int64(i), 0)}
	}
	huge := session.Message{Role: "user", Content: strings.Repeat("y", extractionTranscriptMax*2), Timestamp: time.Unix(1, 0)}
	cases := []struct {
		name string
		in   []session.Message
		want int
	}{
		{"fits whole", []session.Message{small(1), small(2)}, 2},
		{"stops before the message that would overflow", []session.Message{small(1), small(2), small(3)}, 2},
		{"one message alone is kept even when too long", []session.Message{huge, small(2)}, 1},
		{"exactly the limit", []session.Message{exact(1, 0), exact(2, 0)}, 2},
		{"one byte over the limit", []session.Message{exact(1, 0), exact(2, 1)}, 1},
		{"nothing", nil, 0},
	}
	for _, tc := range cases {
		if got := len(leadingChunk(tc.in)); got != tc.want {
			t.Errorf("%s: chunk holds %d messages, want %d", tc.name, got, tc.want)
		}
	}
}

func chunkLengths(messages []session.Message) []int {
	var lengths []int
	for len(messages) > 0 {
		chunk := leadingChunk(messages)
		lengths = append(lengths, len(chunk))
		messages = messages[len(chunk):]
	}
	return lengths
}

func TestAChunkNeverCutsInsideARunOfMessagesStampedAtTheSameTime(t *testing.T) {
	t.Parallel()
	at := func(unix int64, size int) session.Message {
		return session.Message{Role: "user", Content: strings.Repeat("x", size), Timestamp: time.Unix(unix, 0)}
	}
	cases := []struct {
		name string
		in   []session.Message
		want []int
	}{
		{"two messages of one stamp that together overflow stay together", []session.Message{at(1, 15000), at(1, 15000)}, []int{2}},
		{"a run that straddles the limit starts the next chunk and nothing before it is cut", []session.Message{at(1, 9000), at(2, 9000), at(2, 9000), at(3, 9000)}, []int{1, 2, 1}},
		{"a small message then a big run: the small one is a chunk of its own", []session.Message{at(1, 200), at(2, 15000), at(2, 15000)}, []int{1, 2}},
		{"a long run alone is taken whole", []session.Message{at(1, 15000), at(1, 15000), at(1, 15000), at(2, 100)}, []int{3, 1}},
		{"a cut between two stamps is still made", []session.Message{at(1, 9000), at(2, 9000), at(3, 9000)}, []int{2, 1}},
		{"four long messages of one stamp are one chunk", []session.Message{at(1, 15000), at(1, 15000), at(1, 15000), at(1, 15000)}, []int{4}},
	}
	for _, tc := range cases {
		if got := chunkLengths(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("%s: chunks of %v messages, want %v", tc.name, got, tc.want)
		}
	}
}

func TestEveryMessageOfAnOversizeRunReachesThePromptByItsHead(t *testing.T) {
	t.Parallel()
	stamp := time.Unix(100, 0)
	messages := []session.Message{
		{Role: "user", Content: "QUESTION-FIRST-SENTENCE " + strings.Repeat("a long pasted report ", 1000), Timestamp: stamp},
		{Role: "assistant", Content: "ANSWER-FIRST-SENTENCE " + strings.Repeat("a long considered reply ", 700), Timestamp: stamp},
		{Role: "user", Content: "FOLLOW-UP-FIRST-SENTENCE " + strings.Repeat("and one more pasted file ", 600), Timestamp: stamp},
	}

	got := renderTranscript(messages)

	if len(got) > extractionTranscriptMax {
		t.Errorf("transcript = %d bytes, want at most %d", len(got), extractionTranscriptMax)
	}
	for _, head := range []string{"QUESTION-FIRST-SENTENCE", "ANSWER-FIRST-SENTENCE", "FOLLOW-UP-FIRST-SENTENCE"} {
		if !strings.Contains(got, head) {
			t.Errorf("the head %q of a message in the run never reached the prompt", head)
		}
	}
}

func TestAShortMessageInsideAnOversizeRunIsKeptWhole(t *testing.T) {
	t.Parallel()
	stamp := time.Unix(100, 0)
	messages := []session.Message{
		{Role: "user", Content: "Use metric units. " + strings.Repeat("a long pasted report ", 1500), Timestamp: stamp},
		{Role: "user", Content: "SHORT-PREFERENCE-WHOLE", Timestamp: stamp},
		{Role: "assistant", Content: strings.Repeat("a long considered reply ", 1500), Timestamp: stamp},
	}

	got := renderTranscript(messages)

	if !strings.Contains(got, "User: SHORT-PREFERENCE-WHOLE\n\n") {
		t.Errorf("the short message was cut or lost in a run that overflows the budget")
	}
	if len(got) > extractionTranscriptMax {
		t.Errorf("transcript = %d bytes, want at most %d", len(got), extractionTranscriptMax)
	}
}

func TestAnAnswerStampedWithItsQuestionIsNotSkippedByTheWatermark(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"in memory", "sqlite"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			noop := extractionResponse(`{"proposals": [{"action": "noop"}]}`)
			agent, mock, memory := newMemoryTestAgent(t, true, noop, noop)
			if kind == "sqlite" {
				memory = sqliteMemoryService(t)
				agent.svc.(*mockServices).agentMemory = memory
			}
			agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
			start := time.Now().Add(-2 * time.Hour)
			turn := start.Add(time.Minute)
			if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
				AppName: "test-agent", UserID: "alice", SessionID: "s1",
				Messages: []session.Message{
					{Role: "user", Content: "QUESTION " + strings.Repeat("a long pasted report ", 700), Timestamp: turn},
					{Role: "assistant", Content: "ANSWER-ONE " + strings.Repeat("a long considered reply ", 600), Timestamp: turn},
				},
			}); err != nil {
				t.Fatal(err)
			}
			key := agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"}
			w := agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start}
			if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
				t.Fatal(err)
			}

			if err := agent.DistillSession(t.Context(), w); err != nil {
				t.Fatalf("first pass: %v", err)
			}
			after, err := memory.Watermarks().GetWatermark(t.Context(), key)
			if err != nil {
				t.Fatalf("GetWatermark: %v", err)
			}
			if err = agent.DistillSession(t.Context(), after); err != nil {
				t.Fatalf("second pass: %v", err)
			}

			calls := mock.getCalls()
			if len(calls) != 1 {
				t.Fatalf("extraction calls = %d, want 1: the question and its answer share a stamp, so one chunk holds both", len(calls))
			}
			prompt := calls[0].Messages[1].Content
			if !strings.Contains(prompt, "QUESTION ") || !strings.Contains(prompt, "ANSWER-ONE") {
				t.Errorf("the prompt lacks the head of the question or of the answer stamped with it")
			}
			if !after.DistilledThrough.Equal(turn) {
				t.Errorf("watermark = %v, want the shared stamp %v", after.DistilledThrough, turn)
			}
		})
	}
}

func sqliteMemoryService(t *testing.T) *agentmemory.Service {
	t.Helper()
	db, err := dbutil.Open("sqlite:///"+filepath.Join(t.TempDir(), "memory.db"), slog.Default())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := agentmemory.NewSQLStore(db)
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return agentmemory.NewService(store, slog.New(slog.DiscardHandler))
}

func TestAPreCompactionOnlyAgentReadsEveryChunkOfALongSpan(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) {
		return extractionResponse(`{"proposals": [{"action": "noop"}]}`), nil
	}}
	agent, memory, _, logs := preCompactionAgent(t, client)
	touchPreCompaction(t, memory)
	start := time.Now().Add(-time.Hour)
	filler := strings.Repeat("and then some more words about the plan ", 250)
	var span []session.Message
	for i := 1; i <= 5; i++ {
		span = append(span, session.Message{Role: "user", Content: "MSG-" + strconv.Itoa(i) + " " + filler, Timestamp: start.Add(time.Duration(i) * time.Minute)})
	}

	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	if rec := findLog(logRecordsOf(t, logs), "agent memory chunk cap reached before compaction; the rest of the span is left"); rec != nil {
		t.Errorf("a span read to its end logged the cap line: %v", rec)
	}
	if calls := client.calls.Load(); calls != 3 {
		t.Errorf("extraction calls for a five-message span of about 10 KB each = %d, want 3 chunks so MSG-5 is read", calls)
	}
	w, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
	if err != nil || !w.DistilledThrough.Equal(span[4].Timestamp) {
		t.Errorf("watermark after the pre-compaction pass = %+v, %v; want it at the last message of the span", w, err)
	}
}

func TestAPreCompactionPassStopsAtTheChunkCap(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) {
		return extractionResponse(`{"proposals": [{"action": "noop"}]}`), nil
	}}
	agent, memory, _, logs := preCompactionAgent(t, client)
	touchPreCompaction(t, memory)
	start := time.Now().Add(-time.Hour)
	filler := strings.Repeat("and then some more words about the plan ", 500)
	var span []session.Message
	for i := 1; i <= 20; i++ {
		span = append(span, session.Message{Role: "user", Content: strconv.Itoa(i) + " " + filler, Timestamp: start.Add(time.Duration(i) * time.Minute)})
	}

	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	if calls := client.calls.Load(); calls != 6 {
		t.Errorf("extraction calls for a span of twenty long messages = %d, want the cap of 6", calls)
	}
	rec := findLog(logRecordsOf(t, logs), "agent memory chunk cap reached before compaction; the rest of the span is left")
	if rec == nil || rec["level"] != "DEBUG" || rec["chunks"] != float64(6) {
		t.Fatalf("cap line = %v, want a Debug line naming the cap; logs: %s", rec, logs.String())
	}
	if left, _ := rec["remainingMessages"].(float64); left < 1 || left > 20 {
		t.Errorf("cap line = %v, want how many messages were left", rec)
	}
}

func TestAFailedPreCompactionChunkStopsThePass(t *testing.T) {
	t.Parallel()
	client := &scriptedLLM{chat: func(context.Context) (*llm.ChatResponse, error) {
		return nil, &llm.Error{Message: "boom", StatusCode: 500}
	}}
	agent, memory, _, _ := preCompactionAgent(t, client)
	touchPreCompaction(t, memory)
	start := time.Now().Add(-time.Hour)
	filler := strings.Repeat("and then some more words about the plan ", 250)
	var span []session.Message
	for i := 1; i <= 5; i++ {
		span = append(span, session.Message{Role: "user", Content: strconv.Itoa(i) + " " + filler, Timestamp: start.Add(time.Duration(i) * time.Minute)})
	}

	agent.distillBeforeCompaction(t.Context(), memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"}), span, nil)
	agent.wg.Wait()

	if calls := client.calls.Load(); calls != 1 {
		t.Errorf("extraction calls after the first chunk failed = %d, want 1: the later chunks wait for the next pass", calls)
	}
}

func TestFairSharesGiveShortMessagesTheirWholeAndSplitTheRestEvenly(t *testing.T) {
	t.Parallel()
	rendered := []string{strings.Repeat("a", 100), strings.Repeat("b", 20000), strings.Repeat("c", 20000)}

	shares := fairShares(rendered, 24000)

	if shares[0] != 100 {
		t.Errorf("share of the short message = %d, want its whole 100 bytes", shares[0])
	}
	if shares[1] != 11950 || shares[2] != 11950 {
		t.Errorf("shares of the long messages = %d and %d, want the remaining 23900 bytes split evenly", shares[1], shares[2])
	}
}

func TestAHeadCutNeverSplitsACharacterAndKeepsItsLimit(t *testing.T) {
	t.Parallel()
	text := "Q: " + strings.Repeat(string(rune(0x65e5)), 9000) + "\n\n"

	got := headOf(text, 1000)

	if !utf8.ValidString(got) || len(got) > 1000 || !strings.HasSuffix(got, truncationMark+"\n\n") {
		t.Errorf("head cut: valid %v, %d bytes, ends %q; want valid UTF-8 within 1000 bytes ending with the mark", utf8.ValidString(got), len(got), got[len(got)-12:])
	}
	if short := headOf("User: hi\n\n", 1000); short != "User: hi\n\n" {
		t.Errorf("a message under its share was changed to %q", short)
	}
}
