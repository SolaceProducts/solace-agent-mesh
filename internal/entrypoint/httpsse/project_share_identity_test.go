// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/sharing"
)

const (
	projectInviteeEmail = "alice@example.com"
	projectOutsideEmail = "eve@example.com"
)

func TestSharedProject_InviteeWhoseUserIDIsNotTheirEmailCanOpenIt(t *testing.T) {
	adapter, core, _, _, _ := setupTestAdapterWithDB(t)
	core.SetProjectSharingService(sharing.NewService(func() *store.DB { return core.Store() }))
	projectRepo := store.NewProjectRepo(core.Store())
	project := &store.Project{Name: "Shared Project", UserID: "owner"}
	if err := projectRepo.Create(context.Background(), project); err != nil {
		t.Fatalf("projectRepo.Create: %v", err)
	}
	ph := &projectHandler{core: adapter.core, projectRepo: projectRepo, logger: adapter.logger}
	sh := &projectShareHandler{core: adapter.core, projectRepo: projectRepo, logger: adapter.logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/projects", ph.handleList)
	mux.HandleFunc("GET /api/v1/projects/{id}", ph.handleGet)
	mux.HandleFunc("GET /api/v1/projects/{id}/shares", sh.handleGetShares)
	mux.HandleFunc("POST /api/v1/projects/{id}/shares", sh.handleCreateShares)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/projects/"+project.ID+"/shares", `{"shares":[{"userEmail":"`+projectInviteeEmail+`","accessLevel":"resource_viewer"}]}`, "owner", "owner@example.com"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/projects/%s/shares = %d %s, want 201", project.ID, rec.Code, rec.Body.String())
	}

	cases := []struct {
		name       string
		userID     string
		email      string
		wantStatus int
		wantListed bool
	}{
		{"an invitee signed in under an id that is not their email", "alice", projectInviteeEmail, http.StatusOK, true},
		{"an invitee whose id is their email", projectInviteeEmail, projectInviteeEmail, http.StatusOK, true},
		{"someone the project was not shared with", "eve", projectOutsideEmail, http.StatusNotFound, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/api/v1/projects/" + project.ID, "/api/v1/projects/" + project.ID + "/shares"} {
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, reqWithUser(http.MethodGet, path, "", tc.userID, tc.email))
				if rec.Code != tc.wantStatus {
					t.Errorf("GET %s as %s = %d %s, want %d", path, tc.userID, rec.Code, rec.Body.String(), tc.wantStatus)
				}
			}

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/projects", "", tc.userID, tc.email))
			var list PaginatedResponse[ProjectResponse]
			if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
				t.Fatalf("decode GET /api/v1/projects: %v", err)
			}
			listed := len(list.Data) == 1 && list.Data[0].ID == project.ID
			if listed != tc.wantListed {
				t.Errorf("GET /api/v1/projects as %s = %+v, want the shared project listed: %v", tc.userID, list.Data, tc.wantListed)
			}
		})
	}
}
