// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func runOneEdit(t *testing.T, content string, args map[string]any) (string, string) {
	t.Helper()
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, "f.txt"), content)
	m := &scriptedModel{replies: []sdk.ChatResult{
		toolTurn(call("1", "edit", args)),
		{Content: "done", FinishReason: "stop"},
	}}
	invoke(t, ws, m, map[string]any{"task": "edit f.txt"})
	got, err := os.ReadFile(filepath.Join(ws, "f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return toolResults(m.calls[len(m.calls)-1])["1"], string(got)
}

func TestAnEditThatNeededReindentingTellsTheModelToCheckTheSpot(t *testing.T) {
	result, _ := runOneEdit(t, "if a {\n\tx = 1\n}\n", map[string]any{"path": "f.txt", "old_string": "    x = 1", "new_string": "    x = 2"})
	if !strings.Contains(result, "indentation was adjusted") {
		t.Errorf("result = %q", result)
	}
}

func TestAnEditThatNeededQuoteFoldingTellsTheModelToCheckTheSpot(t *testing.T) {
	result, _ := runOneEdit(t, "say “hi”\n", map[string]any{"path": "f.txt", "old_string": `say "hi"`, "new_string": `say "yo"`})
	if !strings.Contains(result, "typographic") {
		t.Errorf("result = %q", result)
	}
}

func TestAnExactEditCarriesNoLooseMatchNotice(t *testing.T) {
	result, _ := runOneEdit(t, "a\nb\n", map[string]any{"path": "f.txt", "old_string": "a", "new_string": "c"})
	if strings.Contains(result, "did not match exactly") {
		t.Errorf("result = %q", result)
	}
}

func TestAMissShowsTheFileLinesAroundTheFirstLineMatch(t *testing.T) {
	content := "l1\nl2\nl3\nl4\nfunc a() {\n\treturn 1\n}\nl8\nl9\nl10\nl11\n"
	_, _, err := replaceInContent(content, "func a() {\n\treturn 2\n}", "z", false)
	if err == nil {
		t.Fatal("expected a miss")
	}
	for _, want := range []string{"line 5", "2: l2", "5: func a() {", "6: \treturn 1", "7: }", "9: l9"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("hint lacks %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "10: l10") || strings.Contains(err.Error(), "1: l1\n") {
		t.Errorf("hint reaches past its window:\n%v", err)
	}
}

func TestAMissHintShowsAtMostFortyLines(t *testing.T) {
	var b strings.Builder
	for range 100 {
		b.WriteString("row\n")
	}
	old := "row\n" + strings.Repeat("other\n", 60)
	_, _, err := replaceInContent(b.String(), old, "z", false)
	if err == nil {
		t.Fatal("expected a miss")
	}
	if n := strings.Count(err.Error(), ": row"); n > 40 {
		t.Errorf("hint shows %d lines", n)
	}
}

func TestAnLFNewStringIsWrittenWithCRLFInACRLFFile(t *testing.T) {
	_, got := runOneEdit(t, "a\r\nb\r\nc\r\n", map[string]any{"path": "f.txt", "old_string": "a\nb", "new_string": "x\ny\nz"})
	if got != "x\r\ny\r\nz\r\nc\r\n" {
		t.Errorf("file = %q", got)
	}
}

func TestAnLFOldStringMatchesACRLFFileWithoutALooseMatchNotice(t *testing.T) {
	updated, n, kind, err := replaceInContentKind("a\r\nb\r\n", "a\nb", "c", false)
	if err != nil || n != 1 || kind != "" || updated != "c\r\n" {
		t.Errorf("got %q, %d, %q, %v", updated, n, kind, err)
	}
}

func TestAnLFFileKeepsLFWhenNewStringHasCRLF(t *testing.T) {
	_, got := runOneEdit(t, "a\nb\n", map[string]any{"path": "f.txt", "old_string": "a", "new_string": "x\r\ny"})
	if got != "x\ny\nb\n" {
		t.Errorf("file = %q", got)
	}
}
