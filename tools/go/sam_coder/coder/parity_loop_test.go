// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func runOutcome(t *testing.T, m *scriptedModel, o Options) *Outcome {
	t.Helper()
	ws := t.TempDir()
	o.Dir, o.RepoRoot, o.Task, o.Chat = ws, ws, "work", m.chat
	out, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var slept []time.Duration
	prev := sleepFor
	sleepFor = func(_ context.Context, d time.Duration) bool {
		slept = append(slept, d)
		return true
	}
	t.Cleanup(func() { sleepFor = prev })
	return &slept
}

func assertEveryCallAnswered(t *testing.T, msgs []sdk.ChatMessage) {
	t.Helper()
	for i, m := range msgs {
		if m.Role != "assistant" {
			continue
		}
		answered := map[string]bool{}
		for j := i + 1; j < len(msgs) && msgs[j].Role == "tool"; j++ {
			answered[msgs[j].ToolCallID] = true
		}
		for _, c := range m.ToolCalls {
			if !answered[c.ID] {
				t.Errorf("call %s at message %d has no result right after it", c.ID, i)
			}
		}
	}
}

func TestACompactionThatFailedIsRetriedOnlyAfterHistoryGrowsByAQuarterOfTheLimit(t *testing.T) {
	msgs := func(n int) []sdk.ChatMessage {
		return []sdk.ChatMessage{{Role: "user", Content: strings.Repeat("x", n)}}
	}
	var r compactionRetry
	if !r.allowed(msgs(1000), 400) {
		t.Fatal("the first compaction should be allowed")
	}
	r.record(false, 1000)
	if r.allowed(msgs(1050), 400) {
		t.Error("retried after growing by 50 bytes of a 400 byte limit")
	}
	if !r.allowed(msgs(1100), 400) {
		t.Error("did not retry after growing by a quarter of the limit")
	}
}

func TestCompactionIsGivenUpForGoodAfterThreeFailures(t *testing.T) {
	var r compactionRetry
	for range 3 {
		r.record(false, 1000)
	}
	if r.allowed([]sdk.ChatMessage{{Role: "user", Content: strings.Repeat("x", 100_000)}}, 400) || !r.exhausted() {
		t.Error("kept trying after three failures")
	}
}

func TestACompactionThatWorksClearsTheFailureCount(t *testing.T) {
	var r compactionRetry
	r.record(false, 1000)
	r.record(false, 1000)
	r.record(true, 500)
	r.record(false, 1000)
	if r.exhausted() {
		t.Error("failures were counted across a successful compaction")
	}
}

func TestATransientErrorOnTheCompactionCallIsRetriedOnce(t *testing.T) {
	slept := recordSleeps(t)
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 62_000), usageTurn("2", 10)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
		errs:    map[int]error{1: &sdk.LLMError{Category: sdk.ChatErrorRateLimit, Message: "slow down"}},
	}

	out := runOutcome(t, m, Options{ContextWindow: 100_000})

	if got := summaryAsked(m); got != 2 {
		t.Errorf("asked for a summary %d times, want the failed ask and one retry", got)
	}
	if out.Compactions != 1 || len(*slept) != 1 {
		t.Errorf("compactions %d, sleeps %v; want one compaction after one wait", out.Compactions, *slept)
	}
}

func TestACompactionCallThatFailsTwiceInARowIsNotRetriedAgainInTheSameAttempt(t *testing.T) {
	recordSleeps(t)
	rate := &sdk.LLMError{Category: sdk.ChatErrorRateLimit, Message: "slow down"}
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 62_000), usageTurn("2", 10)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
		errs:    map[int]error{1: rate, 2: rate},
	}

	out := runOutcome(t, m, Options{ContextWindow: 100_000})

	if got := summaryAsked(m); got != 2 || out.Compactions != 0 {
		t.Errorf("asked %d times, compactions %d; want 2 asks and the elision fallback", got, out.Compactions)
	}
}

func TestACompactionRequestThatOverflowsDropsTheOldestMessagesAndKeepsCallsPaired(t *testing.T) {
	big := strings.Repeat("r", 1000)
	msgs := []sdk.ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "task"},
		{Role: "assistant", ToolCalls: []sdk.ChatToolCall{{ID: "a", Name: "read", Arguments: "{}"}}},
		{Role: "tool", ToolCallID: "a", Name: "read", Content: big},
		{Role: "assistant", ToolCalls: []sdk.ChatToolCall{{ID: "b", Name: "read", Arguments: "{}"}}},
		{Role: "tool", ToolCallID: "b", Name: "read", Content: big},
		{Role: "assistant", Content: "done reading"},
	}
	var last []sdk.ChatMessage
	chat := func(_ context.Context, req []sdk.ChatMessage, _ sdk.ChatOptions) (*sdk.ChatResult, error) {
		last = req
		if len(req) > 6 {
			return nil, &sdk.LLMError{Category: sdk.ChatErrorContextOverflow}
		}
		return &sdk.ChatResult{Content: "summary", FinishReason: "stop"}, nil
	}

	summary, _, err := summarizeHistory(context.Background(), chat, msgs, sdk.ChatOptions{}, time.Time{})

	if err != nil || summary != "summary" {
		t.Fatalf("summary %q, err %v", summary, err)
	}
	if last[0].Role != "system" || last[1].Content != "task" || last[len(last)-1].Content != compactPrompt {
		t.Errorf("the head or the summary ask was lost: %+v", last)
	}
	assertEveryCallAnswered(t, last)
	if last[2].Role == "tool" {
		t.Errorf("a tool result is left without its call: %+v", last[2])
	}
}

func TestACompactionRequestThatKeepsOverflowingGivesUpWithTheError(t *testing.T) {
	msgs := []sdk.ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "task"}}
	chat := func(context.Context, []sdk.ChatMessage, sdk.ChatOptions) (*sdk.ChatResult, error) {
		return nil, &sdk.LLMError{Category: sdk.ChatErrorContextOverflow}
	}

	_, _, err := summarizeHistory(context.Background(), chat, msgs, sdk.ChatOptions{}, time.Time{})

	if !isCategory(err, sdk.ChatErrorContextOverflow) {
		t.Errorf("err = %v", err)
	}
}

func TestAContextOverflowOnTheMainCallCompactsBeforeEliding(t *testing.T) {
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 100)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
		errs:    map[int]error{1: &sdk.LLMError{Category: sdk.ChatErrorContextOverflow}},
	}

	out := runOutcome(t, m, Options{})

	if got := summaryAsked(m); got != 1 || out.Compactions != 1 {
		t.Fatalf("asked %d times, compactions %d; want one compaction", got, out.Compactions)
	}
	retried := m.calls[len(m.calls)-1]
	if !strings.HasPrefix(retried[len(retried)-1].Content, compactSummaryPrefix) && !strings.Contains(retried[len(retried)-2].Content, compactSummaryPrefix) {
		t.Errorf("the retry did not carry the summary: %+v", retried)
	}
	for id, content := range toolResults(retried) {
		if content == elidedToolResult {
			t.Errorf("result %s was elided although compaction worked", id)
		}
	}
}

func TestAnOverflowThatCompactionCannotFixFallsBackToEliding(t *testing.T) {
	recordSleeps(t)
	overflow := &sdk.LLMError{Category: sdk.ChatErrorContextOverflow}
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 100), usageTurn("2", 100)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
		errs:    map[int]error{2: overflow, 3: &sdk.LLMError{Category: sdk.ChatErrorBudgetExhausted}},
	}

	runOutcome(t, m, Options{})

	if retried := toolResults(m.calls[len(m.calls)-1]); retried["1"] != elidedToolResult {
		t.Errorf("history after the failed compaction was not elided: %v", retried)
	}
}

func TestEveryToolCallInSavedHistoryHasAResultWhenTheFinalStepAsksForMoreTools(t *testing.T) {
	m := &scriptedModel{replies: []sdk.ChatResult{
		usageTurn("1", 10),
		toolTurn(call("2", "glob", map[string]any{"pattern": "a"}), call("3", "glob", map[string]any{"pattern": "b"})),
	}}

	out := runOutcome(t, m, Options{MaxSteps: 1})

	assertEveryCallAnswered(t, out.History)
	results := toolResults(out.History)
	if !strings.HasPrefix(results["2"], "not run") || !strings.HasPrefix(results["3"], "not run") {
		t.Errorf("results = %v", results)
	}
}

func TestEveryToolCallInSavedHistoryHasAResultWhenTheRunIsCancelledMidTurn(t *testing.T) {
	msgs := []sdk.ChatMessage{
		{Role: "user", Content: "task"},
		{Role: "assistant", ToolCalls: []sdk.ChatToolCall{{ID: "a", Name: "read"}, {ID: "b", Name: "read"}}},
		{Role: "tool", ToolCallID: "b", Name: "read", Content: "ok"},
		{Role: "user", Content: "next"},
	}

	got := closeDanglingCalls(msgs)

	assertEveryCallAnswered(t, got)
	if len(got) != 5 || got[3].ToolCallID != "a" || got[4].Content != "next" {
		t.Errorf("the missing result should sit with the other results: %+v", got)
	}
}

func TestHistoryThatIsAlreadyPairedIsLeftAlone(t *testing.T) {
	msgs := []sdk.ChatMessage{
		{Role: "user", Content: "task"},
		{Role: "assistant", ToolCalls: []sdk.ChatToolCall{{ID: "a", Name: "read"}}},
		{Role: "tool", ToolCallID: "a", Name: "read", Content: "ok"},
		{Role: "assistant", Content: "done"},
	}

	if got := closeDanglingCalls(msgs); len(got) != len(msgs) {
		t.Errorf("added messages to a complete history: %+v", got)
	}
}

func TestTransientChatErrorsAreRetriedWithGrowingWaits(t *testing.T) {
	slept := recordSleeps(t)
	turns := 0
	chat := func(context.Context, []sdk.ChatMessage, sdk.ChatOptions) (*sdk.ChatResult, error) {
		if turns++; turns <= transientChatRetries {
			return nil, &sdk.LLMError{Category: sdk.ChatErrorUnavailable}
		}
		return &sdk.ChatResult{Content: "fine"}, nil
	}

	out, err := Run(context.Background(), Options{Dir: t.TempDir(), Task: "x", NoExec: true, Chat: chat})

	if err != nil || out.Report != "fine" {
		t.Fatalf("report %q, err %v", out.Report, err)
	}
	if len(*slept) != transientChatRetries {
		t.Fatalf("slept %v, want %d waits", *slept, transientChatRetries)
	}
	for i := 1; i < len(*slept); i++ {
		if (*slept)[i] <= (*slept)[i-1] {
			t.Errorf("waits did not grow: %v", *slept)
		}
	}
}

func TestRetryBackoffDoublesWithJitterAndStopsAtTheCap(t *testing.T) {
	for attempt, base := range map[int]time.Duration{1: transientChatBackoff, 2: 2 * transientChatBackoff, 3: 4 * transientChatBackoff, 12: transientChatBackoffCap} {
		for range 50 {
			got := retryBackoff(attempt)
			if got < base*9/10 || got > base*11/10 {
				t.Fatalf("attempt %d waited %s, want within 10%% of %s", attempt, got, base)
			}
		}
	}
}

func TestATokenCounterFromTheCallerDecidesWhenTheBudgetIsSpent(t *testing.T) {
	cached := func(u sdk.ChatUsage) int { return u.PromptTokens - u.CachedTokens }
	first := usageTurn("1", 950)
	first.Usage.CachedTokens = 900
	m := &scriptedModel{replies: []sdk.ChatResult{first, usageTurn("2", 20)}}

	out := runOutcome(t, m, Options{MaxTokens: 1000, CountTokens: cached})

	if out.StopReason != StopCompleted || out.Steps != 3 {
		t.Errorf("stop %q after %d steps; cached tokens should not count against the budget", out.StopReason, out.Steps)
	}
}

func TestATokenCounterFromTheCallerStopsTheRunAtTheCap(t *testing.T) {
	tenfold := func(u sdk.ChatUsage) int { return tokensUsed(u) * 10 }
	m := &scriptedModel{replies: []sdk.ChatResult{usageTurn("1", 100), usageTurn("2", 100)}}

	out := runOutcome(t, m, Options{MaxTokens: 1000, CountTokens: tenfold})

	if out.StopReason != StopMaxTokens || out.Steps != 1 {
		t.Errorf("stop %q after %d steps", out.StopReason, out.Steps)
	}
}

func TestAReportForcedByTheTokenBudgetSaysSo(t *testing.T) {
	m := &scriptedModel{replies: []sdk.ChatResult{usageTurn("1", 950)}}

	runWithOptions(t, m, Options{MaxTokens: 1000})

	last := m.calls[len(m.calls)-1]
	if got := last[len(last)-1].Content; !strings.Contains(got, "token budget") || strings.Contains(got, "step limit") {
		t.Errorf("forced report prompt = %q", got)
	}
}
