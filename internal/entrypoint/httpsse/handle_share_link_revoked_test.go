// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const otherRecipient = "other@example.com"

func nextShareEvent(t *testing.T, events <-chan UserNotification) chatSharedEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case evt := <-events:
			if evt.Event != shareEventChatShared {
				continue
			}
			var payload chatSharedEvent
			if err := json.Unmarshal([]byte(evt.Data), &payload); err != nil {
				t.Fatalf("unmarshal event data %q: %v", evt.Data, err)
			}
			return payload
		case <-deadline:
			t.Fatal("no chat_shared event on the recipient's stream")
		}
	}
}

func serveAsOwner(t *testing.T, mux *http.ServeMux, method, url, body string) {
	t.Helper()
	req := reqWithUser(method, url, body, shareOwner, shareOwner)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: got %d: %s", method, url, rec.Code, rec.Body.String())
	}
}

func TestShareLink_RevokingAccessPushesRevokedToTheRecipient(t *testing.T) {
	tests := []struct {
		name       string
		pathSuffix string
		body       string
	}{
		{name: "remove the recipient", pathSuffix: "/users", body: `{"userEmails":["` + shareRecipient + `"]}`},
		{name: "stop sharing", pathSuffix: "", body: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, mux, sessRepo, _ := setupShareLinkTest(t)
			events, remove := streamsOf(t, h).AddUserNotificationQueue(shareRecipient)
			defer remove()
			seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000001701", "Q3 planning")
			shareID := shareWithUser(t, mux, "00000000-0000-0000-0000-000000001701", shareRecipient, "resource_viewer")
			if got := nextShareEvent(t, events); got.Reason != shareReasonShared {
				t.Fatalf("first event reason = %q, want %q", got.Reason, shareReasonShared)
			}

			serveAsOwner(t, mux, "DELETE", "/api/v1/share/"+shareID+tt.pathSuffix, tt.body)

			got := nextShareEvent(t, events)
			want := chatSharedEvent{ShareID: shareID, Title: "Q3 planning", OwnerEmail: shareOwner, Reason: shareReasonRevoked}
			if got != want {
				t.Errorf("event after revoke = %+v, want %+v", got, want)
			}
		})
	}
}

func TestShareLink_RemovingOneRecipientDoesNotTellTheOthers(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	events, remove := streamsOf(t, h).AddUserNotificationQueue(otherRecipient)
	defer remove()
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000001801", "Q3 planning")
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000001802", "Q4 planning")
	shareID := shareWithUser(t, mux, "00000000-0000-0000-0000-000000001801", shareRecipient, "resource_viewer")
	addShareUser(t, mux, shareID, otherRecipient, "resource_viewer")
	if got := nextShareEvent(t, events); got.Reason != shareReasonShared {
		t.Fatalf("first event reason = %q, want %q", got.Reason, shareReasonShared)
	}

	serveAsOwner(t, mux, "DELETE", "/api/v1/share/"+shareID+"/users", `{"userEmails":["`+shareRecipient+`"]}`)
	laterShareID := shareWithUser(t, mux, "00000000-0000-0000-0000-000000001802", otherRecipient, "resource_viewer")

	got := nextShareEvent(t, events)
	if got.ShareID != laterShareID || got.Reason != shareReasonShared {
		t.Errorf("next event for the recipient still invited = %+v, want the later share %q, not a revoke", got, laterShareID)
	}
}

func TestShareLink_RemovingSomeoneWhoWasNeverInvitedTellsThemNothing(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	events, remove := streamsOf(t, h).AddUserNotificationQueue(otherRecipient)
	defer remove()
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000001901", "Q3 planning")
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000001902", "Q4 planning")
	shareID := shareWithUser(t, mux, "00000000-0000-0000-0000-000000001901", shareRecipient, "resource_viewer")

	serveAsOwner(t, mux, "DELETE", "/api/v1/share/"+shareID+"/users", `{"userEmails":["`+shareRecipient+`","`+otherRecipient+`"]}`)
	laterShareID := shareWithUser(t, mux, "00000000-0000-0000-0000-000000001902", otherRecipient, "resource_viewer")

	got := nextShareEvent(t, events)
	if got.ShareID != laterShareID || got.Reason != shareReasonShared {
		t.Errorf("first event for someone never invited = %+v, want the later share %q, not a revoke of %q", got, laterShareID, shareID)
	}
}

func drainedShareEvents(events <-chan UserNotification) []chatSharedEvent {
	var got []chatSharedEvent
	for {
		select {
		case evt := <-events:
			var payload chatSharedEvent
			if evt.Event == shareEventChatShared && json.Unmarshal([]byte(evt.Data), &payload) == nil {
				got = append(got, payload)
			}
		default:
			return got
		}
	}
}

func TestShareLink_RevokingAnOrganizationLinkTellsEveryOpenStream(t *testing.T) {
	tests := []struct {
		name          string
		createdAccess string
		method        string
		pathSuffix    string
		body          string
		wantRevoke    bool
	}{
		{"stop sharing a link open to the organization", "organization", "DELETE", "", "", true},
		{"narrow a link open to the organization to people invited", "organization", "PATCH", "", `{"generalAccess":"invited"}`, true},
		{"stop sharing a link only people invited can open", "invited", "DELETE", "", "", false},
		{"open a private link to the organization", "invited", "PATCH", "", `{"generalAccess":"organization"}`, false},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, mux, sessRepo, _ := setupShareLinkTest(t)
			sessionID := fmt.Sprintf("00000000-0000-0000-0000-0000000019%02d", i)
			seedSession(t, sessRepo, shareOwner, sessionID, "Q3 planning")
			link := createShareAs(t, mux, sessionID, shareOwner, shareOwner, `{"generalAccess":"`+tt.createdAccess+`"}`)
			events, remove := streamsOf(t, h).AddUserNotificationQueue(shareRevocationsKey)
			defer remove()

			serveAsOwner(t, mux, tt.method, "/api/v1/share/"+link.ID+tt.pathSuffix, tt.body)

			var want []chatSharedEvent
			if tt.wantRevoke {
				want = []chatSharedEvent{{RevocationID: shareRevocationID(link.ID), Reason: shareReasonRevoked}}
			}
			if got := drainedShareEvents(events); !slices.Equal(got, want) {
				t.Errorf("events on the organization-wide stream after %s %s = %+v, want %+v", tt.method, tt.body, got, want)
			}
		})
	}
}

func TestShareLink_InvitingTheBroadcastChannelReachesNobody(t *testing.T) {
	h, mux, sessRepo, _ := setupShareLinkTest(t)
	events, remove := streamsOf(t, h).AddUserNotificationQueue(shareRevocationsKey)
	defer remove()
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000002001", "Q3 planning")

	shareWithUser(t, mux, "00000000-0000-0000-0000-000000002001", shareRevocationsKey, "resource_viewer")

	if got := drainedShareEvents(events); len(got) != 0 {
		t.Errorf("events on the organization-wide stream after inviting %q = %+v, want none", shareRevocationsKey, got)
	}
}

func TestShareLink_TheViewNamesTheRevocationIDThatTheBroadcastCarries(t *testing.T) {
	_, mux, sessRepo, _ := setupShareLinkTest(t)
	seedSession(t, sessRepo, shareOwner, "00000000-0000-0000-0000-000000002101", "Q3 planning")
	link := createShareAs(t, mux, "00000000-0000-0000-0000-000000002101", shareOwner, shareOwner, `{"generalAccess":"organization"}`)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqWithUser(http.MethodGet, "/api/v1/share/"+link.ID, "", "viewer-1", otherRecipient))
	var view SharedSessionView
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/share/%s = %d (%v)", link.ID, rec.Code, err)
	}
	if want := shareRevocationID(link.ID); view.RevocationID != want || strings.Contains(view.RevocationID, link.ID) {
		t.Errorf("GET /api/v1/share/%s revocationId = %q, want %q", link.ID, view.RevocationID, want)
	}
}
