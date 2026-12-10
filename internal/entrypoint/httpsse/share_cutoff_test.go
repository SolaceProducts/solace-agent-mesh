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
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	cutoffSharedText = "shared before the snapshot"
	cutoffLaterText  = "sent after the snapshot"
	cutoffFileBefore = "FILE-AS-SHARED"
	cutoffFileAfter  = "FILE-CHANGED-AFTER-SNAPSHOT"
)

func seedCutoffTask(t *testing.T, chatRepo *store.ChatTaskRepo, link *store.SharedLink, message string) int64 {
	t.Helper()
	task := &store.ChatTask{
		ID: idgen.New(), SessionID: link.SessionID, UserID: link.UserID,
		UserMessage: &message, MessageBubbles: `[]`,
	}
	if err := chatRepo.Create(context.Background(), task); err != nil {
		t.Fatalf("chatRepo.Create(%q): %v", message, err)
	}
	return task.CreatedTime
}

func seedSharedThenLater(t *testing.T, h *shareLinkHandler, chatRepo *store.ChatTaskRepo, link *store.SharedLink) int64 {
	t.Helper()
	snapshot := seedCutoffTask(t, chatRepo, link, cutoffSharedText)
	setLinkSnapshot(t, h, link.ShareID, snapshot)
	waitForClockPast(t, snapshot)
	seedCutoffTask(t, chatRepo, link, cutoffLaterText)
	return snapshot
}

func seedCutoffLink(t *testing.T, h *shareLinkHandler, sessRepo *store.SessionRepo, generalAccess string) *store.SharedLink {
	t.Helper()
	link := seedAccessLink(t, h, generalAccess, nil, accessTestInvitee)
	seedSession(t, sessRepo, link.UserID, link.SessionID, "Chat")
	return link
}

func setLinkSnapshot(t *testing.T, h *shareLinkHandler, shareID string, at int64) {
	t.Helper()
	if ok, err := h.linkRepo.UpdateLinkSnapshotTime(context.Background(), shareID, at); err != nil || !ok {
		t.Fatalf("UpdateLinkSnapshotTime(%s) = %v, %v", shareID, ok, err)
	}
}

func viewShare(t *testing.T, mux *http.ServeMux, shareID, userID, email string) SharedSessionView {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+shareID, "", userID, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/share/%s as %s = %d: %s", shareID, userID, rec.Code, rec.Body.String())
	}
	var view SharedSessionView
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	return view
}

func ownerLinkHasUnshared(t *testing.T, mux *http.ServeMux, link *store.SharedLink) *bool {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/link/"+link.SessionID, "", link.UserID, accessTestOwnerEmail))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/share/link/%s = %d: %s", link.SessionID, rec.Code, rec.Body.String())
	}
	var resp SharedLinkResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode link: %v", err)
	}
	return resp.HasUnsharedMessages
}

func TestShareCutoff_PeopleNotInvitedSeeTheLinkSnapshot(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessOrganization)
	wantSnapshot := epochMsToISO8601(seedSharedThenLater(t, h, chatRepo, link))

	cases := []struct {
		name         string
		userID       string
		email        string
		wantUnshared *bool
	}{
		{"the owner previews what others see", accessTestOwner, accessTestOwnerEmail, new(true)},
		{"a colleague with the organization link", "u3", accessTestColleague, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := viewShare(t, mux, link.ShareID, tc.userID, tc.email)

			if len(view.Tasks) != 1 || view.Tasks[0]["userMessage"] != cutoffSharedText {
				t.Fatalf("GET /api/v1/share/%s as %s tasks = %v, want only %q", link.ShareID, tc.userID, view.Tasks, cutoffSharedText)
			}
			if view.SnapshotTime == nil || *view.SnapshotTime != wantSnapshot {
				t.Fatalf("GET /api/v1/share/%s as %s snapshotTime = %v, want %s", link.ShareID, tc.userID, view.SnapshotTime, wantSnapshot)
			}
			if (view.HasUnsharedMessages == nil) != (tc.wantUnshared == nil) || (tc.wantUnshared != nil && *view.HasUnsharedMessages != *tc.wantUnshared) {
				t.Fatalf("GET /api/v1/share/%s as %s hasUnsharedMessages = %v, want %v", link.ShareID, tc.userID, view.HasUnsharedMessages, tc.wantUnshared)
			}
		})
	}
}

func TestShareCutoff_UpdatingTheLinkSnapshotLeavesInviteesSnapshotsAlone(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessOrganization)
	shared := seedSharedThenLater(t, h, chatRepo, link)
	setInviteeSnapshot(t, h, link.ShareID, accessTestInvitee, shared)
	if got := ownerLinkHasUnshared(t, mux, link); got == nil || !*got {
		t.Fatalf("GET /api/v1/share/link/%s hasUnsharedMessages = %v before the snapshot update, want true", link.SessionID, got)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ShareID+"/updateSnapshot", "", accessTestOwner, accessTestOwnerEmail))

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/share/%s/updateSnapshot = %d: %s", link.ShareID, rec.Code, rec.Body.String())
	}
	if view := viewShare(t, mux, link.ShareID, "u3", accessTestColleague); len(view.Tasks) != 2 {
		t.Fatalf("colleague with the organization link sees %d tasks after the link snapshot update, want 2", len(view.Tasks))
	}
	if view := viewShare(t, mux, link.ShareID, "u2", accessTestInvitee); len(view.Tasks) != 1 {
		t.Fatalf("invitee sees %d tasks after the link snapshot update, want 1", len(view.Tasks))
	}
	if got := ownerLinkHasUnshared(t, mux, link); got == nil || *got {
		t.Fatalf("GET /api/v1/share/link/%s hasUnsharedMessages = %v after the snapshot update, want false", link.SessionID, got)
	}
}

func waitForClockPast(t *testing.T, ms int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().UnixMilli() <= ms {
		if time.Now().After(deadline) {
			t.Fatalf("clock did not pass %d", ms)
		}
	}
}

func TestShareCutoff_FilesAreSharedAsOfTheSnapshot(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	ctx := context.Background()
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)
	report := h.artSvc.Resolve("", link.UserID, link.SessionID, "report.txt")
	if _, err := h.artSvc.Inner.Save(ctx, report, []byte(cutoffFileBefore), "text/plain"); err != nil {
		t.Fatalf("save report v0: %v", err)
	}
	snapshot := seedCutoffTask(t, chatRepo, link, cutoffSharedText)
	setInviteeSnapshot(t, h, link.ShareID, accessTestInvitee, snapshot)
	waitForClockPast(t, snapshot)
	if _, err := h.artSvc.Inner.Save(ctx, report, []byte(cutoffFileAfter), "text/plain"); err != nil {
		t.Fatalf("save report v1: %v", err)
	}
	if _, err := h.artSvc.Inner.Save(ctx, h.artSvc.Resolve("", link.UserID, link.SessionID, "later.txt"), []byte(cutoffFileAfter), "text/plain"); err != nil {
		t.Fatalf("save later.txt: %v", err)
	}

	t.Run("the listing shows the version at the snapshot and leaves out later files", func(t *testing.T) {
		view := viewShare(t, mux, link.ShareID, "u2", accessTestInvitee)
		if len(view.Artifacts) != 1 || view.Artifacts[0].Filename != "report.txt" || view.Artifacts[0].Version == nil || *view.Artifacts[0].Version != 0 {
			t.Fatalf("GET /api/v1/share/%s artifacts = %+v, want only report.txt at version 0", link.ShareID, view.Artifacts)
		}
	})
	t.Run("opening a file serves the version at the snapshot", func(t *testing.T) {
		for file, want := range map[string]struct {
			status int
			body   string
		}{"report.txt": {http.StatusOK, cutoffFileBefore}, "later.txt": {http.StatusNotFound, ""}} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ShareID+"/artifacts/"+file, "", "u2", accessTestInvitee))
			if rec.Code != want.status || (want.body != "" && rec.Body.String() != want.body) {
				t.Errorf("GET /api/v1/share/%s/artifacts/%s = %d %q, want %d %q", link.ShareID, file, rec.Code, rec.Body.String(), want.status, want.body)
			}
		}
	})
	t.Run("a fork copies the shared messages and files as of the snapshot", func(t *testing.T) {
		seedCutoffTask(t, chatRepo, link, cutoffLaterText)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ShareID+"/fork", "", "u2", accessTestInvitee))
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/share/%s/fork = %d: %s", link.ShareID, rec.Code, rec.Body.String())
		}
		var fork ForkSharedChatResponse
		if err := json.NewDecoder(rec.Body).Decode(&fork); err != nil {
			t.Fatalf("decode fork: %v", err)
		}
		tasks, err := chatRepo.ListBySession(ctx, fork.SessionID)
		if err != nil || len(tasks) != 1 || tasks[0].UserMessage == nil || *tasks[0].UserMessage != cutoffSharedText {
			t.Fatalf("forked tasks = %v, %v; want only %q", tasks, err, cutoffSharedText)
		}
		copied, _, err := h.artSvc.Inner.Load(ctx, h.artSvc.Resolve("", "u2", fork.SessionID, "report.txt"), nil)
		if err != nil || string(copied) != cutoffFileBefore {
			t.Fatalf("forked report.txt = %q, %v; want %q", copied, err, cutoffFileBefore)
		}
		later, _, _ := h.artSvc.Inner.Load(ctx, h.artSvc.Resolve("", "u2", fork.SessionID, "later.txt"), nil)
		if later != nil {
			t.Fatalf("forked later.txt = %q, want it left out", later)
		}
	})
}

const cutoffUnitTestAt = int64(1_700_000_000_000)

func TestShareCutoff_AListedFileWithNoReadableTimeCountsAsAfterTheSnapshot(t *testing.T) {
	t.Parallel()
	before := time.UnixMilli(cutoffUnitTestAt - 1).UTC().Format(time.RFC3339Nano)
	unreadable := "yesterday"
	cases := []struct {
		name         string
		lastModified *string
		want         bool
	}{
		{name: "time before the snapshot", lastModified: &before, want: true},
		{name: "no time", lastModified: nil, want: false},
		{name: "unreadable time", lastModified: &unreadable, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := savedBy(tc.lastModified, cutoffUnitTestAt); got != tc.want {
				t.Errorf("savedBy(%v, %d) = %v, want %v", tc.lastModified, cutoffUnitTestAt, got, tc.want)
			}
		})
	}
}

func TestShareCutoff_AVersionWithNoSavedTimeCountsAsAfterTheSnapshot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		meta *artifact.VersionMetadata
		want bool
	}{
		{name: "saved before the snapshot", meta: &artifact.VersionMetadata{ModifiedAt: time.UnixMilli(cutoffUnitTestAt - 1)}, want: true},
		{name: "saved after the snapshot", meta: &artifact.VersionMetadata{ModifiedAt: time.UnixMilli(cutoffUnitTestAt + 1)}, want: false},
		{name: "no metadata", meta: nil, want: false},
		{name: "no saved time", meta: &artifact.VersionMetadata{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := savedAtOrBefore(tc.meta, cutoffUnitTestAt); got != tc.want {
				t.Errorf("savedAtOrBefore(%+v, %d) = %v, want %v", tc.meta, cutoffUnitTestAt, got, tc.want)
			}
		})
	}
}

func setInviteeSnapshot(t *testing.T, h *shareLinkHandler, shareID, email string, at int64) {
	t.Helper()
	if ok, err := h.linkUserRepo.UpdateSnapshotTime(context.Background(), shareID, email, at); err != nil || !ok {
		t.Fatalf("UpdateSnapshotTime(%s, %s) = %v, %v", shareID, email, ok, err)
	}
}

func inviteeID(t *testing.T, h *shareLinkHandler, shareID, email string) string {
	t.Helper()
	invitee, err := h.linkUserRepo.GetByShareAndEmail(context.Background(), shareID, email)
	if err != nil || invitee == nil {
		t.Fatalf("GetByShareAndEmail(%s, %s) = %v, %v", shareID, email, invitee, err)
	}
	return invitee.ID
}

func forkShareTaskCount(t *testing.T, mux *http.ServeMux, chatRepo *store.ChatTaskRepo, shareID, userID, email string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+shareID+"/fork", "", userID, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/share/%s/fork as %s = %d: %s", shareID, userID, rec.Code, rec.Body.String())
	}
	var forked ForkSharedChatResponse
	if err := json.NewDecoder(rec.Body).Decode(&forked); err != nil {
		t.Fatalf("decode fork: %v", err)
	}
	tasks, err := chatRepo.ListBySession(context.Background(), forked.SessionID)
	if err != nil {
		t.Fatalf("chatRepo.ListBySession(%s): %v", forked.SessionID, err)
	}
	return len(tasks)
}

func seedTwoInviteeSnapshots(t *testing.T, h *shareLinkHandler, sessRepo *store.SessionRepo, chatRepo *store.ChatTaskRepo) (link *store.SharedLink, first, second int64) {
	t.Helper()
	link = seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)
	if _, err := h.linkUserRepo.Add(context.Background(), &store.SharedLinkUser{
		ShareID: link.ShareID, UserEmail: accessTestColleague, AccessLevel: accessLevelViewer, AddedByUserID: accessTestOwner,
	}); err != nil {
		t.Fatalf("linkUserRepo.Add(%s): %v", accessTestColleague, err)
	}
	first = seedCutoffTask(t, chatRepo, link, cutoffSharedText)
	waitForClockPast(t, first)
	second = seedCutoffTask(t, chatRepo, link, cutoffLaterText)
	setInviteeSnapshot(t, h, link.ShareID, accessTestInvitee, first)
	setInviteeSnapshot(t, h, link.ShareID, accessTestColleague, second)
	setLinkSnapshot(t, h, link.ShareID, first)
	return link, first, second
}

func TestShareCutoff_EachInviteeSeesTheChatAsOfTheirOwnSnapshot(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link, first, second := seedTwoInviteeSnapshots(t, h, sessRepo, chatRepo)

	cases := []struct {
		name         string
		userID       string
		email        string
		wantTasks    int
		wantSnapshot string
	}{
		{"an invitee shared before the later message", "u2", accessTestInvitee, 1, epochMsToISO8601(first)},
		{"an invitee shared after the later message", "u3", accessTestColleague, 2, epochMsToISO8601(second)},
		{"the owner previews the link snapshot", accessTestOwner, accessTestOwnerEmail, 1, epochMsToISO8601(first)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := viewShare(t, mux, link.ShareID, tc.userID, tc.email)

			if len(view.Tasks) != tc.wantTasks || view.Tasks[0]["userMessage"] != cutoffSharedText {
				t.Fatalf("GET /api/v1/share/%s as %s tasks = %v, want %d starting with %q", link.ShareID, tc.userID, view.Tasks, tc.wantTasks, cutoffSharedText)
			}
			if view.SnapshotTime == nil || *view.SnapshotTime != tc.wantSnapshot {
				t.Fatalf("GET /api/v1/share/%s as %s snapshotTime = %v, want %s", link.ShareID, tc.userID, view.SnapshotTime, tc.wantSnapshot)
			}
		})
	}
	if got := forkShareTaskCount(t, mux, chatRepo, link.ShareID, "u2", accessTestInvitee); got != 1 {
		t.Fatalf("POST /api/v1/share/%s/fork as %s copied %d tasks, want 1", link.ShareID, accessTestInvitee, got)
	}
}

func viewSharePreview(t *testing.T, mux *http.ServeMux, shareID, userID, email, inviteeID string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+shareID+"?viewer="+inviteeID, "", userID, email))
	return rec
}

func TestShareCutoff_TheOwnerPreviewsWhatOneInviteeSees(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link, first, second := seedTwoInviteeSnapshots(t, h, sessRepo, chatRepo)
	colleagueID := inviteeID(t, h, link.ShareID, accessTestColleague)
	inviteeOneID := inviteeID(t, h, link.ShareID, accessTestInvitee)

	cases := []struct {
		name          string
		userID        string
		email         string
		previewID     string
		wantTasks     int
		wantSnapshot  string
		wantPreviewOf *SharedSessionPreviewOf
		wantUnshared  *bool
	}{
		{"the owner previews an invitee shared after the later message", accessTestOwner, accessTestOwnerEmail, colleagueID, 2, epochMsToISO8601(second), &SharedSessionPreviewOf{ID: colleagueID, UserEmail: accessTestColleague}, new(false)},
		{"the owner previews an invitee shared before the later message", accessTestOwner, accessTestOwnerEmail, inviteeOneID, 1, epochMsToISO8601(first), &SharedSessionPreviewOf{ID: inviteeOneID, UserEmail: accessTestInvitee}, new(true)},
		{"an invitee asking to preview another invitee sees their own snapshot", "u2", accessTestInvitee, colleagueID, 1, epochMsToISO8601(first), nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := viewSharePreview(t, mux, link.ShareID, tc.userID, tc.email, tc.previewID)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/share/%s?viewer=%s as %s = %d: %s", link.ShareID, tc.previewID, tc.userID, rec.Code, rec.Body.String())
			}
			var view SharedSessionView
			if err := json.NewDecoder(rec.Body).Decode(&view); err != nil {
				t.Fatalf("decode view: %v", err)
			}
			if len(view.Tasks) != tc.wantTasks {
				t.Fatalf("GET /api/v1/share/%s?viewer=%s as %s tasks = %d, want %d", link.ShareID, tc.previewID, tc.userID, len(view.Tasks), tc.wantTasks)
			}
			if view.SnapshotTime == nil || *view.SnapshotTime != tc.wantSnapshot {
				t.Fatalf("GET /api/v1/share/%s?viewer=%s as %s snapshotTime = %v, want %s", link.ShareID, tc.previewID, tc.userID, view.SnapshotTime, tc.wantSnapshot)
			}
			if diff := cmp.Diff(tc.wantPreviewOf, view.PreviewOf); diff != "" {
				t.Fatalf("GET /api/v1/share/%s?viewer=%s as %s previewOf (-want +got):\n%s", link.ShareID, tc.previewID, tc.userID, diff)
			}
			if diff := cmp.Diff(tc.wantUnshared, view.HasUnsharedMessages); diff != "" {
				t.Fatalf("GET /api/v1/share/%s?viewer=%s as %s hasUnsharedMessages (-want +got):\n%s", link.ShareID, tc.previewID, tc.userID, diff)
			}
		})
	}
}

func TestShareCutoff_PreviewingSomeoneNotInvitedIsNotFound(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)

	rec := viewSharePreview(t, mux, link.ShareID, accessTestOwner, accessTestOwnerEmail, idgen.New())

	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/share/%s?viewer=<unknown> as the owner = %d, want %d: %s", link.ShareID, rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestShareCutoff_UpdatingOneInviteesSnapshotMovesOnlyTheirs(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)
	if _, err := h.linkUserRepo.Add(context.Background(), &store.SharedLinkUser{
		ShareID: link.ShareID, UserEmail: accessTestColleague, AccessLevel: accessLevelViewer, AddedByUserID: accessTestOwner,
	}); err != nil {
		t.Fatalf("linkUserRepo.Add(%s): %v", accessTestColleague, err)
	}
	first := seedCutoffTask(t, chatRepo, link, cutoffSharedText)
	waitForClockPast(t, first)
	seedCutoffTask(t, chatRepo, link, cutoffLaterText)
	setInviteeSnapshot(t, h, link.ShareID, accessTestInvitee, first)
	setInviteeSnapshot(t, h, link.ShareID, accessTestColleague, first)

	rec := httptest.NewRecorder()
	body := `{"userEmail":"` + accessTestInvitee + `"}`
	mux.ServeHTTP(rec, reqWithUser(http.MethodPost, "/api/v1/share/"+link.ShareID+"/updateSnapshot", body, accessTestOwner, accessTestOwnerEmail))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/share/%s/updateSnapshot for %s = %d: %s", link.ShareID, accessTestInvitee, rec.Code, rec.Body.String())
	}

	if view := viewShare(t, mux, link.ShareID, "u2", accessTestInvitee); len(view.Tasks) != 2 {
		t.Fatalf("GET /api/v1/share/%s as %s after their snapshot update = %d tasks, want 2", link.ShareID, accessTestInvitee, len(view.Tasks))
	}
	if view := viewShare(t, mux, link.ShareID, "u3", accessTestColleague); len(view.Tasks) != 1 {
		t.Fatalf("GET /api/v1/share/%s as %s after another invitee's snapshot update = %d tasks, want 1", link.ShareID, accessTestColleague, len(view.Tasks))
	}
}

func TestShareCutoff_TheOwnerIsToldWhichInviteesSnapshotsAreBehind(t *testing.T) {
	h, mux, sessRepo, chatRepo := setupShareLinkTest(t)
	link, _, _ := seedTwoInviteeSnapshots(t, h, sessRepo, chatRepo)

	resp := shareUsersAs(t, mux, link.ShareID, accessTestOwner, accessTestOwnerEmail)

	got := map[string]*bool{}
	for _, u := range resp.Users {
		got[u.UserEmail] = u.HasUnsharedMessages
	}
	want := map[string]*bool{accessTestInvitee: new(true), accessTestColleague: new(false)}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("GET /api/v1/share/%s/users as the owner hasUnsharedMessages by invitee (-want +got):\n%s", link.ShareID, diff)
	}
}

func TestShareCutoff_AnUnreadableInviteeRowGivesNoCutoff(t *testing.T) {
	h, _, sessRepo, _ := setupShareLinkTest(t)
	link := seedCutoffLink(t, h, sessRepo, store.GeneralAccessInvited)
	if err := h.core.Store().RawDB().Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	if got, err := h.viewerCutoff(context.Background(), link, accessTestInvitee); err == nil {
		t.Fatalf("viewerCutoff(%s, %s) = %+v, nil; want an error", link.ShareID, accessTestInvitee, got)
	}
}
