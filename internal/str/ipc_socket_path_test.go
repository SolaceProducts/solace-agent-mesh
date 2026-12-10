// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestIPCSocketPath(t *testing.T) {
	t.Parallel()
	r := &SandboxRunner{}
	longBase := "/" + strings.Repeat("d", maxUnixSocketPath)
	firstCall := filepath.Join(longBase, "str-1", "w-1")
	secondCall := filepath.Join(longBase, "str-1", "w-2")

	first, second := r.ipcSocketPath(firstCall), r.ipcSocketPath(secondCall)
	if first == second {
		t.Fatalf("two calls with long work dirs share the socket %s", first)
	}
	for _, p := range []string{first, second} {
		if len(p) >= maxUnixSocketPath {
			t.Errorf("fallback socket path %q is %d bytes, want under %d", p, len(p), maxUnixSocketPath)
		}
	}
	if again := r.ipcSocketPath(firstCall); again != first {
		t.Errorf("the same work dir gave %s then %s", first, again)
	}

	short := "/tmp/sam-str-work/str-1/w-1"
	if got, want := r.ipcSocketPath(short), filepath.Join(short, "ipc.sock"); got != want {
		t.Errorf("short work dir socket = %s, want %s", got, want)
	}
}
