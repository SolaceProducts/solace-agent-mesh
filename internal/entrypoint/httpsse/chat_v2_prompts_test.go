// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
)

func (f *v2Session) addPrompt(caller, groupID, text string) chatv2.Prompt {
	f.t.Helper()
	rec := f.call(http.MethodPost, v2PromptGroupsPath+"/"+groupID+"/prompts", caller, fmt.Sprintf(`{"promptText":%q}`, text))
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create prompt = %d %s, want 201", rec.Code, rec.Body)
	}
	return decodeData[chatv2.Prompt](f.t, rec)
}

func (f *v2Session) productionOf(caller, groupID string) string {
	f.t.Helper()
	rec := f.call(http.MethodGet, v2PromptGroupsPath+"/"+groupID, caller, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("get group = %d %s, want 200", rec.Code, rec.Body)
	}
	group := decodeData[chatv2.PromptGroup](f.t, rec)
	if group.ProductionPrompt == nil {
		return ""
	}
	return group.ProductionPrompt.ID
}

func TestChatV2PromptVersionLifecycle(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	first := group.ProductionPrompt.ID

	second := f.addPrompt(v2Alice, group.ID, "Second text")
	if second.Version != 2 || second.Type != "prompt" || second.GroupID != group.ID || second.PromptText != "Second text" {
		t.Fatalf("second = %+v, want version 2 of the group", second)
	}
	if got := f.productionOf(v2Alice, group.ID); got != first {
		t.Errorf("production = %s after adding a version, want the first (%s) to stay", got, first)
	}

	list := decodeBody[apicontract.PaginatedResponse[chatv2.Prompt]](t, f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID+"/prompts", v2Alice, ""))
	gotIDs := []string{}
	for _, p := range list.Data {
		gotIDs = append(gotIDs, p.ID)
	}
	if diff := cmp.Diff([]string{second.ID, first}, gotIDs); diff != "" {
		t.Errorf("version list mismatch, want newest first (-want +got):\n%s", diff)
	}
	if list.Meta.Pagination.Count != 2 {
		t.Errorf("count = %d, want 2", list.Meta.Pagination.Count)
	}

	rec := f.call(http.MethodPatch, "/prompts/"+second.ID, v2Alice, `{"promptText":"Edited text"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update prompt = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := decodeData[chatv2.Prompt](t, rec); got.PromptText != "Edited text" || got.Version != 2 {
		t.Errorf("updated = %+v, want the text replaced and the version kept", got)
	}

	for range 2 {
		rec = f.call(http.MethodPut, "/prompts/"+second.ID+"/production", v2Alice, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("make production = %d %s, want 200", rec.Code, rec.Body)
		}
	}
	if got := f.productionOf(v2Alice, group.ID); got != second.ID {
		t.Errorf("production = %s, want the promoted version %s", got, second.ID)
	}

	if rec = f.call(http.MethodDelete, "/prompts/"+second.ID, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete production prompt = %d %s, want 204", rec.Code, rec.Body)
	}
	if got := f.productionOf(v2Alice, group.ID); got != first {
		t.Errorf("production = %s after deleting the production version, want the remaining %s", got, first)
	}

	if rec = f.call(http.MethodDelete, "/prompts/"+first, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete last prompt = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec = f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get group after deleting its last prompt = %d, want 404", rec.Code)
	}
}

func TestChatV2PromptVersionRoles(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	f.shareGroup(group.ID, v2Alice, v2Bob, "resource_viewer")
	f.shareGroup(group.ID, v2Alice, v2Carol, "resource_editor")
	prompt := group.ProductionPrompt.ID
	stranger := "dave@example.com"

	tests := []struct {
		name   string
		caller string
		method string
		path   string
		body   string
		want   int
	}{
		{"owner lists", v2Alice, http.MethodGet, v2PromptGroupsPath + "/" + group.ID + "/prompts", "", http.StatusOK},
		{"viewer lists", v2Bob, http.MethodGet, v2PromptGroupsPath + "/" + group.ID + "/prompts", "", http.StatusOK},
		{"stranger lists", stranger, http.MethodGet, v2PromptGroupsPath + "/" + group.ID + "/prompts", "", http.StatusNotFound},
		{"viewer adds", v2Bob, http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", `{"promptText":"x"}`, http.StatusNotFound},
		{"stranger adds", stranger, http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", `{"promptText":"x"}`, http.StatusNotFound},
		{"editor adds", v2Carol, http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", `{"promptText":"from carol"}`, http.StatusCreated},
		{"viewer edits", v2Bob, http.MethodPatch, "/prompts/" + prompt, `{"promptText":"x"}`, http.StatusNotFound},
		{"stranger edits", stranger, http.MethodPatch, "/prompts/" + prompt, `{"promptText":"x"}`, http.StatusNotFound},
		{"editor edits", v2Carol, http.MethodPatch, "/prompts/" + prompt, `{"promptText":"edited"}`, http.StatusOK},
		{"viewer promotes", v2Bob, http.MethodPut, "/prompts/" + prompt + "/production", "", http.StatusNotFound},
		{"editor promotes", v2Carol, http.MethodPut, "/prompts/" + prompt + "/production", "", http.StatusOK},
		{"editor deletes", v2Carol, http.MethodDelete, "/prompts/" + prompt, "", http.StatusNotFound},
		{"viewer deletes", v2Bob, http.MethodDelete, "/prompts/" + prompt, "", http.StatusNotFound},
		{"unknown prompt", v2Alice, http.MethodPatch, "/prompts/0190f5f0-3b4c-7d5e-8f6a-7b8c9d0e1f2a", `{"promptText":"x"}`, http.StatusNotFound},
		{"owner deletes", v2Alice, http.MethodDelete, "/prompts/" + prompt, "", http.StatusNoContent},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if rec := f.call(tc.method, tc.path, tc.caller, tc.body); rec.Code != tc.want {
				t.Errorf("%s %s as %s = %d %s, want %d", tc.method, tc.path, tc.caller, rec.Code, rec.Body, tc.want)
			}
		})
	}
}

func TestChatV2PromptVersionValidation(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	prompt := group.ProductionPrompt.ID
	tooLong := strings.Repeat("a", 10001)

	tests := []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"add with empty text", http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", `{"promptText":""}`, http.StatusUnprocessableEntity},
		{"add with text over 10000", http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", fmt.Sprintf(`{"promptText":%q}`, tooLong), http.StatusUnprocessableEntity},
		{"add with a v1 field", http.MethodPost, v2PromptGroupsPath + "/" + group.ID + "/prompts", `{"promptText":"x","description":"y"}`, http.StatusBadRequest},
		{"edit with empty text", http.MethodPatch, "/prompts/" + prompt, `{"promptText":"  "}`, http.StatusUnprocessableEntity},
		{"edit with an unknown field", http.MethodPatch, "/prompts/" + prompt, `{"promptText":"x","extra":1}`, http.StatusBadRequest},
		{"edit a prompt id that is not a UUID", http.MethodPatch, "/prompts/nope", `{"promptText":"x"}`, http.StatusBadRequest},
		{"list a group id that is not a UUID", http.MethodGet, v2PromptGroupsPath + "/nope/prompts", "", http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if rec := f.call(tc.method, tc.path, v2Alice, tc.body); rec.Code != tc.want {
				t.Errorf("%s %s = %d %s, want %d", tc.method, tc.path, rec.Code, rec.Body, tc.want)
			}
		})
	}
}

func TestChatV2PromptVersionListMatchesV1(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	f.addPrompt(v2Alice, group.ID, "Second text")

	v1Rec := httptest.NewRecorder()
	f.a.Mux().ServeHTTP(v1Rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/v1/prompts/groups/"+group.ID+"/prompts", nil), v2Alice))
	v1 := decodeBody[apicontract.PaginatedResponse[PromptResponse]](t, v1Rec)
	v2 := decodeBody[apicontract.PaginatedResponse[chatv2.Prompt]](t, f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID+"/prompts", v2Alice, ""))

	v1IDs, v2IDs := map[string]int{}, map[string]int{}
	for _, p := range v1.Data {
		v1IDs[p.ID] = p.Version
	}
	for _, p := range v2.Data {
		v2IDs[p.ID] = p.Version
	}
	if diff := cmp.Diff(v1IDs, v2IDs); diff != "" {
		t.Errorf("prompt versions differ between v1 and v2 (-v1 +v2):\n%s", diff)
	}
}

func TestChatV2PromptVersionList_PagesNewestFirstWithTheFullTotal(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	second := f.addPrompt(v2Alice, group.ID, "Second text")
	third := f.addPrompt(v2Alice, group.ID, "Third text")

	var got []string
	for page := 1; page <= 3; page++ {
		rec := f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID+"/prompts?pageSize=1&pageNumber="+strconv.Itoa(page), v2Alice, "")
		list := decodeBody[apicontract.PaginatedResponse[chatv2.Prompt]](t, rec)
		if list.Meta.Pagination.Count != 3 || len(list.Data) != 1 {
			t.Fatalf("page %d = %d items of %d, want 1 of 3", page, len(list.Data), list.Meta.Pagination.Count)
		}
		got = append(got, list.Data[0].ID)
	}
	if diff := cmp.Diff([]string{third.ID, second.ID, group.ProductionPrompt.ID}, got); diff != "" {
		t.Errorf("versions across pages mismatch, want newest first (-want +got):\n%s", diff)
	}
}
