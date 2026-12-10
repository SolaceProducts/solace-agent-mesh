// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
)

func TestTheReviewListCanBeNarrowedToOneAgent(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{"v1", pathMemoryReviews + "?agentName=billing_agent"},
		{"v2", chatv2.Prefix + "/memoryReviews?agentId=billing_agent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			svc := newMemoryService()
			mux, _ := memorySetup(t, memoryAgentReply(svc))
			for _, agent := range []string{"billing_agent", "support_agent"} {
				h := svc.ForUser(ctx, "alice", agent, agentmemory.Config{}, agentmemory.Source{})
				if _, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data of "+agent+" lives in the usage table"); err != nil {
					t.Fatalf("AddTo(agent) for %s: %v", agent, err)
				}
			}
			rec := serveMemory(t, mux, "", "GET", tc.target, "")
			expectStatus(t, rec, http.StatusOK)
			var agents []string
			if tc.name == "v1" {
				for _, e := range decodeBody[PaginatedResponse[MemoryEntryResponse]](t, rec).Data {
					agents = append(agents, e.AgentName)
				}
			} else {
				for _, e := range decodeBody[v2List[chatv2.MemoryEntry]](t, rec).Data {
					if e.AgentID != nil {
						agents = append(agents, *e.AgentID)
					}
				}
			}
			if len(agents) != 1 || agents[0] != "billing_agent" {
				t.Errorf("review list for billing_agent holds notes of %v, want only billing_agent's", agents)
			}
		})
	}
}
