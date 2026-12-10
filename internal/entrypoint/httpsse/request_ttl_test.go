// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/sessioncontrol"
)

func TestAMemoryCallExpiresOnTheQueueWhenItsWaitEnds(t *testing.T) {
	const wait = 5 * time.Second
	_, logger := newLogCapture()
	mux, core := memorySetupWith(t, memoryAgentReply(newMemoryService()), logger, wait)

	if rec := serveMemory(t, mux, memoryAlice, http.MethodGet, pathMemories, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200; body %s", rec.Code, rec.Body.String())
	}

	ttl, seen := observedRequestTTL(core, memorycontrol.MethodList)
	if !seen || ttl < wait-time.Second || ttl > wait {
		t.Errorf("TTL of the memory request = %v (seen %v), want what is left of the %v wait (4s to 5s)", ttl, seen, wait)
	}
}

func TestACompactionCallCarriesNoTTLExactlyAsBefore(t *testing.T) {
	const agentName = "agent-ttl"
	reply := func(*a2a.Request) *a2a.Response {
		return &a2a.Response{Result: sessioncontrol.Result{SummarizedMessagesCount: 1}}
	}
	mux, h, sessRepo, _, _ := compactSetup(t, agentName, reply)
	sid := seedCompactSession(t, sessRepo, agentName, "sam_dev_user")
	req := httptest.NewRequest("POST", "/api/v1/sessions/"+sid+"/compact", strings.NewReader(`{"targetPercent": 50}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("compact = %d, want 200; body %s", rec.Code, rec.Body.String())
	}

	ttl, seen := observedRequestTTL(h.core, sessioncontrol.MethodCompact)
	if !seen || ttl != 0 {
		t.Errorf("TTL of the compaction request = %v (seen %v), want none", ttl, seen)
	}
}
