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
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	memoryRoutesV2Prefix = "/api/v2/chat"
	memoryAlice          = "alice"
	memoryBob            = "bob"
)

func memoryRoutesSetup(t *testing.T, svc *agentmemory.Service) *http.ServeMux {
	t.Helper()
	adapter, _, _, _, _ := setupTestAdapterWithDB(t)
	core := adapter.core
	core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
		Name:         memoryTestAgent,
		Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
	})
	startFakeRPCAgent(t, core, memoryTestAgent, memoryAgentReply(svc))
	mux := http.NewServeMux()
	adapter.registerMemoryRoutes(mux, &memoryHandler{core: core, projectRepo: store.NewProjectRepo(core.Store()), logger: slog.New(slog.DiscardHandler)})
	return mux
}

func serveMemoryAs(mux http.Handler, userID string, scopes []string, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	subject := auth.NewTestSubject(auth.SubjectFields{UserID: userID, Authenticated: true, AuthMethod: "test", Scopes: scopes})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req.WithContext(auth.ContextWithSubject(req.Context(), subject)))
	return rec
}

func TestMemoryReviewRoutes_ApprovalNeedsReadAndUpdate(t *testing.T) {
	svc := newMemoryService()
	mux := memoryRoutesSetup(t, svc)
	proposer := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
	families := []struct {
		name, list, item, patchBody string
	}{
		{"v1", pathMemoryReviews, pathMemoryReviews + "/%s", `{"agentName":%q,"version":%d,"state":"approved"}`},
		{"v2", memoryRoutesV2Prefix + "/memoryReviews", memoryRoutesV2Prefix + "/memoryReviews/%s", `{"agentId":%q,"version":%d,"state":"approved"}`},
	}
	cases := []struct {
		name                string
		scopes              []string
		wantList, wantPatch int
	}{
		{"no scopes", nil, http.StatusForbidden, http.StatusForbidden},
		{"read only", []string{rbac.ScopeMemoryRead}, http.StatusOK, http.StatusForbidden},
		{"update only", []string{rbac.ScopeMemoryUpdate}, http.StatusForbidden, http.StatusForbidden},
		{"read and update", []string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}, http.StatusOK, http.StatusOK},
	}
	for _, fam := range families {
		for i, tc := range cases {
			t.Run(fam.name+" "+tc.name, func(t *testing.T) {
				proposed, _, err := proposer.AddTo(t.Context(), agentmemory.ScopeAgent, agentmemory.KindProcedure,
					fmt.Sprintf("Usage data for %s case %d lives in the billing table", fam.name, i))
				if err != nil {
					t.Fatalf("AddTo(agent scope): %v", err)
				}
				if got := serveMemoryAs(mux, "reviewer", tc.scopes, http.MethodGet, fam.list, "").Code; got != tc.wantList {
					t.Errorf("GET %s with %v: status = %d, want %d", fam.list, tc.scopes, got, tc.wantList)
				}
				body := fmt.Sprintf(fam.patchBody, memoryTestAgent, proposed.Version)
				target := fmt.Sprintf(fam.item, proposed.ID)
				rec := serveMemoryAs(mux, "reviewer", tc.scopes, http.MethodPatch, target, body)
				if rec.Code != tc.wantPatch {
					t.Errorf("PATCH %s with %v: status = %d, want %d, body = %s", target, tc.scopes, rec.Code, tc.wantPatch, rec.Body.String())
				}
				pending, err := svc.PendingKnowledge(t.Context())
				if err != nil {
					t.Fatalf("PendingKnowledge: %v", err)
				}
				stillPending := slices.ContainsFunc(pending, func(e agentmemory.Entry) bool { return e.ID == proposed.ID })
				if wantPending := tc.wantPatch != http.StatusOK; stillPending != wantPending {
					t.Errorf("after PATCH with %v: proposal pending = %v, want %v", tc.scopes, stillPending, wantPending)
				}
			})
		}
	}
}

func TestMemoryRoutes_OneUserCannotReachAnothersNotes(t *testing.T) {
	svc := newMemoryService()
	mux := memoryRoutesSetup(t, svc)
	alice := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
	families := []struct {
		name, list, item, patchBody string
	}{
		{"v1", pathMemories, pathMemories + "/%s", `{"version":%d,"content":"Prefers prices in dollars"}`},
		{"v2", memoryRoutesV2Prefix + "/memories", memoryRoutesV2Prefix + "/memories/%s", `{"version":%d,"content":"Prefers prices in dollars"}`},
	}
	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			note, _, err := alice.Add(t.Context(), agentmemory.KindPreference, "Prefers prices in euros, "+fam.name)
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			target := fmt.Sprintf(fam.item, note.ID)

			if rec := serveMemoryAs(mux, memoryBob, nil, http.MethodGet, fam.list, ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), note.ID) {
				t.Errorf("bob GET %s: status = %d, body = %s; want 200 without alice's note", fam.list, rec.Code, rec.Body.String())
			}
			if got := serveMemoryAs(mux, memoryBob, nil, http.MethodPatch, target, fmt.Sprintf(fam.patchBody, note.Version)).Code; got != http.StatusNotFound {
				t.Errorf("bob PATCH %s: status = %d, want 404", target, got)
			}
			if got := serveMemoryAs(mux, memoryBob, nil, http.MethodDelete, target, "").Code; got != http.StatusNotFound {
				t.Errorf("bob DELETE %s: status = %d, want 404", target, got)
			}
			if rec := serveMemoryAs(mux, memoryAlice, nil, http.MethodGet, fam.list, ""); !strings.Contains(rec.Body.String(), note.ID) {
				t.Errorf("alice GET %s after bob's attempts: body = %s, want her note", fam.list, rec.Body.String())
			}
			if got := serveMemoryAs(mux, memoryAlice, nil, http.MethodDelete, target, "").Code; got != http.StatusNoContent {
				t.Errorf("alice DELETE %s: status = %d, want 204", target, got)
			}
		})
	}
}

func TestMemoryRoutes_AreNotServedWithTheFlagOff(t *testing.T) {
	adapter, _, _, _, _ := setupTestAdapterWithDB(t)
	for _, target := range []string{"/api/v1/memories", "/api/v1/memories/settings", "/api/v1/memory-reviews", memoryRoutesV2Prefix + "/memories", memoryRoutesV2Prefix + "/memoryReviews"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("X-SAM-User-ID", memoryAlice)
		rec := httptest.NewRecorder()
		adapter.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s with agent_memory off: status = %d, want 404, body = %s", target, rec.Code, rec.Body.String())
		}
	}
}

func TestMemoryReviewRoutesListApprovedNotesAndLetAReviewerRevokeThem(t *testing.T) {
	svc := newMemoryService()
	mux := memoryRoutesSetup(t, svc)
	proposer := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
	scopes := []string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}
	families := []struct {
		name, list, item, body string
	}{
		{"v1", pathMemoryReviews, pathMemoryReviews + "/%s", `{"agentName":%q,"version":%d,"state":%q}`},
		{"v2", memoryRoutesV2Prefix + "/memoryReviews", memoryRoutesV2Prefix + "/memoryReviews/%s", `{"agentId":%q,"version":%d,"state":%q}`},
	}
	for _, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			proposed, _, err := proposer.AddTo(t.Context(), agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data for "+fam.name+" lives in the billing table")
			if err != nil {
				t.Fatalf("AddTo(agent): %v", err)
			}
			target := fmt.Sprintf(fam.item, proposed.ID)
			if rec := serveMemoryAs(mux, "reviewer", scopes, http.MethodPatch, target, fmt.Sprintf(fam.body, memoryTestAgent, proposed.Version, "approved")); rec.Code != http.StatusOK {
				t.Fatalf("approve: status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if rec := serveMemoryAs(mux, "reviewer", scopes, http.MethodGet, fam.list, ""); !strings.Contains(rec.Body.String(), proposed.ID) {
				t.Fatalf("GET %s after approval: body = %s; want the approved note listed so it can be revoked", fam.list, rec.Body.String())
			}
			if rec := serveMemoryAs(mux, "reviewer", scopes, http.MethodPatch, target, fmt.Sprintf(fam.body, memoryTestAgent, proposed.Version+1, "rejected")); rec.Code != http.StatusOK {
				t.Fatalf("revoke: status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if rec := serveMemoryAs(mux, "reviewer", scopes, http.MethodGet, fam.list, ""); strings.Contains(rec.Body.String(), proposed.ID) {
				t.Errorf("GET %s after the revoke: body = %s; want the note gone", fam.list, rec.Body.String())
			}
		})
	}
}

func TestReviewDecisionsAreAuditedUnderTheReviewerNotADefaultUser(t *testing.T) {
	svc := newMemoryService()
	mux := memoryRoutesSetup(t, svc)
	proposer := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{})
	scopes := []string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}
	families := []struct {
		name, item, body string
	}{
		{"v1", pathMemoryReviews + "/%s", `{"agentName":%q,"version":%d,"state":%q}`},
		{"v2", memoryRoutesV2Prefix + "/memoryReviews/%s", `{"agentId":%q,"version":%d,"state":%q}`},
	}
	for i, fam := range families {
		t.Run(fam.name, func(t *testing.T) {
			reviewer := fmt.Sprintf("reviewer-%d", i)
			proposed, _, err := proposer.AddTo(t.Context(), agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data for "+fam.name+" audit lives in the billing table")
			if err != nil {
				t.Fatalf("AddTo(agent): %v", err)
			}
			target := fmt.Sprintf(fam.item, proposed.ID)
			if rec := serveMemoryAs(mux, reviewer, scopes, http.MethodPatch, target, fmt.Sprintf(fam.body, memoryTestAgent, proposed.Version, "approved")); rec.Code != http.StatusOK {
				t.Fatalf("approve: status = %d, body = %s", rec.Code, rec.Body.String())
			}
			trail, err := svc.AuditTrail(t.Context(), memoryAlice, 50)
			if err != nil {
				t.Fatalf("AuditTrail: %v", err)
			}
			if !slices.ContainsFunc(trail, func(ev agentmemory.AuditEvent) bool {
				return ev.Action == agentmemory.AuditApprove && ev.EntryID == proposed.ID && ev.ActorID == reviewer
			}) {
				t.Errorf("audit trail %+v has no approve event by %q for %s", trail, reviewer, proposed.ID)
			}
		})
	}
}
