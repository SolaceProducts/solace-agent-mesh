// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func enableAgentMemory(t *testing.T, core *entrypoint.GatewayCore) {
	t.Helper()
	flags := features.NewRegistry()
	if err := features.LoadFlags(flags); err != nil {
		t.Fatalf("load flags: %v", err)
	}
	flags.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	core.SetServices(runtime.NewRuntime(core.Services().Broker(), nil, runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(flags)).Services())
}

func registerMemoryAgent(t *testing.T, core *entrypoint.GatewayCore, reply fakeRPCAgentReply) {
	t.Helper()
	core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
		Name:         memoryTestAgent,
		Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
	})
	startFakeRPCAgent(t, core, memoryTestAgent, reply)
}

func TestAStaleReviewVersionAnswers409OnBothVersionsAndLeavesTheProposalPending(t *testing.T) {
	cases := []struct {
		name    string
		target  string
		body    string
		listing string
	}{
		{"v1", "/api/v1/memory-reviews/%s", `{"agentName":%q,"version":%d,"state":%q}`, pathMemoryReviews},
		{"v2", chatv2.Prefix + "/memoryReviews/%s", `{"agentId":%q,"version":%d,"state":%q}`, chatv2.Prefix + "/memoryReviews"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			svc := newMemoryService()
			mux, _ := memorySetup(t, memoryAgentReply(svc))
			h := svc.ForUser(ctx, "alice", memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
			proposed, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing_usage table")
			if err != nil {
				t.Fatalf("AddTo(agent): %v", err)
			}
			target := fmt.Sprintf(tc.target, proposed.ID)
			for _, state := range []string{"approved", "rejected"} {
				body := fmt.Sprintf(tc.body, memoryTestAgent, proposed.Version+1, state)
				expectStatus(t, serveMemory(t, mux, "", "PATCH", target, body), http.StatusConflict)
			}
			pending, err := svc.PendingKnowledge(ctx)
			if err != nil || len(pending) != 1 {
				t.Errorf("pending proposals after the stale decisions = %d, %v; want the proposal still waiting", len(pending), err)
			}
		})
	}
}

func TestAReviewDecisionOnANoteNoLongerPendingIsRefusedWith409(t *testing.T) {
	ctx := t.Context()
	svc := newMemoryService()
	mux, _ := memorySetup(t, memoryAgentReply(svc))
	h := svc.ForUser(ctx, "alice", memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
	proposed, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing_usage table")
	if err != nil {
		t.Fatalf("AddTo(agent): %v", err)
	}
	target := "/api/v1/memory-reviews/" + proposed.ID
	reject := fmt.Sprintf(`{"agentName":%q,"version":%d,"state":"rejected"}`, memoryTestAgent, proposed.Version)
	expectStatus(t, serveMemory(t, mux, "", "PATCH", target, reject), http.StatusOK)
	rejected, err := svc.PendingKnowledge(ctx)
	if err != nil || len(rejected) != 0 {
		t.Fatalf("pending after the rejection = %d, %v", len(rejected), err)
	}
	for _, state := range []string{"approved", "rejected"} {
		body := fmt.Sprintf(`{"agentName":%q,"version":%d,"state":%q}`, memoryTestAgent, proposed.Version+1, state)
		expectStatus(t, serveMemory(t, mux, "", "PATCH", target, body), http.StatusConflict)
	}
}

func TestAProjectRouteWhoseAccessCheckFailsAnswers500NotAnAllowOrADeny(t *testing.T) {
	svc := newMemoryService()
	mux, core := memorySetup(t, memoryAgentReply(svc))
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := store.NewProjectRepo(core.Store()).Create(t.Context(), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := core.Store().Close(); err != nil {
		t.Fatalf("close the gateway database: %v", err)
	}
	for _, tc := range []struct{ method, target string }{
		{"GET", "/api/v1/projects/" + project.ID + "/memories"},
		{"DELETE", "/api/v1/projects/" + project.ID + "/memories/0192e3a4-5b6c-7d8e-9f01-23456789abcd"},
		{"GET", chatv2.Prefix + "/projects/" + project.ID + "/memories"},
		{"DELETE", chatv2.Prefix + "/projects/" + project.ID + "/memories/0192e3a4-5b6c-7d8e-9f01-23456789abcd"},
	} {
		rec := serveMemory(t, mux, memoryAlice, tc.method, tc.target, "")
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s %s with an unreadable project store = %d, want 500", tc.method, tc.target, rec.Code)
		}
	}
}

func TestTheAuditPageHoldsTheLastHundredEvents(t *testing.T) {
	ctx := t.Context()
	svc := newMemoryService()
	mux, _ := memorySetup(t, memoryAgentReply(svc))
	for i := range 120 {
		if _, err := svc.AddByPerson(ctx, memoryAlice, agentmemory.Config{}, agentmemory.KindFact, fmt.Sprintf("Fact number %d about the team", i)); err != nil {
			t.Fatalf("AddByPerson %d: %v", i, err)
		}
	}
	rec := serveMemory(t, mux, memoryAlice, "GET", chatv2.Prefix+"/memories/audit?pageSize=100&pageNumber=1", "")
	expectStatus(t, rec, http.StatusOK)
	first := decodeBody[v2List[chatv2.MemoryAuditEvent]](t, rec)
	rec = serveMemory(t, mux, memoryAlice, "GET", chatv2.Prefix+"/memories/audit?pageSize=100&pageNumber=2", "")
	expectStatus(t, rec, http.StatusOK)
	second := decodeBody[v2List[chatv2.MemoryAuditEvent]](t, rec)
	if len(first.Data) != 100 || len(second.Data) != 0 {
		t.Errorf("audit events on page 1 and 2 = %d and %d, want 100 and 0: the trail holds the last hundred changes", len(first.Data), len(second.Data))
	}
}

func TestDeletingAProjectNoteAndPurgingAProjectAreAttributedToTheCaller(t *testing.T) {
	ctx := t.Context()
	svc := newMemoryService()
	adapter, _, _, _, _ := setupTestAdapterWithDB(t)
	core := adapter.core
	enableAgentMemory(t, core)
	registerMemoryAgent(t, core, memoryAgentReply(svc))

	projectRepo := store.NewProjectRepo(core.Store())
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := projectRepo.Create(ctx, project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	author := svc.ForUser(ctx, "carol", memoryTestAgent, agentmemory.Config{}, agentmemory.Source{ProjectID: project.ID})
	first, _, err := author.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
	if err != nil {
		t.Fatalf("AddTo(project): %v", err)
	}
	if _, _, secondErr := author.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme renews in May"); secondErr != nil {
		t.Fatalf("AddTo(project): %v", secondErr)
	}

	mh := &memoryHandler{core: core, projectRepo: projectRepo, logger: slog.New(slog.DiscardHandler)}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE "+pathProjectMemory, mh.handleDeleteProject)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/projects/"+project.ID+"/memories/"+first.ID, "", memoryAlice, ""))
	expectStatus(t, rec, http.StatusNoContent)

	ph := &projectHandler{core: core, projectRepo: projectRepo, sessRepo: store.NewSessionRepo(core.Store()), logger: slog.New(slog.DiscardHandler)}
	pmux := http.NewServeMux()
	pmux.HandleFunc("DELETE /api/v1/projects/{id}", ph.handleDelete)
	rec = httptest.NewRecorder()
	pmux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/projects/"+project.ID, "", memoryAlice, ""))
	expectStatus(t, rec, http.StatusNoContent)

	trail, err := svc.AuditTrail(ctx, "carol", 20)
	if err != nil {
		t.Fatalf("AuditTrail: %v", err)
	}
	byAlice := 0
	for _, ev := range trail {
		if ev.Action == agentmemory.AuditDelete && ev.Scope.Kind == agentmemory.ScopeProject && ev.ActorType == agentmemory.ActorHuman && ev.ActorID == memoryAlice {
			byAlice++
		}
	}
	if byAlice != 2 {
		t.Errorf("carol's trail holds %d project deletions by %s, want 2 (one note, one purge): %+v", byAlice, memoryAlice, trail)
	}
}

func TestAV1MemoryRouteWithAnIdThatIsNoUUIDNeverReachesTheAgent(t *testing.T) {
	var calls atomic.Int32
	counting := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		calls.Add(1)
		return &a2a.Response{Result: struct{}{}}
	}
	mux, _ := memorySetup(t, counting)
	expectStatus(t, serveMemory(t, mux, memoryAlice, "DELETE", "/api/v1/memories/not-a-uuid", ""), http.StatusNotFound)
	expectStatus(t, serveMemory(t, mux, memoryAlice, "PATCH", "/api/v1/memories/not-a-uuid", `{"version":1,"kind":"fact","content":"Works in Lisbon"}`), http.StatusNotFound)
	if n := calls.Load(); n != 0 {
		t.Errorf("agent calls for an id that is no UUID = %d, want 0", n)
	}
}
