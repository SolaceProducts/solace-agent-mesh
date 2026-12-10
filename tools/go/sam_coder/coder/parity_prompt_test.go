// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskPromptStatesTodaysDateInUTC(t *testing.T) {
	prev := promptNow
	t.Cleanup(func() { promptNow = prev })
	promptNow = func() time.Time { return time.Date(2031, 2, 3, 23, 30, 0, 0, time.FixedZone("west", -5*3600)) }

	got := taskPrompt("do it", "", "", "")

	if !strings.Contains(got, "Today is 2031-02-04 (UTC).") {
		t.Errorf("prompt = %q", got)
	}
}

func TestSystemPromptSaysNotToReReadAfterEditAndToTestNarrowlyFirst(t *testing.T) {
	for _, want := range []string{"do not read the file again", "narrowest test", "only a few attempts"} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
}

func TestRepoInstructionsAreWrappedAndSayNotToReadThemAgain(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "AGENTS.md"), "Use tabs.")

	got := repoInstructions(ws, ws)

	open, body, end := strings.Index(got, "<repository_instructions>"), strings.Index(got, "Use tabs."), strings.Index(got, "</repository_instructions>")
	if open < 0 || body < open || end < body {
		t.Errorf("instructions not wrapped: %q", got)
	}
	if !strings.Contains(got, "do not read them again") {
		t.Errorf("header lacks the do-not-reread note: %q", got)
	}
}

func TestTruncatedRepoInstructionsStillCloseTheirDelimiter(t *testing.T) {
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "AGENTS.md"), strings.Repeat("x", repoInstructionsMaxBytes*2))

	got := repoInstructions(ws, ws)

	if !strings.Contains(got, "</repository_instructions>") || !strings.HasSuffix(got, "(instructions truncated)\n") {
		t.Errorf("tail = %q", got[len(got)-80:])
	}
}
