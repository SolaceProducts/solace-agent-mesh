// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestAnEntryIsInTheDigestOnlyWhenItsTurnAndReviewLetItIn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		entry agentmemory.Entry
		want  bool
	}{
		{"a note from the user's own turn", agentmemory.Entry{Origin: agentmemory.OriginUserTurn, ReviewState: agentmemory.ReviewNone}, true},
		{"a note a person typed in", agentmemory.Entry{Origin: agentmemory.OriginHumanEdit, ReviewState: agentmemory.ReviewNone}, true},
		{"a note saved from a tool result", agentmemory.Entry{Origin: agentmemory.OriginToolResult, ReviewState: agentmemory.ReviewNone}, false},
		{"an agent note still waiting for review", agentmemory.Entry{Origin: agentmemory.OriginUserTurn, ReviewState: agentmemory.ReviewPending}, false},
		{"an agent note a reviewer approved", agentmemory.Entry{Origin: agentmemory.OriginUserTurn, ReviewState: agentmemory.ReviewApproved}, true},
		{"an agent note a reviewer rejected", agentmemory.Entry{Origin: agentmemory.OriginUserTurn, ReviewState: agentmemory.ReviewRejected}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := EntryFrom(tc.entry).InDigest; got != tc.want {
				t.Errorf("InDigest = %v, want %v", got, tc.want)
			}
		})
	}
}
