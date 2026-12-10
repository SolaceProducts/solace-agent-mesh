// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !windows

package coder

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestShellOutputUnderTheCapIsReturnedUnchanged(t *testing.T) {
	dir := t.TempDir()
	res := runShell(context.Background(), dir, "printf 'one\\ntwo\\n'", 10, nil)
	if res.Output != "one\ntwo\n" {
		t.Errorf("output = %q", res.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, stateDirName, shellSpillDir)); err == nil {
		t.Error("a short output was saved to a file")
	}
}

func TestShellOutputOverTheCapStartsWithItsSizeAndKeepsBothEnds(t *testing.T) {
	dir := t.TempDir()
	res := runShell(context.Background(), dir, "seq 1 20000", 20, nil)
	first := strings.SplitN(res.Output, "\n", 2)[0]
	if !strings.Contains(first, "20000 lines") || !strings.Contains(first, "cut") {
		t.Errorf("header = %q", first)
	}
	if !strings.Contains(res.Output, "\n1\n2\n") || !strings.Contains(res.Output, "\n20000\n") {
		t.Error("head or tail of the output is missing")
	}
	if len(res.Output) > shellOutputHead+shellOutputTail+1024 {
		t.Errorf("output is %d bytes", len(res.Output))
	}
}

func TestShellOutputOverTheCapIsSavedWhole(t *testing.T) {
	dir := t.TempDir()
	res := runShell(context.Background(), dir, "seq 1 20000", 20, nil)
	files, err := filepath.Glob(filepath.Join(dir, stateDirName, shellSpillDir, "*.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files = %v, %v", files, err)
	}
	if !strings.Contains(res.Output, stateDirName+"/"+shellSpillDir+"/"+filepath.Base(files[0])) {
		t.Errorf("output does not name the saved file: %q", res.Output[max(0, len(res.Output)-200):])
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var want strings.Builder
	for i := 1; i <= 20000; i++ {
		want.WriteString(strconv.Itoa(i) + "\n")
	}
	if string(data) != want.String() {
		t.Errorf("saved %d bytes, want %d", len(data), want.Len())
	}
}

func TestShellOutputBeyondTheSaveLimitSaysHowMuchWasSaved(t *testing.T) {
	dir := t.TempDir()
	c := &outputCapture{dir: dir, headCap: 10, tailCap: 10, spillCap: 50}
	for range 20 {
		if _, err := c.Write([]byte("0123456789\n")); err != nil {
			t.Fatal(err)
		}
	}
	out := c.result()
	if !strings.Contains(out, "the first 50 bytes are saved") {
		t.Errorf("output = %q", out)
	}
}

func TestShellOutputCutNeverSplitsACharacter(t *testing.T) {
	c := &outputCapture{dir: t.TempDir(), headCap: 10, tailCap: 10, spillCap: 1 << 10}
	if _, err := c.Write([]byte(strings.Repeat("é", 40))); err != nil {
		t.Fatal(err)
	}
	out := c.result()
	if strings.ContainsRune(out, '\ufffd') {
		t.Errorf("output has a broken character: %q", out)
	}
}

func TestShellCommandsRunWithNonInteractiveSettings(t *testing.T) {
	res := runShell(context.Background(), t.TempDir(), "echo $PAGER $GIT_PAGER $GH_PAGER $NO_COLOR $TERM $LC_ALL", 10, []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm"})
	if got := strings.TrimSpace(res.Output); got != "cat cat cat 1 dumb C.UTF-8" {
		t.Errorf("output = %q", got)
	}
}

func TestShellCommandsStillInheritTheEnvironmentWhenNoneIsGiven(t *testing.T) {
	t.Setenv("SAM_CODER_PARITY_MARKER", "present")
	res := runShell(context.Background(), t.TempDir(), "echo $SAM_CODER_PARITY_MARKER $PAGER", 10, nil)
	if got := strings.TrimSpace(res.Output); got != "present cat" {
		t.Errorf("output = %q", got)
	}
}

func TestSavedCommandOutputCannotBeChanged(t *testing.T) {
	ws := &workspace{root: t.TempDir()}
	runShell(context.Background(), ws.root, "seq 1 20000", 20, nil)
	files, err := filepath.Glob(filepath.Join(ws.root, stateDirName, shellSpillDir, "*.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("saved files = %v, %v", files, err)
	}
	path := stateDirName + "/" + shellSpillDir + "/" + filepath.Base(files[0])
	if _, err := ws.write(path, "overwritten"); err == nil {
		t.Errorf("the model overwrote %s", path)
	}
}

func TestVerifyOutputIsNotSaved(t *testing.T) {
	dir := t.TempDir()
	res := runShellUnsaved(context.Background(), dir, "seq 1 20000", 20, nil)
	if strings.Contains(res.Output, "saved in") {
		t.Errorf("verify output names a saved file: %q", res.Output[len(res.Output)-200:])
	}
	if _, err := os.Stat(filepath.Join(dir, stateDirName, shellSpillDir)); err == nil {
		t.Error("verify output was saved to a file")
	}
}
