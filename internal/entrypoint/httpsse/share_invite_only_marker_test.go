// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const reservedPlaceholderEmail = "invite-only@placeholder.invalid"

func shareUsersAs(t *testing.T, mux *http.ServeMux, shareID, userID, email string) ShareUsersResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+shareID+"/users", "", userID, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/share/%s/users = %d: %s", shareID, rec.Code, rec.Body.String())
	}
	var resp ShareUsersResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode share users: %v", err)
	}
	return resp
}

func TestShareLink_APrivateLinkWithNobodyInvitedShowsNobodyAndRefusesOthers(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	sessionID := idgen.New()
	seedSession(t, sessRepo, accessTestOwner, sessionID, "Chat")
	link := createShareAs(t, mux, sessionID, accessTestOwner, accessTestOwnerEmail, `{"generalAccess":"invited"}`)

	if got := shareUsersAs(t, mux, link.ID, accessTestOwner, accessTestOwnerEmail); len(got.Users) != 0 {
		t.Fatalf("GET /api/v1/share/%s/users as the owner = %+v, want nobody", link.ID, got.Users)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ID+"/users",
		`{"shares":[{"userEmail":"`+reservedPlaceholderEmail+`","accessLevel":"resource_viewer"}]}`, accessTestOwner, accessTestOwnerEmail))
	var added BatchAddShareUsersResponse
	if err := json.NewDecoder(rec.Body).Decode(&added); err != nil || rec.Code != http.StatusOK || added.AddedCount != 0 {
		t.Fatalf("POST /api/v1/share/%s/users with the reserved address = %d %+v (%v), want 200 with nobody added", link.ID, rec.Code, added, err)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/share/"+link.ID+"/users",
		`{"userEmails":["`+reservedPlaceholderEmail+`"]}`, accessTestOwner, accessTestOwnerEmail))
	var removed BatchDeleteShareUsersResponse
	if err := json.NewDecoder(rec.Body).Decode(&removed); err != nil || rec.Code != http.StatusOK || removed.DeletedCount != 0 {
		t.Fatalf("DELETE /api/v1/share/%s/users with the reserved address = %d %+v (%v), want 200 with nobody removed", link.ID, rec.Code, removed, err)
	}

	stored, err := h.linkRepo.GetByID(t.Context(), link.ID)
	if err != nil || stored == nil {
		t.Fatalf("linkRepo.GetByID(%s) = %v, %v", link.ID, stored, err)
	}
	if ok, reason := h.checkAccess(t.Context(), stored, "u3", accessTestOutsider); ok {
		t.Fatalf("checkAccess(%s, %s) = true (%s), want refused", link.ID, accessTestOutsider, reason)
	}
}
