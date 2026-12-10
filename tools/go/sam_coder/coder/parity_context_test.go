// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func usageTurn(id string, prompt int) sdk.ChatResult {
	r := toolTurn(call(id, "glob", map[string]any{"pattern": "*.none"}))
	r.Usage = sdk.ChatUsage{PromptTokens: prompt}
	return r
}

func runWithOptions(t *testing.T, m *scriptedModel, o Options) {
	t.Helper()
	ws := t.TempDir()
	o.Dir, o.RepoRoot, o.Task, o.Chat = ws, ws, "work", m.chat
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

func summaryAsked(m *scriptedModel) int {
	asked := 0
	for _, c := range m.calls {
		if c[len(c)-1].Content == compactPrompt {
			asked++
		}
	}
	return asked
}

func TestHistoryIsCompactedOnceReportedTokensPassNinetyPercentOfTheWindowLeftAfterTheReplyReserve(t *testing.T) {
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 62_000), usageTurn("2", 10)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
	}

	runWithOptions(t, m, Options{ContextWindow: 100_000})

	if got := summaryAsked(m); got != 1 {
		t.Errorf("asked for a summary %d times; 62k tokens with a 32k reply reserve in a 100k window should compact once", got)
	}
}

func TestHistoryUnderNinetyPercentOfTheWindowLeftAfterTheReplyReserveIsNotCompacted(t *testing.T) {
	m := &scriptedModel{
		replies: []sdk.ChatResult{usageTurn("1", 60_000), usageTurn("2", 10)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
	}

	runWithOptions(t, m, Options{ContextWindow: 100_000})

	if got := summaryAsked(m); got != 0 {
		t.Errorf("asked for a summary %d times at 60k of a 61.2k limit", got)
	}
}

func TestReportedTokensOverrideTheByteBudgetOnceAModelHasAnswered(t *testing.T) {
	first := usageTurn("1", 100)
	first.Content = strings.Repeat("t", historyByteBudget+1)
	m := &scriptedModel{
		replies: []sdk.ChatResult{first, usageTurn("2", 100)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
	}

	runWithOptions(t, m, Options{})

	if got := summaryAsked(m); got != 0 {
		t.Errorf("asked for a summary %d times; 100 reported tokens in a 200k window is far from full", got)
	}
}

func TestBytesAddedSinceTheLastReportCountTowardTheWindow(t *testing.T) {
	first := usageTurn("1", 100)
	first.Content = strings.Repeat("t", 4000)
	second := usageTurn("2", 100)
	second.Content = strings.Repeat("t", 4000)
	m := &scriptedModel{
		replies: []sdk.ChatResult{first, second, usageTurn("3", 100)},
		summary: &sdk.ChatResult{Content: "progress so far", FinishReason: "stop"},
	}

	runWithOptions(t, m, Options{ContextWindow: 1000})

	if got := summaryAsked(m); got != 0 {
		t.Errorf("asked for a summary %d times; each report already covers the bytes before it", got)
	}
}

func TestTokenBudgetNotesComeOnceAtHalfAndOnceAtThreeQuarters(t *testing.T) {
	m := &scriptedModel{replies: []sdk.ChatResult{
		usageTurn("1", 520), usageTurn("2", 10), usageTurn("3", 250),
	}}

	runWithOptions(t, m, Options{MaxTokens: 1000})

	results := toolResults(m.calls[len(m.calls)-1])
	for id, want := range map[string]int{"1": 1, "2": 0, "3": 1} {
		if got := strings.Count(results[id], "tokens of your budget remain"); got != want {
			t.Errorf("result %s has %d budget notes, want %d: %q", id, got, want, results[id])
		}
	}
	if !strings.Contains(results["3"], "78%") {
		t.Errorf("the second note should say how much is spent: %q", results["3"])
	}
}

func TestNoTokenBudgetNoteWithoutACap(t *testing.T) {
	m := &scriptedModel{replies: []sdk.ChatResult{usageTurn("1", 900), usageTurn("2", 900)}}

	runWithOptions(t, m, Options{})

	for id, content := range toolResults(m.calls[len(m.calls)-1]) {
		if strings.Contains(content, "budget remain") {
			t.Errorf("result %s has a budget note with no cap: %q", id, content)
		}
	}
}
