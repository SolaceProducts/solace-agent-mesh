// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func TestDeletingAProjectPurgesItsMemoryOnlyWithTheFlagOn(t *testing.T) {
	for _, flagOn := range []bool{true, false} {
		name := "flag off"
		if flagOn {
			name = "flag on"
		}
		t.Run(name, func(t *testing.T) {
			svc := newMemoryService()
			adapter, _, _, _, _ := setupTestAdapterWithDB(t)
			core := adapter.core
			core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
				Name:         memoryTestAgent,
				Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
			})
			startFakeRPCAgent(t, core, memoryTestAgent, memoryAgentReply(svc))
			flags := features.NewRegistry()
			if err := features.LoadFlags(flags); err != nil {
				t.Fatalf("load flags: %v", err)
			}
			flags.Register(features.Definition{Key: features.KeyAgentMemory, Default: flagOn})
			core.SetServices(runtime.NewRuntime(core.Services().Broker(), nil, runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(flags)).Services())

			projectRepo := store.NewProjectRepo(core.Store())
			project := &store.Project{Name: "Acme", UserID: memoryAlice}
			other := &store.Project{Name: "Globex", UserID: memoryAlice}
			for _, p := range []*store.Project{project, other} {
				if err := projectRepo.Create(t.Context(), p); err != nil {
					t.Fatalf("create project: %v", err)
				}
			}
			alice := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{ProjectID: project.ID})
			if _, _, err := alice.AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2"); err != nil {
				t.Fatalf("AddTo(project): %v", err)
			}
			globex := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{ProjectID: other.ID})
			if _, _, err := globex.AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Globex renews in May"); err != nil {
				t.Fatalf("AddTo(other project): %v", err)
			}

			ph := &projectHandler{core: core, projectRepo: projectRepo, sessRepo: store.NewSessionRepo(core.Store()), logger: slog.New(slog.DiscardHandler)}
			mux := http.NewServeMux()
			mux.HandleFunc("DELETE /api/v1/projects/{id}", ph.handleDelete)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/projects/"+project.ID, "", memoryAlice, ""))
			if rec.Code != http.StatusNoContent {
				t.Fatalf("DELETE project: status = %d, body = %s", rec.Code, rec.Body.String())
			}

			gone, err := svc.ProjectMemory(t.Context(), project.ID)
			if err != nil {
				t.Fatalf("ProjectMemory: %v", err)
			}
			if purged := len(gone) == 0; purged != flagOn {
				t.Errorf("notes left in the deleted project = %d, want purged = %v", len(gone), flagOn)
			}
			if kept, err := svc.ProjectMemory(t.Context(), other.ID); err != nil || len(kept) != 1 {
				t.Errorf("notes in another project = %d, %v; want them untouched", len(kept), err)
			}
		})
	}
}

func TestDeletingAProjectIsRefusedWhileItsMemoryCannotBePurged(t *testing.T) {
	failingAgent := func(code int) fakeRPCAgentReply {
		return func(*a2a.Request, a2a.UserProperties) *a2a.Response {
			return &a2a.Response{Error: &a2a.Error{Code: code, Message: "store is down"}}
		}
	}
	cases := []struct {
		name          string
		agent         fakeRPCAgentReply
		wantStatus    int
		wantNotesKept bool
		wantDeleted   bool
	}{
		{"the agent fails", failingAgent(extensions.CodeInternal), http.StatusBadGateway, true, false},
		{"no memory agent is up", nil, http.StatusServiceUnavailable, true, false},
		{"the caller has no memory", failingAgent(extensions.CodeForbidden), http.StatusNoContent, true, true},
		{"the agent answers with a conflict", failingAgent(extensions.CodeConflict), http.StatusConflict, true, false},
		{"the agent refuses the parameters", failingAgent(codeInvalidParams), http.StatusUnprocessableEntity, true, false},
		{"the agent does not know the method", failingAgent(extensions.CodeMethodNotFound), http.StatusBadGateway, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newMemoryService()
			adapter, _, _, _, _ := setupTestAdapterWithDB(t)
			core := adapter.core
			if tc.agent != nil {
				core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
					Name:         memoryTestAgent,
					Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
				})
				startFakeRPCAgent(t, core, memoryTestAgent, tc.agent)
			}
			flags := features.NewRegistry()
			if err := features.LoadFlags(flags); err != nil {
				t.Fatalf("load flags: %v", err)
			}
			flags.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
			core.SetServices(runtime.NewRuntime(core.Services().Broker(), nil, runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(flags)).Services())

			projectRepo := store.NewProjectRepo(core.Store())
			project := &store.Project{Name: "Acme", UserID: memoryAlice}
			if err := projectRepo.Create(t.Context(), project); err != nil {
				t.Fatalf("create project: %v", err)
			}
			alice := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{ProjectID: project.ID})
			if _, _, err := alice.AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2"); err != nil {
				t.Fatalf("AddTo(project): %v", err)
			}

			ph := &projectHandler{core: core, projectRepo: projectRepo, sessRepo: store.NewSessionRepo(core.Store()), logger: slog.New(slog.DiscardHandler)}
			mux := http.NewServeMux()
			mux.HandleFunc("DELETE /api/v1/projects/{id}", ph.handleDelete)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/projects/"+project.ID, "", memoryAlice, ""))
			if rec.Code != tc.wantStatus {
				t.Fatalf("DELETE project: status = %d, want %d, body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			kept, err := projectRepo.GetByID(t.Context(), project.ID)
			if deleted := err != nil || kept == nil; deleted != tc.wantDeleted {
				t.Errorf("project deleted = %v (%v), want %v: a project whose memory could not be purged stays, so the delete can be retried", deleted, err, tc.wantDeleted)
			}
			if notes, err := svc.ProjectMemory(t.Context(), project.ID); err != nil || (len(notes) == 1) != tc.wantNotesKept {
				t.Errorf("notes after the delete = %d, %v; want kept = %v", len(notes), err, tc.wantNotesKept)
			}
		})
	}
}
