// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build linux

package str

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

const dumpableHelperEnv = "SAM_STR_TEST_DUMPABLE_HELPER"

func TestDisableProcessInspection_HelperProcess(t *testing.T) {
	if os.Getenv(dumpableHelperEnv) != "1" {
		t.Skip("helper process for TestDisableProcessInspection_HidesEnvironFromSameUser")
	}
	if err := DisableProcessInspection(); err != nil {
		fmt.Printf("error=%v\n", err)
		os.Exit(1)
	}
	dumpable, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil {
		fmt.Printf("error=%v\n", err)
		os.Exit(1)
	}
	fmt.Printf("dumpable=%d\n", dumpable)
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestDisableProcessInspection_HidesEnvironFromSameUser(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDisableProcessInspection_HelperProcess$")
	cmd.Env = append(os.Environ(), dumpableHelperEnv+"=1", "GORACE=atexit_sleep_ms=0")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read helper output: %v", err)
	}
	if line != "dumpable=0\n" {
		t.Errorf("helper after DisableProcessInspection() reported %q, want %q", line, "dumpable=0\n")
	}

	if os.Geteuid() == 0 {
		t.Skip("root bypasses the ptrace access check on /proc/<pid>/environ")
	}
	environ := "/proc/" + strconv.Itoa(cmd.Process.Pid) + "/environ"
	if _, err := os.ReadFile(environ); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("os.ReadFile(%s) error = %v, want %v", environ, err, fs.ErrPermission)
	}
}
