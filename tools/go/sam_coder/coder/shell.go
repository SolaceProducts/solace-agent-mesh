// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	shellDefaultTimeout = 120 * time.Second
	shellMaxTimeout     = 600 * time.Second
	shellOutputHead     = 10 << 10
	shellOutputTail     = 20 << 10
	shellSpillMaxBytes  = 8 << 20
	shellSpillDir       = "shell-output"
)

var shellForcedEnv = []string{
	"PAGER=cat",
	"GIT_PAGER=cat",
	"GH_PAGER=cat",
	"NO_COLOR=1",
	"TERM=dumb",
	"LANG=C.UTF-8",
	"LC_CTYPE=C.UTF-8",
	"LC_ALL=C.UTF-8",
}

var execCommand = exec.CommandContext

type ShellResult struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Output   string `json:"output"`
	Duration string `json:"duration"`
}

func (r ShellResult) String() string {
	status := fmt.Sprintf("exit code %d", r.ExitCode)
	if r.TimedOut {
		status = "timed out"
	}
	return fmt.Sprintf("%s after %s\n%s", status, r.Duration, r.Output)
}

func runShell(ctx context.Context, dir, command string, timeoutSeconds int, env []string) ShellResult {
	shell := "bash"
	if _, err := exec.LookPath(shell); err != nil {
		shell = "sh"
	}
	return runArgv(ctx, dir, command, []string{shell, "-c", command}, timeoutSeconds, env)
}

func runShellUnsaved(ctx context.Context, dir, command string, timeoutSeconds int, env []string) ShellResult {
	shell := "bash"
	if _, err := exec.LookPath(shell); err != nil {
		shell = "sh"
	}
	return runArgvCapture(ctx, dir, command, []string{shell, "-c", command}, timeoutSeconds, env, 0)
}

func runArgv(ctx context.Context, dir, command string, argv []string, timeoutSeconds int, env []string) ShellResult {
	return runArgvCapture(ctx, dir, command, argv, timeoutSeconds, env, shellSpillMaxBytes)
}

func runArgvCapture(ctx context.Context, dir, command string, argv []string, timeoutSeconds int, env []string, spillCap int) ShellResult {
	timeout := shellDefaultTimeout
	if timeoutSeconds > 0 {
		timeout = min(time.Duration(timeoutSeconds)*time.Second, shellMaxTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	program, err := lookPathIn(argv[0], env)
	if err != nil {
		return ShellResult{Command: command, ExitCode: -1, Output: err.Error(), Duration: "0s"}
	}
	cmd := execCommand(ctx, program, argv[1:]...)
	cmd.Dir = dir
	base := env
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = append(append([]string{}, base...), shellForcedEnv...)
	out := &outputCapture{dir: dir, headCap: shellOutputHead, tailCap: shellOutputTail, spillCap: spillCap}
	cmd.Stdout = out
	cmd.Stderr = out
	configureProcessGroup(cmd)
	cmd.WaitDelay = 5 * time.Second

	start := time.Now()
	err = cmd.Run()
	killProcessGroup(cmd)
	res := ShellResult{
		Command:  command,
		Duration: time.Since(start).Round(time.Millisecond).String(),
		Output:   out.result(),
	}
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		res.TimedOut = true
		res.ExitCode = -1
	case errors.As(err, &exitErr):
		res.ExitCode = exitErr.ExitCode()
	case err != nil:
		res.ExitCode = -1
		res.Output = err.Error()
	}
	return res
}

type outputCapture struct {
	mu       sync.Mutex
	dir      string
	headCap  int
	tailCap  int
	spillCap int
	head     []byte
	tail     []byte
	total    int
	newlines int
	last     byte
	spill    *os.File
	spilled  int
	spillRel string
	done     bool
}

func (c *outputCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if !c.done && c.spillCap > 0 && c.spill == nil && c.spillRel == "" && c.total+len(p) > c.headCap+c.tailCap {
		c.openSpill()
	}
	if c.spill != nil && c.spilled < c.spillCap {
		chunk := p[:min(len(p), c.spillCap-c.spilled)]
		if n, err := c.spill.Write(chunk); err != nil {
			c.closeSpill()
		} else {
			c.spilled += n
		}
	}
	c.total += len(p)
	c.newlines += bytes.Count(p, []byte{'\n'})
	c.last = p[len(p)-1]
	rest := p
	if room := c.headCap - len(c.head); room > 0 {
		take := min(room, len(rest))
		c.head = append(c.head, rest[:take]...)
		rest = rest[take:]
	}
	if len(rest) > 0 {
		c.tail = append(c.tail, rest...)
		if len(c.tail) > 2*c.tailCap {
			c.tail = append([]byte(nil), c.tail[len(c.tail)-c.tailCap:]...)
		}
	}
	return len(p), nil
}

func (c *outputCapture) openSpill() {
	if ensureStateDir(c.dir) != nil {
		c.spillRel = "-"
		return
	}
	dir := filepath.Join(stateDir(c.dir), shellSpillDir)
	if os.MkdirAll(dir, 0o700) != nil {
		c.spillRel = "-"
		return
	}
	f, err := os.CreateTemp(dir, "bash-*.txt")
	if err != nil {
		c.spillRel = "-"
		return
	}
	if _, err := f.Write(append(append([]byte(nil), c.head...), c.tail...)); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		c.spillRel = "-"
		return
	}
	c.spilled = len(c.head) + len(c.tail)
	c.spill = f
	c.spillRel = filepath.ToSlash(filepath.Join(stateDirName, shellSpillDir, filepath.Base(f.Name())))
}

func (c *outputCapture) closeSpill() {
	if c.spill != nil {
		_ = c.spill.Close()
		c.spill = nil
	}
}

func (c *outputCapture) result() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = true
	c.closeSpill()
	if c.total <= c.headCap+c.tailCap {
		return string(c.head) + string(c.tail)
	}
	tail := c.tail
	if len(tail) > c.tailCap {
		tail = tail[len(tail)-c.tailCap:]
	}
	head := c.head
	for i := 1; i <= min(utf8.UTFMax, len(head)); i++ {
		if utf8.RuneStart(head[len(head)-i]) {
			if !utf8.FullRune(head[len(head)-i:]) {
				head = head[:len(head)-i]
			}
			break
		}
	}
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	lines := c.newlines
	if c.last != '\n' {
		lines++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[output cut: %d bytes and %d lines in all, middle left out]\n", c.total, lines)
	b.Write(head)
	fmt.Fprintf(&b, "\n… (%d bytes omitted) …\n", c.total-len(head)-len(tail))
	b.Write(tail)
	if c.spillRel != "" && c.spillRel != "-" {
		if c.spilled < c.total {
			fmt.Fprintf(&b, "\n[the first %d bytes are saved in %s: grep it with that file as the path, or read it in parts]", c.spilled, c.spillRel)
		} else {
			fmt.Fprintf(&b, "\n[all of it is saved in %s: grep it with that file as the path, or read it in parts]", c.spillRel)
		}
	}
	return b.String()
}

func lookPathIn(name string, env []string) (string, error) {
	if env == nil || strings.ContainsRune(name, filepath.Separator) {
		return exec.LookPath(name)
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: not found on PATH", name)
}

func headTail(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}
	cut, resume := head, len(s)-tail
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	for resume < len(s) && !utf8.RuneStart(s[resume]) {
		resume++
	}
	return s[:cut] + fmt.Sprintf("\n… (%d bytes omitted) …\n", resume-cut) + s[resume:]
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
