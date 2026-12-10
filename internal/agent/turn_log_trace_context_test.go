// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"regexp"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
)

var spanIDHex = regexp.MustCompile(`^[0-9a-f]{16}$`)

func TestTaskCompletedLogCarriesTheTurnSpanTraceID(t *testing.T) {
	exp := installTurnTestTracing(t)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(logging.NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json")))
	t.Cleanup(func() { slog.SetDefault(prev) })
	agent, _, _ := newTestAgent()

	processWithUser(t, agent, "task-log-trace", "hello")

	turn := requireOneTurnSpan(t, exp, "task-log-trace")
	var found map[string]any
	sc := bufio.NewScanner(&buf)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			continue
		}
		if rec["message"] == "task completed" {
			found = rec
		}
	}
	if found == nil {
		t.Fatalf("no \"task completed\" log line captured:\n%s", buf.String())
	}
	if got, want := found["trace_id"], turn.SpanContext.TraceID().String(); got != want {
		t.Errorf("trace_id = %v, want the turn span's trace id %s", got, want)
	}
	spanID, _ := found["span_id"].(string)
	if !spanIDHex.MatchString(spanID) {
		t.Errorf("span_id = %q, want 16 lowercase hex chars", spanID)
	}
}
