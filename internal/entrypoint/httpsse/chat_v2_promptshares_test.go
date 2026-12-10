// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/sharing"
)

const v2Carol = "carol@example.com"

func newV2PromptShares(t *testing.T) *v2Session {
	t.Helper()
	f := newV2Session(t)
	enablePromptSharing(t, f.core)
	f.core.SetPromptSharingService(sharing.NewPromptService(f.core.Store, nil))
	return f
}

func seedPromptGroup(t *testing.T, f *v2Session, owner string) string {
	t.Helper()
	g := &store.PromptGroup{ID: idgen.New(), Name: "Templates", UserID: owner}
	if err := store.NewPromptGroupRepo(f.core.Store()).Create(t.Context(), g); err != nil {
		t.Fatalf("seed prompt group: %v", err)
	}
	return g.ID
}

func sharesPath(groupID string) string { return "/promptGroups/" + groupID + "/shares" }

func listShareEmails(t *testing.T, f *v2Session, caller, groupID string) map[string]string {
	t.Helper()
	rec := f.call(http.MethodGet, sharesPath(groupID), caller, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET shares = %d %s, want 200", rec.Code, rec.Body)
	}
	list := decodeBody[apicontract.PaginatedResponse[chatv2.PromptGroupShare]](t, rec)
	out := map[string]string{}
	for _, s := range list.Data {
		out[s.UserEmail] = s.AccessLevel
	}
	return out
}

func TestChatV2PromptGroupShares_Lifecycle(t *testing.T) {
	f := newV2PromptShares(t)
	group := seedPromptGroup(t, f, v2Alice)

	rec := f.call(http.MethodPost, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"Bob@Example.com","accessLevel":"resource_editor"},{"userEmail":"carol@example.com","accessLevel":"resource_viewer"}]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST shares = %d %s, want 201", rec.Code, rec.Body)
	}
	created := decodeBody[apicontract.PaginatedResponse[chatv2.PromptGroupShare]](t, rec)
	if len(created.Data) != 2 {
		t.Fatalf("POST returned %+v, want the two shares in request order", created.Data)
	}
	first := created.Data[0]
	want := chatv2.PromptGroupShare{ID: first.ID, Type: "promptGroupShare", GroupID: group, UserEmail: v2Bob, AccessLevel: "resource_editor", SharedByEmail: v2Alice, CreatedTime: first.CreatedTime, UpdatedTime: first.UpdatedTime}
	if diff := cmp.Diff(want, first); diff != "" {
		t.Errorf("created share mismatch (-want +got):\n%s", diff)
	}
	if first.CreatedTime == 0 || first.UpdatedTime == 0 {
		t.Errorf("times = %v %v, want both set", first.CreatedTime, first.UpdatedTime)
	}
	if created.Data[1].UserEmail != v2Carol {
		t.Errorf("second share = %q, want %q", created.Data[1].UserEmail, v2Carol)
	}

	if diff := cmp.Diff(map[string]string{v2Bob: "resource_editor", v2Carol: "resource_viewer"}, listShareEmails(t, f, v2Alice, group)); diff != "" {
		t.Errorf("list mismatch (-want +got):\n%s", diff)
	}

	rec = f.call(http.MethodPatch, sharesPath(group)+"/"+first.ID, v2Alice, `{"accessLevel":"resource_viewer"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH share = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeData[chatv2.PromptGroupShare](t, rec); got.AccessLevel != "resource_viewer" || got.UserEmail != v2Bob || got.GroupID != group {
		t.Errorf("patched share = %+v, want bob as viewer of the group", got)
	}

	rec = f.call(http.MethodDelete, sharesPath(group)+"/"+created.Data[1].ID, v2Alice, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE share = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec = f.call(http.MethodDelete, sharesPath(group)+"/"+created.Data[1].ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("DELETE of a share that is gone = %d, want 404", rec.Code)
	}

	rec = f.call(http.MethodPut, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"carol@example.com","accessLevel":"resource_editor"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT shares = %d %s, want 200", rec.Code, rec.Body)
	}
	replaced := decodeBody[apicontract.PaginatedResponse[chatv2.PromptGroupShare]](t, rec)
	if len(replaced.Data) != 1 || replaced.Data[0].UserEmail != v2Carol || replaced.Data[0].AccessLevel != "resource_editor" {
		t.Errorf("PUT returned %+v, want only carol as editor", replaced.Data)
	}

	rec = f.call(http.MethodPut, sharesPath(group), v2Alice, `{"shares":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT empty = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeBody[apicontract.PaginatedResponse[chatv2.PromptGroupShare]](t, rec); got.Data == nil || len(got.Data) != 0 {
		t.Errorf("PUT empty returned %+v, want an empty array", got.Data)
	}
}

func TestChatV2PromptGroupShares_CreateStopsAtTheCapAcrossRequests(t *testing.T) {
	f := newV2PromptShares(t)
	group := seedPromptGroup(t, f, v2Alice)
	if rec := f.call(http.MethodPost, sharesPath(group), v2Alice, manyShares(100)); rec.Code != http.StatusCreated {
		t.Fatalf("POST 100 shares = %d %s, want 201", rec.Code, rec.Body)
	}
	rec := f.call(http.MethodPost, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"one-more@example.com","accessLevel":"resource_viewer"}]}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("POST a 101st share = %d %s, want 422", rec.Code, rec.Body)
	}
	if rec = f.call(http.MethodPost, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"uaa@example.com","accessLevel":"resource_editor"}]}`); rec.Code != http.StatusCreated {
		t.Errorf("POST a change to an existing share at the cap = %d %s, want 201", rec.Code, rec.Body)
	}
}

func TestChatV2PromptGroupShares_Refusals(t *testing.T) {
	f := newV2PromptShares(t)
	group := seedPromptGroup(t, f, v2Alice)
	bobsGroup := seedPromptGroup(t, f, v2Bob)
	seed := f.call(http.MethodPost, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"bob@example.com","accessLevel":"resource_editor"}]}`)
	if seed.Code != http.StatusCreated {
		t.Fatalf("seed share = %d %s", seed.Code, seed.Body)
	}
	bobShare := decodeBody[apicontract.PaginatedResponse[chatv2.PromptGroupShare]](t, seed).Data[0].ID

	one := func(email, level string) string {
		return `{"shares":[{"userEmail":"` + email + `","accessLevel":"` + level + `"}]}`
	}
	tests := []struct {
		name        string
		method      string
		path        string
		caller      string
		body        string
		wantStatus  int
		wantDetails []string
	}{
		{name: "an editor cannot list the shares", method: http.MethodGet, path: sharesPath(group), caller: v2Bob, wantStatus: http.StatusNotFound},
		{name: "an editor cannot create shares", method: http.MethodPost, path: sharesPath(group), caller: v2Bob, body: one("carol@example.com", "resource_viewer"), wantStatus: http.StatusNotFound},
		{name: "an editor cannot replace shares", method: http.MethodPut, path: sharesPath(group), caller: v2Bob, body: `{"shares":[]}`, wantStatus: http.StatusNotFound},
		{name: "an editor cannot update a share", method: http.MethodPatch, path: sharesPath(group) + "/" + bobShare, caller: v2Bob, body: `{"accessLevel":"resource_viewer"}`, wantStatus: http.StatusNotFound},
		{name: "an editor cannot delete a share", method: http.MethodDelete, path: sharesPath(group) + "/" + bobShare, caller: v2Bob, wantStatus: http.StatusNotFound},
		{name: "another user's group answers 404", method: http.MethodGet, path: sharesPath(bobsGroup), caller: v2Alice, wantStatus: http.StatusNotFound},
		{name: "an unknown group answers 404", method: http.MethodGet, path: sharesPath(idgen.New()), caller: v2Alice, wantStatus: http.StatusNotFound},
		{name: "a group id that is not a UUID is 400", method: http.MethodGet, path: sharesPath("nope"), caller: v2Alice, wantStatus: http.StatusBadRequest},
		{name: "an empty batch is 422", method: http.MethodPost, path: sharesPath(group), caller: v2Alice, body: `{"shares":[]}`, wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares"}},
		{name: "sharing with oneself is 422", method: http.MethodPost, path: sharesPath(group), caller: v2Alice, body: one(v2Alice, "resource_viewer"), wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares[0].userEmail"}},
		{name: "a bad email is 422", method: http.MethodPost, path: sharesPath(group), caller: v2Alice, body: one("nobody", "resource_viewer"), wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares[0].userEmail"}},
		{name: "a role name is not an access level and is 422", method: http.MethodPost, path: sharesPath(group), caller: v2Alice, body: one("carol@example.com", "editor"), wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares[0].accessLevel"}},
		{name: "a repeated email is 422", method: http.MethodPut, path: sharesPath(group), caller: v2Alice, body: `{"shares":[{"userEmail":"carol@example.com","accessLevel":"resource_viewer"},{"userEmail":"CAROL@example.com","accessLevel":"resource_viewer"}]}`, wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares[1].userEmail"}},
		{name: "more than 100 shares is 422", method: http.MethodPut, path: sharesPath(group), caller: v2Alice, body: manyShares(101), wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"shares"}},
		{name: "an access level that is not resource_editor or resource_viewer on update is 422", method: http.MethodPatch, path: sharesPath(group) + "/" + bobShare, caller: v2Alice, body: `{"accessLevel":"owner"}`, wantStatus: http.StatusUnprocessableEntity, wantDetails: []string{"accessLevel"}},
		{name: "a missing access level on update is 422", method: http.MethodPatch, path: sharesPath(group) + "/" + bobShare, caller: v2Alice, body: `{}`, wantStatus: http.StatusUnprocessableEntity},
		{name: "updating a share the group does not have is 404", method: http.MethodPatch, path: sharesPath(group) + "/" + idgen.New(), caller: v2Alice, body: `{"accessLevel":"resource_viewer"}`, wantStatus: http.StatusNotFound},
		{name: "a share id that is not a UUID is 400", method: http.MethodDelete, path: sharesPath(group) + "/nobody", caller: v2Alice, wantStatus: http.StatusBadRequest, wantDetails: []string{"id"}},
		{name: "a share of another group answers 404 under this one", method: http.MethodDelete, path: sharesPath(bobsGroup) + "/" + bobShare, caller: v2Bob, wantStatus: http.StatusNotFound},
		{name: "an unknown body field is 400", method: http.MethodPost, path: sharesPath(group), caller: v2Alice, body: `{"shares":[],"extra":1}`, wantStatus: http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.call(tc.method, tc.path, tc.caller, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s %s = %d %s, want %d", tc.method, tc.path, rec.Code, rec.Body, tc.wantStatus)
			}
			if tc.wantDetails == nil {
				return
			}
			body := decodeBody[struct {
				ValidationDetails map[string][]string `json:"validationDetails"`
			}](t, rec)
			var got []string
			for field := range body.ValidationDetails {
				got = append(got, field)
			}
			slices.Sort(got)
			if diff := cmp.Diff(tc.wantDetails, got); diff != "" {
				t.Errorf("validation fields mismatch (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("the refused calls changed nothing", func(t *testing.T) {
		if diff := cmp.Diff(map[string]string{v2Bob: "resource_editor"}, listShareEmails(t, f, v2Alice, group)); diff != "" {
			t.Errorf("shares mismatch (-want +got):\n%s", diff)
		}
	})
}

func manyShares(n int) string {
	body := `{"shares":[`
	for i := range n {
		if i > 0 {
			body += ","
		}
		body += `{"userEmail":"u` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `@example.com","accessLevel":"resource_viewer"}`
	}
	return body + `]}`
}

func TestChatV2PromptGroupShares_SharingOffAnswers501(t *testing.T) {
	f := newV2Session(t)
	group := seedPromptGroup(t, f, v2Alice)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
		body := ""
		if method != http.MethodGet {
			body = `{"shares":[]}`
		}
		if rec := f.call(method, sharesPath(group), v2Alice, body); rec.Code != http.StatusNotImplemented {
			t.Errorf("%s shares with sharing off = %d %s, want 501", method, rec.Code, rec.Body)
		}
	}
}

func TestChatV2PromptGroupShares_ListMatchesV1(t *testing.T) {
	f := newV2PromptShares(t)
	group := seedPromptGroup(t, f, v2Alice)
	if rec := f.call(http.MethodPost, sharesPath(group), v2Alice, `{"shares":[{"userEmail":"bob@example.com","accessLevel":"resource_viewer"}]}`); rec.Code != http.StatusCreated {
		t.Fatalf("seed share = %d %s, want 201", rec.Code, rec.Body)
	}

	v1 := httptest.NewRecorder()
	f.a.Mux().ServeHTTP(v1, withIdentity(httptest.NewRequest(http.MethodGet, "/api/v1/prompts/groups/"+group+"/shares", nil), v2Alice))
	if v1.Code != http.StatusOK {
		t.Fatalf("v1 list = %d %s", v1.Code, v1.Body)
	}
	v1List := decodeBody[PaginatedResponse[map[string]any]](t, v1)
	got := listShareEmails(t, f, v2Alice, group)
	if len(got) != 1 || len(v1List.Data) != 1 {
		t.Errorf("v2 lists %d shares, v1 lists %d, want 1 each", len(got), len(v1List.Data))
	}
	if got["bob@example.com"] != "resource_viewer" {
		t.Errorf("v2 shares = %v, want bob@example.com as viewer", got)
	}
}
