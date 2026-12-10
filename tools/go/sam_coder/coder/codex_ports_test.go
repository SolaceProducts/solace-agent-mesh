// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func historyPastTheBudget(t *testing.T, ws string) []sdk.ChatResult {
	t.Helper()
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, "line %04d %s\n", i, strings.Repeat("x", 30))
	}
	writeFile(t, filepath.Join(ws, "big.txt"), b.String())
	reads := historyByteBudget/readMaxBytes + 2
	replies := make([]sdk.ChatResult, 0, reads)
	for i := range reads {
		replies = append(replies, toolTurn(call(fmt.Sprint(i), "read", map[string]any{"path": "big.txt"})))
	}
	return replies
}

func compactionCall(t *testing.T, m *scriptedModel) int {
	t.Helper()
	for i, c := range m.calls {
		if c[len(c)-1].Content == compactPrompt {
			return i
		}
	}
	t.Fatal("the coder never asked for a summary")
	return 0
}

func TestHistoryPastTheBudgetIsReplacedByAHandoffSummary(t *testing.T) {
	ws := t.TempDir()
	m := &scriptedModel{replies: historyPastTheBudget(t, ws), summary: &sdk.ChatResult{Content: "read big.txt; nothing left to do", FinishReason: "stop"}}

	data := invoke(t, ws, m, map[string]any{"task": "read the file"})["data"].(map[string]any)

	summaryCall := compactionCall(t, m)
	next := m.calls[summaryCall+1]
	for _, msg := range next {
		if msg.Role == "tool" || msg.Role == "assistant" {
			t.Fatalf("the turn after compaction still carries %s messages", msg.Role)
		}
	}
	last := next[len(next)-1].Content
	if !strings.HasPrefix(last, compactSummaryPrefix) || !strings.Contains(last, "nothing left to do") {
		t.Errorf("last message after compaction = %q", last)
	}
	if !strings.Contains(next[1].Content, "read the file") {
		t.Errorf("the task was not kept: %q", next[1].Content)
	}
	if data["compactions"] != float64(1) {
		t.Errorf("compactions = %v", data["compactions"])
	}
}

func TestACompactionReplyWithoutASummaryFallsBackToElision(t *testing.T) {
	ws := t.TempDir()
	failed := toolTurn(call("x", "read", map[string]any{"path": "big.txt"}))
	m := &scriptedModel{replies: historyPastTheBudget(t, ws), summary: &failed}

	data := invoke(t, ws, m, map[string]any{"task": "read the file"})["data"].(map[string]any)

	summaryCall := compactionCall(t, m)
	elided := 0
	for _, c := range m.calls[summaryCall+1:] {
		for _, msg := range c {
			if msg.Content == elidedToolResult {
				elided++
			}
		}
	}
	if elided == 0 {
		t.Error("no tool output was elided after the compaction failed")
	}
	if _, ok := data["compactions"]; ok {
		t.Errorf("compactions = %v after a failed compaction", data["compactions"])
	}
}

func TestCompactionKeepsTheTaskAndLaterCallerMessagesButNotPins(t *testing.T) {
	msgs := []sdk.ChatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "task"},
		{Role: "assistant", ToolCalls: []sdk.ChatToolCall{{ID: "1", Name: "read"}}},
		{Role: "tool", ToolCallID: "1", Content: "file"},
		{Role: "user", Content: "You reported done, but the verify command fails"},
		{Role: "user", Content: pinnedPlanHeader + "plan"},
		{Role: "user", Content: cutOffPrompt},
		{Role: "user", Content: resultNudgePrompt},
		{Role: "user", Content: compactSummaryPrefix + "older summary"},
	}

	got := compactedHistory(msgs, "new summary")

	want := []string{"system", "task", "You reported done, but the verify command fails", compactSummaryPrefix + compactSummaryJoin + "new summary"}
	if len(got) != len(want) {
		t.Fatalf("got %d messages: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Content != w {
			t.Errorf("message %d = %q, want %q", i, got[i].Content, w)
		}
	}
}

func TestAToolCallCutOffAtTheOutputLimitIsNotRunAndTheModelIsTold(t *testing.T) {
	for _, reason := range []string{"length", "max_tokens", "model_context_window_exceeded"} {
		t.Run(reason, func(t *testing.T) {
			ws := t.TempDir()
			cut := toolTurn(call("1", "write", map[string]any{"path": "a.txt", "content": "partial"}))
			cut.FinishReason = reason
			m := &scriptedModel{replies: []sdk.ChatResult{cut}}

			data := invoke(t, ws, m, map[string]any{"task": "write a.txt"})["data"].(map[string]any)

			if _, err := os.Stat(filepath.Join(ws, "a.txt")); err == nil {
				t.Error("the cut-off write ran")
			}
			if got := toolResults(m.calls[1])["1"]; got != cutOffToolResult {
				t.Errorf("tool result = %q", got)
			}
			if args := m.calls[1][len(m.calls[1])-2].ToolCalls[0].Arguments; args != "{}" {
				t.Errorf("the cut-off call was replayed with arguments %q", args)
			}
			if data["cut_off_replies"] != float64(1) {
				t.Errorf("cut_off_replies = %v", data["cut_off_replies"])
			}
		})
	}
}

func TestAReportCutOffAtTheOutputLimitIsAskedForAgain(t *testing.T) {
	m := &scriptedModel{replies: []sdk.ChatResult{
		{Content: "half a rep", FinishReason: "length"},
		{Content: "the whole report", FinishReason: "stop"},
	}}

	data := invoke(t, t.TempDir(), m, map[string]any{"task": "report"})["data"].(map[string]any)

	if data["report"] != "the whole report" {
		t.Errorf("report = %v", data["report"])
	}
	asked := m.calls[1]
	if asked[len(asked)-1].Content != cutOffPrompt {
		t.Errorf("follow-up = %q", asked[len(asked)-1].Content)
	}
}

func TestEditMatchesLinesWhoseIndentationIsShiftedConsistently(t *testing.T) {
	cases := []struct {
		name, content, old, new, want string
	}{
		{
			name:    "spaces for tabs in Go",
			content: "func f() {\n\tif x {\n\t\treturn 1\n\t}\n}\n",
			old:     "    if x {\n        return 1\n    }",
			new:     "    if x {\n        return 2\n    }",
			want:    "func f() {\n\tif x {\n\t\treturn 2\n\t}\n}\n",
		},
		{
			name:    "outer indentation left out in Python",
			content: "class A:\n    def f(self):\n        return 1\n",
			old:     "def f(self):\n    return 1",
			new:     "def f(self):\n    return 2",
			want:    "class A:\n    def f(self):\n        return 2\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, n, err := replaceInContent(c.content, c.old, c.new, false)
			if err != nil || n != 1 || got != c.want {
				t.Errorf("got %q, %d, %v; want %q", got, n, err, c.want)
			}
		})
	}
}

func TestEditRefusesLinesWhoseIndentationDiffersInconsistently(t *testing.T) {
	if _, _, err := replaceInContent("a:\n  b: 1\n    c: 2\n", "a:\nb: 1\nc: 2", "a:\nb: 3\nc: 2", false); err == nil {
		t.Error("an edit matched lines whose indentation cannot be mapped one way")
	}
}

func TestEditWithMoreLinesThanTheFileIsNotFound(t *testing.T) {
	if _, _, err := replaceInContent("just one line", "too\nmany\nlines", "x", false); err == nil {
		t.Error("expected not found")
	}
}

func TestCappedOutputStaysValidUTF8(t *testing.T) {
	s := strings.Repeat("é", 100)
	for head := 1; head < 12; head++ {
		if got := headTail(s, head, head); !utf8.ValidString(got) {
			t.Fatalf("headTail(%d) split a character: %q", head, got)
		}
	}
}

func TestCompactionCutsACallerMessageOverTheBudgetInsteadOfDroppingIt(t *testing.T) {
	long := strings.Repeat("a", compactKeptUserBytes) + strings.Repeat("z", 100)
	msgs := []sdk.ChatMessage{
		{Role: "system", Content: "system"},
		{Role: "user", Content: "task"},
		{Role: "user", Content: long},
	}

	got := compactedHistory(msgs, "summary")

	kept := got[2].Content
	if len(got) != 4 || len(kept) >= len(long) || !strings.HasSuffix(kept, "z") || !strings.Contains(kept, "omitted") {
		t.Errorf("kept %d messages; the long one is %d bytes and ends %q", len(got), len(kept), kept[max(len(kept)-5, 0):])
	}
}

func TestAFailedCompactionIsNotRetriedEveryTurn(t *testing.T) {
	ws := t.TempDir()
	talk := strings.Repeat("t", historyByteBudget/5)
	var replies []sdk.ChatResult
	for i := range 6 {
		r := toolTurn(call(fmt.Sprint(i), "glob", map[string]any{"pattern": "*.none"}))
		r.Content = talk
		replies = append(replies, r)
	}
	failed := toolTurn(call("x", "glob", map[string]any{"pattern": "*.none"}))
	for i := range 3 {
		replies = append(replies, toolTurn(call(fmt.Sprint("after", i), "glob", map[string]any{"pattern": "*.none"})))
	}
	m := &scriptedModel{replies: replies, summary: &failed}

	invoke(t, ws, m, map[string]any{"task": "talk a lot"})

	asked := 0
	for _, c := range m.calls {
		if c[len(c)-1].Content == compactPrompt {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("asked for a summary %d times; a failed compaction should not be retried", asked)
	}
}

func TestEditRefusesABlockFoundAtTwoDifferentIndentations(t *testing.T) {
	content := "if a:\n    x = 1\n    y = 2\nfor b:\n        x = 1\n        y = 2\n"
	for _, all := range []bool{false, true} {
		if _, _, err := replaceInContent(content, "x = 1\ny = 2", "x = 3\ny = 2", all); err == nil || !strings.Contains(err.Error(), "different indentation") {
			t.Errorf("replace_all=%v: err = %v", all, err)
		}
	}
}

func TestEditAtShiftedIndentationKeepsTheLineBreaksItReplaces(t *testing.T) {
	got, _, err := replaceInContent("a:\n\tx = 1\n\ty = 2\nz\n", "    x = 1\n    y = 2\n", "    x = 3\n    y = 2\n", false)
	if want := "a:\n\tx = 3\n\ty = 2\nz\n"; err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}

func TestATaskOverTheBudgetIsCompactedOnlyOnce(t *testing.T) {
	ws := t.TempDir()
	var replies []sdk.ChatResult
	for i := range 4 {
		replies = append(replies, toolTurn(call(fmt.Sprint(i), "glob", map[string]any{"pattern": "*.none"})))
	}
	m := &scriptedModel{replies: replies, summary: &sdk.ChatResult{Content: "nothing found yet", FinishReason: "stop"}}

	invoke(t, ws, m, map[string]any{"task": strings.Repeat("t", historyByteBudget+1)})

	asked := 0
	for _, c := range m.calls {
		if c[len(c)-1].Content == compactPrompt {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("asked for a summary %d times; history the summary cannot shrink should be compacted once", asked)
	}
}
