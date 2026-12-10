// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bootstrap

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestVolatileAgentMemoryStoreIsLoggedAtWarn(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	logAgentMemoryStore(logger, agentmemory.NewInMemoryStore())

	out := logs.String()
	if !strings.Contains(out, `"level":"WARN"`) || !strings.Contains(out, "lost on restart") || !strings.Contains(out, "pod") {
		t.Errorf("volatile store log = %s, want a WARN naming the restart and multi-pod consequences", out)
	}
}
