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
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/google/go-cmp/cmp"
)

const (
	shareScopeCaller          = "sam_dev_user"
	shareScopeOrgSession      = "0190f5ee-1d2e-7f3a-9b4c-000000000001"
	shareScopeInvitedSession  = "0190f5ee-1d2e-7f3a-9b4c-000000000002"
	shareScopePrivateSession  = "0190f5ee-1d2e-7f3a-9b4c-000000000003"
	shareScopeForeignSession  = "0190f5ee-1d2e-7f3a-9b4c-000000000004"
	shareScopeUnsharedSession = "0190f5ee-1d2e-7f3a-9b4c-000000000005"
)

type shareScopeWireSession struct {
	ID         string  `json:"id"`
	ShareScope *string `json:"shareScope"`
}

func newShareScopeMux(t *testing.T) (*http.ServeMux, *store.DB) {
	t.Helper()
	adapter, core, sessRepo, chatRepo, sseRepo := setupTestAdapterWithDB(t)
	db := core.Store()
	ctx := context.Background()

	name := "Scope chat"
	for _, id := range []string{shareScopeOrgSession, shareScopeInvitedSession, shareScopePrivateSession, shareScopeForeignSession, shareScopeUnsharedSession} {
		if err := sessRepo.Create(ctx, &store.Session{ID: id, UserID: shareScopeCaller, Name: &name}); err != nil {
			t.Fatalf("Create session %s: %v", id, err)
		}
		seedChatTask(t, chatRepo, id)
	}

	linkRepo := store.NewSharedLinkRepo(db)
	links := []store.SharedLink{
		{ShareID: "org-share", SessionID: shareScopeOrgSession, UserID: shareScopeCaller, GeneralAccess: "organization"},
		{ShareID: "invited-share", SessionID: shareScopeInvitedSession, UserID: shareScopeCaller, GeneralAccess: "invited"},
		{ShareID: "private-share", SessionID: shareScopePrivateSession, UserID: shareScopeCaller, GeneralAccess: "invited"},
		{ShareID: "foreign-share", SessionID: shareScopeForeignSession, UserID: "someone-else", GeneralAccess: "organization"},
	}
	for i := range links {
		if err := linkRepo.Create(ctx, &links[i]); err != nil {
			t.Fatalf("Create link %s: %v", links[i].ShareID, err)
		}
	}
	if _, err := store.NewSharedLinkUserRepo(db).Add(ctx, &store.SharedLinkUser{
		ShareID: "invited-share", UserEmail: "viewer@example.com", AccessLevel: "resource_viewer", AddedAt: 1000, AddedByUserID: shareScopeCaller,
	}); err != nil {
		t.Fatalf("Add invitee: %v", err)
	}

	sessH := &sessionHandler{core: adapter.core, sessRepo: sessRepo, sseRepo: sseRepo, linkRepo: linkRepo, logger: adapter.logger}
	chatH := &chatTaskHandler{core: core, sessRepo: sessRepo, chatRepo: chatRepo, sseRepo: sseRepo, sessH: sessH, logger: adapter.logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/sessions", sessH.handleList)
	mux.HandleFunc("GET /api/v1/sessions/search", sessH.handleSearch)
	mux.HandleFunc("PATCH /api/v1/sessions/{id}", sessH.handleRename)
	mux.HandleFunc("PATCH /api/v1/sessions/{id}/project", sessH.handleAssignProject)
	apicontract.Mount(mux, chatv2.Prefix, sessH.chatV2Routes(chatH), chatV2Guard(originPolicy{}), nil)
	return mux, db
}

func TestSessionLists_ReportEachOwnedChatsShareScope(t *testing.T) {
	mux, _ := newShareScopeMux(t)
	want := map[string]string{
		shareScopeOrgSession:      "organization",
		shareScopeInvitedSession:  "invited",
		shareScopePrivateSession:  "private",
		shareScopeForeignSession:  "private",
		shareScopeUnsharedSession: "private",
	}
	tests := []struct {
		name string
		path string
	}{
		{name: "v1 list", path: "/api/v1/sessions?pageNumber=1&pageSize=20"},
		{name: "v1 search", path: "/api/v1/sessions/search?query=Scope"},
		{name: "v2 list", path: chatv2.Prefix + "/sessions?pageSize=20"},
		{name: "v2 search", path: chatv2.Prefix + "/sessions/search?query=Scope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, tt.path, nil), shareScopeCaller))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s, want 200", tt.path, rec.Code, rec.Body)
			}
			var body struct {
				Data []shareScopeWireSession `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode GET %s: %v", tt.path, err)
			}
			got := make(map[string]string, len(body.Data))
			for _, s := range body.Data {
				if s.ShareScope == nil {
					t.Fatalf("GET %s session %s shareScope = null, want a scope", tt.path, s.ID)
				}
				got[s.ID] = *s.ShareScope
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("GET %s shareScope by session mismatch (-want +got):\n%s", tt.path, diff)
			}
		})
	}
}

func TestSessionPatches_ReportTheChatsShareScope(t *testing.T) {
	mux, _ := newShareScopeMux(t)
	tests := []struct {
		name string
		path string
		body string
	}{
		{name: "v1 rename", path: "/api/v1/sessions/" + shareScopeOrgSession, body: `{"name":"Renamed scope chat"}`},
		{name: "v1 assign project", path: "/api/v1/sessions/" + shareScopeOrgSession + "/project", body: `{"projectId":null}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPatch, tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			mux.ServeHTTP(rec, withIdentity(req, shareScopeCaller))
			if rec.Code != http.StatusOK {
				t.Fatalf("PATCH %s = %d %s, want 200", tt.path, rec.Code, rec.Body)
			}
			var got shareScopeWireSession
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode PATCH %s: %v", tt.path, err)
			}
			if got.ShareScope == nil || *got.ShareScope != "organization" {
				t.Errorf("PATCH %s shareScope = %v, want %q", tt.path, got.ShareScope, "organization")
			}
		})
	}
}

func TestSessionLists_ReportNullShareScopeWhenItCannotBeRead(t *testing.T) {
	mux, db := newShareScopeMux(t)
	if _, err := db.ExecContext(context.Background(), `ALTER TABLE shared_links RENAME TO shared_links_unreadable`); err != nil {
		t.Fatalf("rename shared_links: %v", err)
	}
	tests := []struct {
		name string
		path string
	}{
		{name: "v1 list", path: "/api/v1/sessions?pageNumber=1&pageSize=20"},
		{name: "v2 list", path: chatv2.Prefix + "/sessions?pageSize=20"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, withIdentity(httptest.NewRequest(http.MethodGet, tt.path, nil), shareScopeCaller))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d %s, want 200", tt.path, rec.Code, rec.Body)
			}
			var body struct {
				Data []shareScopeWireSession `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode GET %s: %v", tt.path, err)
			}
			if len(body.Data) != 5 {
				t.Fatalf("GET %s returned %d sessions, want 5", tt.path, len(body.Data))
			}
			for _, s := range body.Data {
				if s.ShareScope != nil {
					t.Errorf("GET %s session %s shareScope = %q, want null", tt.path, s.ID, *s.ShareScope)
				}
			}
		})
	}
}
