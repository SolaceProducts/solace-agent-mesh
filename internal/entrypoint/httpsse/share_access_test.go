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
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	accessTestOwner      = "owner-1"
	accessTestOwnerEmail = "owner@example.com"
	accessTestInvitee    = "invitee@example.com"
	accessTestColleague  = "colleague@example.com"
	accessTestOutsider   = "outsider@other.example"

	orgShareBody     = `{"generalAccess":"organization"}`
	privateShareBody = `{"generalAccess":"invited"}`
)

func seedAccessLink(t *testing.T, h *shareLinkHandler, generalAccess string, domains *string, invitees ...string) *store.SharedLink {
	t.Helper()
	ctx := context.Background()
	link := &store.SharedLink{
		ShareID:               idgen.New(),
		SessionID:             idgen.New(),
		UserID:                accessTestOwner,
		IsPublic:              true,
		RequireAuthentication: true,
		AllowedDomains:        domains,
		GeneralAccess:         generalAccess,
	}
	if err := h.linkRepo.Create(ctx, link); err != nil {
		t.Fatalf("linkRepo.Create: %v", err)
	}
	for _, email := range invitees {
		if _, err := h.linkUserRepo.Add(ctx, &store.SharedLinkUser{
			ShareID:       link.ShareID,
			UserEmail:     email,
			AccessLevel:   accessLevelViewer,
			AddedByUserID: accessTestOwner,
		}); err != nil {
			t.Fatalf("linkUserRepo.Add(%s): %v", email, err)
		}
	}
	stored, err := h.linkRepo.GetByID(ctx, link.ShareID)
	if err != nil || stored == nil {
		t.Fatalf("linkRepo.GetByID(%s) = %v, %v", link.ShareID, stored, err)
	}
	return stored
}

func TestCheckAccess_InviteListAndGeneralAccess(t *testing.T) {
	h, _, _, _ := setupShareLinkTest(t)
	exampleDomain := "example.com"
	cases := []struct {
		name          string
		generalAccess string
		domains       *string
		invitees      []string
		callerID      string
		callerEmail   string
		wantOK        bool
		wantReason    string
	}{
		{"signed out caller is refused", store.GeneralAccessOrganization, nil, nil, "", "", false, accessReasonAuthRequired},
		{"organization link admits any signed-in user", store.GeneralAccessOrganization, nil, nil, "u2", accessTestColleague, true, accessReasonAuthenticated},
		{"organization link with domains admits a matching domain", store.GeneralAccessOrganization, &exampleDomain, nil, "u2", accessTestColleague, true, accessReasonDomainMatch},
		{"organization link with domains refuses another domain", store.GeneralAccessOrganization, &exampleDomain, nil, "u3", accessTestOutsider, false, accessReasonDomainMismatch},
		{"organization link with domains refuses a caller without email", store.GeneralAccessOrganization, &exampleDomain, nil, "u3", "", false, accessReasonInvalidEmail},
		{"organization link with invitees still admits a colleague", store.GeneralAccessOrganization, nil, []string{accessTestInvitee}, "u2", accessTestColleague, true, accessReasonAuthenticated},
		{"organization link with domains admits an invitee from another domain", store.GeneralAccessOrganization, &exampleDomain, []string{accessTestOutsider}, "u3", accessTestOutsider, true, accessReasonUserSpecific},
		{"invited link without invitees refuses everyone else", store.GeneralAccessInvited, nil, nil, "u2", accessTestColleague, false, accessReasonNotShared},
		{"invited link admits an invitee in any letter case", store.GeneralAccessInvited, nil, []string{accessTestInvitee}, "u4", "Invitee@Example.com", true, accessReasonUserSpecific},
		{"invited link refuses a colleague who is not invited", store.GeneralAccessInvited, nil, []string{accessTestInvitee}, "u2", accessTestColleague, false, accessReasonNotShared},
		{"invited link refuses a caller without email", store.GeneralAccessInvited, nil, []string{accessTestInvitee}, "u5", "", false, accessReasonNotShared},
		{"unknown general access is read as invited", "legacy", nil, nil, "u2", accessTestColleague, false, accessReasonNotShared},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link := seedAccessLink(t, h, tc.generalAccess, tc.domains, tc.invitees...)

			ok, reason := h.checkAccess(context.Background(), link, tc.callerID, tc.callerEmail)

			if ok != tc.wantOK || reason != tc.wantReason {
				t.Fatalf("checkAccess(%s, %q) = (%v, %q), want (%v, %q)", tc.callerID, tc.callerEmail, ok, reason, tc.wantOK, tc.wantReason)
			}
		})
	}
}

func TestShareLink_CreateGeneralAccess(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantAccess string
	}{
		{"no body keeps the previous release's link-only access", "", http.StatusCreated, store.GeneralAccessOrganization},
		{"the previous release's Copy Sharing Link body keeps its link-only access", `{"requireAuthentication":false}`, http.StatusCreated, store.GeneralAccessOrganization},
		{"invited is stored as asked", privateShareBody, http.StatusCreated, store.GeneralAccessInvited},
		{"organization is stored as asked", orgShareBody, http.StatusCreated, store.GeneralAccessOrganization},
		{"unknown value is refused", `{"generalAccess":"public"}`, http.StatusBadRequest, ""},
	}
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionID := idgen.New()
			seedSession(t, sessRepo, accessTestOwner, sessionID, "Chat")

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+sessionID, tc.body, accessTestOwner, accessTestOwnerEmail))

			if rec.Code != tc.wantStatus {
				t.Fatalf("POST /api/v1/share/%s = %d, want %d: %s", sessionID, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantAccess == "" {
				return
			}
			var resp SharedLinkResponse
			if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
				t.Fatalf("decode create response: %v", err)
			}
			stored, err := h.linkRepo.GetByID(context.Background(), resp.ID)
			if err != nil || stored == nil {
				t.Fatalf("linkRepo.GetByID(%s) = %v, %v", resp.ID, stored, err)
			}
			if resp.GeneralAccess != tc.wantAccess || stored.GeneralAccess != tc.wantAccess {
				t.Fatalf("create generalAccess: response %q, stored %q, want %q", resp.GeneralAccess, stored.GeneralAccess, tc.wantAccess)
			}
		})
	}
}

func TestShareLink_UpdateGeneralAccess(t *testing.T) {
	cases := []struct {
		name       string
		callerID   string
		body       string
		wantStatus int
		wantStored string
	}{
		{"owner opens the link to the organization", accessTestOwner, orgShareBody, http.StatusOK, store.GeneralAccessOrganization},
		{"owner narrows the link to people invited", accessTestOwner, `{"generalAccess":"invited"}`, http.StatusOK, store.GeneralAccessInvited},
		{"unknown value is refused and nothing changes", accessTestOwner, `{"generalAccess":"public"}`, http.StatusBadRequest, store.GeneralAccessOrganization},
		{"someone else cannot change it", "intruder", `{"generalAccess":"invited"}`, http.StatusForbidden, store.GeneralAccessOrganization},
	}
	h, mux, _, _ := setupShareLinkTest(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link := seedAccessLink(t, h, store.GeneralAccessOrganization, nil)

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodPatch, "/api/v1/share/"+link.ShareID, tc.body, tc.callerID, accessTestColleague))

			if rec.Code != tc.wantStatus {
				t.Fatalf("PATCH /api/v1/share/%s = %d, want %d: %s", link.ShareID, rec.Code, tc.wantStatus, rec.Body.String())
			}
			stored, err := h.linkRepo.GetByID(context.Background(), link.ShareID)
			if err != nil || stored == nil {
				t.Fatalf("linkRepo.GetByID(%s) = %v, %v", link.ShareID, stored, err)
			}
			if stored.GeneralAccess != tc.wantStored {
				t.Fatalf("stored generalAccess = %q, want %q", stored.GeneralAccess, tc.wantStored)
			}
		})
	}
}

func TestShareLink_ListUsersOnlyForTheOwner(t *testing.T) {
	cases := []struct {
		name          string
		generalAccess string
		callerID      string
		callerEmail   string
		wantStatus    int
		wantManage    bool
	}{
		{"owner can manage", store.GeneralAccessInvited, accessTestOwner, accessTestOwnerEmail, http.StatusOK, true},
		{"invitee is refused", store.GeneralAccessInvited, "u2", accessTestInvitee, http.StatusForbidden, false},
		{"organization viewer is refused", store.GeneralAccessOrganization, "u3", accessTestColleague, http.StatusForbidden, false},
		{"colleague outside an invite-only link is refused", store.GeneralAccessInvited, "u3", accessTestColleague, http.StatusForbidden, false},
	}
	h, mux, _, _ := setupShareLinkTest(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link := seedAccessLink(t, h, tc.generalAccess, nil, accessTestInvitee)

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ShareID+"/users", "", tc.callerID, tc.callerEmail))

			if rec.Code != tc.wantStatus {
				t.Fatalf("GET /api/v1/share/%s/users as %s = %d, want %d: %s", link.ShareID, tc.callerEmail, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			var resp ShareUsersResponse
			if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
				t.Fatalf("decode users response: %v", err)
			}
			if resp.CanManage != tc.wantManage || resp.GeneralAccess != tc.generalAccess || len(resp.Users) != 1 || resp.Users[0].UserEmail != accessTestInvitee {
				t.Fatalf("GET users = {canManage:%v generalAccess:%q users:%v}, want {canManage:%v generalAccess:%q users:[%s]}", resp.CanManage, resp.GeneralAccess, resp.Users, tc.wantManage, tc.generalAccess, accessTestInvitee)
			}
		})
	}
}

func TestShareLink_ViewRefusalNamesMissingAccess(t *testing.T) {
	h, mux, _, _ := setupShareLinkTest(t)
	link := seedAccessLink(t, h, store.GeneralAccessInvited, nil, accessTestInvitee)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ShareID, "", "u3", accessTestColleague))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/v1/share/%s = %d, want %d", link.ShareID, rec.Code, http.StatusForbidden)
	}
	var body map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if body["message"] != errNoChatAccess && body["detail"] != errNoChatAccess && body["error"] != errNoChatAccess {
		t.Fatalf("GET /api/v1/share/%s refusal body = %v, want message %q", link.ShareID, body, errNoChatAccess)
	}
}

func TestShareLink_RemovingTheLastInviteeOfALinkWithoutGeneralAccessKeepsItInviteOnly(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	sessionID := idgen.New()
	seedSession(t, sessRepo, shareOwner, sessionID, "Chat")
	share := createShareAs(t, mux, sessionID, shareOwner, shareOwner, "")
	addShareUser(t, mux, share.ID, shareRecipient, accessLevelViewer)

	serveAsOwner(t, mux, http.MethodDelete, "/api/v1/share/"+share.ID+"/users", `{"userEmails":["`+shareRecipient+`"]}`)

	link, err := h.linkRepo.GetByID(context.Background(), share.ID)
	if err != nil || link == nil {
		t.Fatalf("linkRepo.GetByID(%s) = %v, %v", share.ID, link, err)
	}
	for _, email := range []string{shareRecipient, accessTestColleague} {
		if ok, reason := h.checkAccess(context.Background(), link, "u-"+email, email); ok || reason != accessReasonNotShared {
			t.Errorf("checkAccess(%q) after removing the last invitee = (%v, %q), want (false, %q)", email, ok, reason, accessReasonNotShared)
		}
	}
}

func TestShareLink_AddingPeopleToALinkWithoutGeneralAccess(t *testing.T) {
	tests := []struct {
		name          string
		generalAccess string
		wantStatus    int
		wantColleague bool
	}{
		{name: "the new UI keeps the organization access it showed", generalAccess: store.GeneralAccessOrganization, wantStatus: http.StatusOK, wantColleague: true},
		{name: "the new UI keeps the invite-only access it showed", generalAccess: store.GeneralAccessInvited, wantStatus: http.StatusOK, wantColleague: false},
		{name: "an invite without general access follows the previous release and narrows the link", generalAccess: "", wantStatus: http.StatusOK, wantColleague: false},
		{name: "an unknown general access is refused", generalAccess: "public", wantStatus: http.StatusBadRequest, wantColleague: true},
	}
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sessionID := idgen.New()
			seedSession(t, sessRepo, shareOwner, sessionID, "Chat")
			share := createShareAs(t, mux, sessionID, shareOwner, shareOwner, "")
			body := `{"shares":[{"userEmail":"` + shareRecipient + `","accessLevel":"` + accessLevelViewer + `"}],"generalAccess":"` + tt.generalAccess + `"}`

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+share.ID+"/users", body, shareOwner, shareOwner))

			if rec.Code != tt.wantStatus {
				t.Fatalf("POST /api/v1/share/%s/users %s = %d, want %d: %s", share.ID, body, rec.Code, tt.wantStatus, rec.Body.String())
			}
			link, err := h.linkRepo.GetByID(context.Background(), share.ID)
			if err != nil || link == nil {
				t.Fatalf("linkRepo.GetByID(%s) = %v, %v", share.ID, link, err)
			}
			if ok, _ := h.checkAccess(context.Background(), link, "u-colleague", accessTestColleague); ok != tt.wantColleague {
				t.Errorf("checkAccess(%q) after adding people = %v, want %v", accessTestColleague, ok, tt.wantColleague)
			}
		})
	}
}
