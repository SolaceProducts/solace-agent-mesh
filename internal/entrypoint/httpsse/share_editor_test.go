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

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	editorTestEmail   = "editor@example.com"
	editorTestMessage = "written by the editor"
)

func addShareUserAs(t *testing.T, mux *http.ServeMux, link *store.SharedLink, email, level string) BatchAddShareUsersResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ShareID+"/users",
		`{"shares":[{"userEmail":"`+email+`","accessLevel":"`+level+`"}]}`, accessTestOwner, accessTestOwnerEmail))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/share/%s/users %s as %s = %d: %s", link.ShareID, email, level, rec.Code, rec.Body.String())
	}
	var resp BatchAddShareUsersResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode add users: %v", err)
	}
	return resp
}

func seedEditorTask(t *testing.T, chatRepo *store.ChatTaskRepo, link *store.SharedLink) {
	t.Helper()
	message := editorTestMessage
	task := &store.ChatTask{ID: idgen.New(), SessionID: link.SessionID, UserID: editorTestEmail, UserMessage: &message, MessageBubbles: `[]`}
	if err := chatRepo.Create(context.Background(), task); err != nil {
		t.Fatalf("chatRepo.Create(%q): %v", message, err)
	}
}

func taskMessages(tasks []map[string]any) []string {
	out := make([]string, 0, len(tasks))
	for _, task := range tasks {
		message, _ := task["userMessage"].(string)
		out = append(out, message)
	}
	return out
}

func seedEditorShare(t *testing.T) (*shareLinkHandler, *http.ServeMux, *store.ChatTaskRepo, *store.SharedLink) {
	t.Helper()
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)
	snapshot := seedCutoffTask(t, chatRepo, link, cutoffSharedText)
	setInviteeSnapshot(t, h, link.ShareID, accessTestInvitee, snapshot)
	addShareUserAs(t, mux, link, editorTestEmail, accessLevelEditor)
	waitForClockPast(t, snapshot)
	seedCutoffTask(t, chatRepo, link, cutoffLaterText)
	seedEditorTask(t, chatRepo, link)
	return h, mux, chatRepo, link
}

func viewSharePreviewDecoded(t *testing.T, mux *http.ServeMux, shareID, inviteeID string) SharedSessionView {
	t.Helper()
	rec := viewSharePreview(t, mux, shareID, accessTestOwner, accessTestOwnerEmail, inviteeID)
	var view SharedSessionView
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil {
		t.Fatalf("decode preview of %s: %v", inviteeID, err)
	}
	return view
}

func TestShareEditor_SeesTheWholeLiveChatWhileViewersKeepTheirSnapshot(t *testing.T) {
	h, mux, chatRepo, link := seedEditorShare(t)
	wholeChat := []string{cutoffSharedText, cutoffLaterText, editorTestMessage}

	cases := []struct {
		name         string
		readerEmail  string
		ownerPreview bool
		want         []string
		wantSnapshot bool
	}{
		{"the editor", editorTestEmail, false, wholeChat, false},
		{"the owner previewing the editor", editorTestEmail, true, wholeChat, false},
		{"a viewer", accessTestInvitee, false, []string{cutoffSharedText}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var view SharedSessionView
			if tc.ownerPreview {
				view = viewSharePreviewDecoded(t, mux, link.ShareID, inviteeID(t, h, link.ShareID, tc.readerEmail))
			} else {
				view = viewShare(t, mux, link.ShareID, tc.readerEmail, tc.readerEmail)
			}
			if got := taskMessages(view.Tasks); strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("GET /api/v1/share/%s tasks = %v, want %v", link.ShareID, got, tc.want)
			}
			if (view.SnapshotTime != nil) != tc.wantSnapshot {
				t.Errorf("GET /api/v1/share/%s snapshotTime = %v, want set %v", link.ShareID, view.SnapshotTime, tc.wantSnapshot)
			}
			if tc.ownerPreview && (view.HasUnsharedMessages == nil || *view.HasUnsharedMessages) {
				t.Errorf("GET /api/v1/share/%s preview hasUnsharedMessages = %v, want false", link.ShareID, view.HasUnsharedMessages)
			}
		})
	}

	if got := forkShareTaskCount(t, mux, chatRepo, link.ShareID, editorTestEmail, editorTestEmail); got != len(wholeChat) {
		t.Errorf("fork as the editor copied %d messages, want %d", got, len(wholeChat))
	}
}

func TestShareEditor_SharedWithMeOpensTheChatItself(t *testing.T) {
	_, mux, _, link := seedEditorShare(t)

	items := sharedWithMe(t, mux, editorTestEmail)
	if len(items) != 1 || items[0].SessionID == nil || *items[0].SessionID != link.SessionID || items[0].Title != "Chat" {
		t.Fatalf("sharedWithMe for the editor = %+v, want one item with sessionId %s and the chat's name", items, link.SessionID)
	}
	viewerItems := sharedWithMe(t, mux, accessTestInvitee)
	if len(viewerItems) != 1 || viewerItems[0].SessionID != nil {
		t.Fatalf("sharedWithMe for a viewer = %+v, want one item with no sessionId", viewerItems)
	}
}

func TestShareEditor_TheOwnerIsNotToldAnEditorIsBehind(t *testing.T) {
	_, mux, _, link := seedEditorShare(t)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ShareID+"/users", "", accessTestOwner, accessTestOwnerEmail))
	var resp ShareUsersResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode users: %v", err)
	}
	behind := map[string]bool{}
	for _, u := range resp.Users {
		behind[u.UserEmail] = u.HasUnsharedMessages != nil && *u.HasUnsharedMessages
	}
	if behind[editorTestEmail] || !behind[accessTestInvitee] {
		t.Fatalf("GET /api/v1/share/%s/users behind = %v, want only the viewer behind", link.ShareID, behind)
	}
}

func TestShareEditor_AddingSomeoneAgainChangesOnlyADifferentRole(t *testing.T) {
	h, mux, _, link := seedEditorShare(t)

	if resp := addShareUserAs(t, mux, link, editorTestEmail, accessLevelEditor); resp.AddedCount != 0 {
		t.Errorf("adding the editor again as editor changed %d people, want 0", resp.AddedCount)
	}
	resp := addShareUserAs(t, mux, link, accessTestInvitee, accessLevelEditor)
	if resp.AddedCount != 1 || resp.Users[0].AccessLevel != accessLevelEditor {
		t.Fatalf("adding the viewer as editor = %+v, want one person changed to editor", resp)
	}
	stored, err := h.linkUserRepo.GetByShareAndEmail(context.Background(), link.ShareID, accessTestInvitee)
	if err != nil || stored == nil || stored.AccessLevel != accessLevelEditor || stored.OriginalAccessLevel == nil || *stored.OriginalAccessLevel != accessLevelViewer {
		t.Fatalf("stored invitee after the role change = %+v, %v; want editor, originally viewer", stored, err)
	}
}

func TestShareLink_Users_RefusesAnUnknownRole(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ShareID+"/users",
		`{"shares":[{"userEmail":"bob@example.com","accessLevel":"resource_owner"}]}`, accessTestOwner, accessTestOwnerEmail))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "accessLevel must be") {
		t.Fatalf("POST /api/v1/share/%s/users as resource_owner = %d %s, want 400", link.ShareID, rec.Code, rec.Body.String())
	}
	if bob, _ := h.linkUserRepo.GetByShareAndEmail(context.Background(), link.ShareID, "bob@example.com"); bob != nil {
		t.Fatalf("bob was added after a refused role: %+v", bob)
	}
}
