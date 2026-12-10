// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestTheAuditTrailAnswersTwoHundredEventsAtMost(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	limits := agentmemory.Config{MaxEntries: 1000, MaxTotalChars: 1000000}
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, limits, slog.New(slog.DiscardHandler))
	for i := range 250 {
		if _, err := svc.AddByPerson(ctx, "alice", limits, agentmemory.KindFact, fmt.Sprintf("Fact number %d about the team", i)); err != nil {
			t.Fatalf("AddByPerson %d: %v", i, err)
		}
	}
	count := func(params string) int {
		t.Helper()
		var raw json.RawMessage
		if params != "" {
			raw = json.RawMessage(params)
		}
		res, extErr := handlers[MethodAudit](ctx, extensions.RequestInfo{UserID: "alice"}, raw)
		if extErr != nil {
			t.Fatalf("memory/audit %q: %+v", params, extErr)
		}
		result, ok := res.(AuditResult)
		if !ok {
			t.Fatalf("memory/audit result = %T, want AuditResult", res)
		}
		return len(result.Events)
	}
	cases := []struct {
		params string
		want   int
	}{
		{"", 200},
		{`{}`, 200},
		{`{"limit":500}`, 200},
		{`{"limit":200}`, 200},
		{`{"limit":199}`, 199},
		{`{"limit":5}`, 5},
		{`{"limit":-3}`, 200},
	}
	for _, tc := range cases {
		if got := count(tc.params); got != tc.want {
			t.Errorf("memory/audit with %q returned %d events, want %d", tc.params, got, tc.want)
		}
	}
}
