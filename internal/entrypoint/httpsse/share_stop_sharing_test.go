// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

func TestShareLink_StopSharingCutsEveryoneOffAndTheNextShareIsANewLink(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessOrganization)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodDelete, "/api/v1/share/"+link.ShareID, "", link.UserID, accessTestOwnerEmail))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/share/%s = %d: %s", link.ShareID, rec.Code, rec.Body.String())
	}

	for _, viewer := range []struct{ userID, email string }{{"u2", accessTestInvitee}, {"u3", accessTestColleague}} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ShareID, "", viewer.userID, viewer.email))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET /api/v1/share/%s as %s after stop sharing = %d, want %d", link.ShareID, viewer.email, rec.Code, http.StatusNotFound)
		}
	}

	again := createShareAs(t, mux, link.SessionID, link.UserID, accessTestOwnerEmail, "")
	if again.ID == link.ShareID {
		t.Fatalf("POST /api/v1/share/%s after stop sharing reused share id %s, want a new one", link.SessionID, again.ID)
	}
	users, err := h.linkUserRepo.ListByShareID(t.Context(), again.ID)
	if err != nil || len(users) != 0 {
		t.Fatalf("invitees on the new link = %v, %v; want none", users, err)
	}
}
