// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const v2PromptGroupsPath = "/promptGroups"

func (f *v2Session) createPromptGroup(caller, body string) chatv2.PromptGroup {
	f.t.Helper()
	rec := f.call(http.MethodPost, v2PromptGroupsPath, caller, body)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create prompt group = %d %s, want 201", rec.Code, rec.Body)
	}
	return decodeData[chatv2.PromptGroup](f.t, rec)
}

func (f *v2Session) shareGroup(groupID, owner, recipient, level string) {
	f.t.Helper()
	enablePromptSharing(f.t, f.core)
	repo := store.NewResourceAccessShareRepo(f.core.Store())
	if _, _, err := repo.BatchShare(f.t.Context(), groupID, store.ResourceTypePromptGroup,
		[]store.ShareInput{{UserEmail: recipient, AccessLevel: level}}, owner); err != nil {
		f.t.Fatalf("share group %s with %s: %v", groupID, recipient, err)
	}
}

const newGroupBody = `{"name":"Ticket summary","description":"d","category":"Support","command":"sum","initialPrompt":"Summarize it"}`

func TestChatV2PromptGroupLifecycle(t *testing.T) {
	f := newV2Session(t)

	created := f.createPromptGroup(v2Alice, newGroupBody)
	if created.Type != "promptGroup" || created.UserID != v2Alice || created.AccessLevel != nil {
		t.Fatalf("created = %+v, want type promptGroup, alice as owner, no accessLevel while sharing is off", created)
	}
	if created.ProductionPrompt == nil || created.ProductionPrompt.Type != "prompt" || created.ProductionPrompt.Version != 1 || created.ProductionPrompt.PromptText != "Summarize it" {
		t.Fatalf("productionPrompt = %+v, want version 1 holding the initial text", created.ProductionPrompt)
	}

	rec := f.call(http.MethodPatch, v2PromptGroupsPath+"/"+created.ID, v2Alice, `{"name":"Renamed","description":null,"initialPrompt":"Second text"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %s, want 200", rec.Code, rec.Body)
	}
	updated := decodeData[chatv2.PromptGroup](t, rec)
	if updated.Name != "Renamed" || updated.Description != nil || updated.Category == nil || *updated.Category != "Support" {
		t.Errorf("updated = %+v, want the name changed, description cleared and category kept", updated)
	}
	if updated.ProductionPrompt == nil || updated.ProductionPrompt.Version != 2 || updated.ProductionPrompt.PromptText != "Second text" {
		t.Errorf("productionPrompt = %+v, want a promoted version 2", updated.ProductionPrompt)
	}

	for _, pinned := range []bool{true, true, false} {
		body := `{"pinned":false}`
		if pinned {
			body = `{"pinned":true}`
		}
		rec = f.call(http.MethodPut, v2PromptGroupsPath+"/"+created.ID+"/pin", v2Alice, body)
		if rec.Code != http.StatusOK {
			t.Fatalf("pin %v = %d %s, want 200", pinned, rec.Code, rec.Body)
		}
		if got := decodeData[chatv2.PromptGroup](t, rec); got.IsPinned != pinned {
			t.Errorf("isPinned = %v after pin %v, want it to follow the request", got.IsPinned, pinned)
		}
	}

	rec = f.call(http.MethodGet, v2PromptGroupsPath+"?pageSize=1", v2Alice, "")
	list := decodeBody[struct {
		Data []chatv2.PromptGroup `json:"data"`
		Meta struct {
			Pagination struct {
				TotalCount int `json:"count"`
			} `json:"pagination"`
		} `json:"meta"`
	}](t, rec)
	if rec.Code != http.StatusOK || len(list.Data) != 1 || list.Data[0].ID != created.ID || list.Meta.Pagination.TotalCount != 1 {
		t.Fatalf("list = %d %s, want the one group", rec.Code, rec.Body)
	}

	if rec = f.call(http.MethodDelete, v2PromptGroupsPath+"/"+created.ID, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec = f.call(http.MethodGet, v2PromptGroupsPath+"/"+created.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", rec.Code)
	}
}

func TestChatV2PromptGroupOfAnotherUserAnswers404(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	path := v2PromptGroupsPath + "/" + group.ID

	tests := []struct {
		name         string
		method, path string
		body         string
	}{
		{"get", http.MethodGet, path, ""},
		{"update", http.MethodPatch, path, `{"name":"x"}`},
		{"delete", http.MethodDelete, path, ""},
		{"pin", http.MethodPut, path + "/pin", `{"pinned":true}`},
		{"export", http.MethodGet, path + "/export", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := f.call(tt.method, tt.path, v2Bob, tt.body); rec.Code != http.StatusNotFound {
				t.Errorf("%s by bob = %d %s, want 404", tt.name, rec.Code, rec.Body)
			}
		})
	}
	rec := f.call(http.MethodGet, v2PromptGroupsPath, v2Bob, "")
	if got := decodeBody[struct {
		Data []chatv2.PromptGroup `json:"data"`
	}](t, rec); len(got.Data) != 0 {
		t.Errorf("bob's list = %s, want it empty", rec.Body)
	}
}

func TestChatV2PromptGroupSharingRoles(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	editor, viewer := "editor@example.com", "viewer@example.com"
	f.shareGroup(group.ID, v2Alice, editor, "resource_editor")
	f.shareGroup(group.ID, v2Alice, viewer, "resource_viewer")
	path := v2PromptGroupsPath + "/" + group.ID

	tests := []struct {
		name         string
		caller       string
		method, path string
		body         string
		want         int
	}{
		{"viewer reads", viewer, http.MethodGet, path, "", http.StatusOK},
		{"viewer exports", viewer, http.MethodGet, path + "/export", "", http.StatusOK},
		{"viewer cannot update", viewer, http.MethodPatch, path, `{"name":"x"}`, http.StatusNotFound},
		{"viewer cannot pin", viewer, http.MethodPut, path + "/pin", `{"pinned":true}`, http.StatusNotFound},
		{"viewer cannot delete", viewer, http.MethodDelete, path, "", http.StatusNotFound},
		{"editor updates", editor, http.MethodPatch, path, `{"name":"by editor"}`, http.StatusOK},
		{"editor pins", editor, http.MethodPut, path + "/pin", `{"pinned":true}`, http.StatusOK},
		{"editor cannot change the command", editor, http.MethodPatch, path, `{"command":"hijack"}`, http.StatusForbidden},
		{"editor cannot delete", editor, http.MethodDelete, path, "", http.StatusNotFound},
		{"owner changes the command", v2Alice, http.MethodPatch, path, `{"command":"owner-cmd"}`, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := f.call(tt.method, tt.path, tt.caller, tt.body); rec.Code != tt.want {
				t.Errorf("%s = %d %s, want %d", tt.name, rec.Code, rec.Body, tt.want)
			}
		})
	}

	levels := map[string]string{v2Alice: "owner", editor: "resource_editor", viewer: "resource_viewer"}
	for caller, want := range levels {
		rec := f.call(http.MethodGet, v2PromptGroupsPath, caller, "")
		list := decodeBody[struct {
			Data []chatv2.PromptGroup `json:"data"`
		}](t, rec)
		if len(list.Data) != 1 || list.Data[0].AccessLevel == nil || *list.Data[0].AccessLevel != want {
			t.Errorf("list for %s = %s, want accessLevel %s", caller, rec.Body, want)
		}
		rec = f.call(http.MethodGet, path, caller, "")
		if got := decodeData[chatv2.PromptGroup](t, rec); got.AccessLevel == nil || *got.AccessLevel != want {
			t.Errorf("get for %s = %s, want accessLevel %s", caller, rec.Body, want)
		}
	}
}

func TestChatV2PromptGroupRequestValidation(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)
	other := f.createPromptGroup(v2Alice, `{"name":"Other","initialPrompt":"x"}`)
	path := v2PromptGroupsPath + "/" + group.ID
	long := strings.Repeat("a", 256)

	tests := []struct {
		name         string
		method, path string
		body         string
		want         int
	}{
		{"create without a name", http.MethodPost, v2PromptGroupsPath, `{"initialPrompt":"x"}`, http.StatusUnprocessableEntity},
		{"create with a long name", http.MethodPost, v2PromptGroupsPath, `{"name":"` + long + `","initialPrompt":"x"}`, http.StatusUnprocessableEntity},
		{"create without a prompt", http.MethodPost, v2PromptGroupsPath, `{"name":"n"}`, http.StatusUnprocessableEntity},
		{"create with a used command", http.MethodPost, v2PromptGroupsPath, `{"name":"n","command":"sum","initialPrompt":"x"}`, http.StatusConflict},
		{"create with an unknown field", http.MethodPost, v2PromptGroupsPath, `{"name":"n","initialPrompt":"x","bogus":1}`, http.StatusBadRequest},
		{"update with a null name", http.MethodPatch, path, `{"name":null}`, http.StatusUnprocessableEntity},
		{"update with an empty prompt", http.MethodPatch, path, `{"initialPrompt":""}`, http.StatusUnprocessableEntity},
		{"update with a used command", http.MethodPatch, v2PromptGroupsPath + "/" + other.ID, `{"command":"sum"}`, http.StatusConflict},
		{"update with an unknown field", http.MethodPatch, path, `{"bogus":1}`, http.StatusBadRequest},
		{"pin without pinned", http.MethodPut, path + "/pin", `{}`, http.StatusUnprocessableEntity},
		{"import of another version", http.MethodPost, v2PromptGroupsPath + "/import", `{"promptData":{"version":"2.0","prompt":{"name":"n","promptText":"t"}}}`, http.StatusUnprocessableEntity},
		{"import without text", http.MethodPost, v2PromptGroupsPath + "/import", `{"promptData":{"version":"1.0","prompt":{"name":"n"}}}`, http.StatusUnprocessableEntity},
		{"get with a bad id", http.MethodGet, v2PromptGroupsPath + "/nope", "", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := f.call(tt.method, tt.path, v2Alice, tt.body); rec.Code != tt.want {
				t.Errorf("%s = %d %s, want %d", tt.name, rec.Code, rec.Body, tt.want)
			}
		})
	}
}

func TestChatV2PromptGroupExportImportRoundTrip(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)

	rec := f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID+"/export", v2Alice, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export = %d %v, want 200 as an attachment", rec.Code, rec.Header())
	}
	exported := decodeBody[chatv2.PromptExport](t, rec)
	if exported.Version != "1.0" || exported.ExportedAt == 0 || exported.Prompt.PromptText != "Summarize it" || exported.Prompt.Metadata.OriginalVersion != 1 {
		t.Fatalf("export = %s, want version 1.0 with the production text and its original version", rec.Body)
	}

	body := `{"promptData":` + rec.Body.String() + `,"preserveCategory":false}`
	rec = f.call(http.MethodPost, v2PromptGroupsPath+"/import", v2Bob, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import = %d %s, want 201", rec.Code, rec.Body)
	}
	got := decodeData[chatv2.PromptImportResult](t, rec)
	if got.PromptGroup.UserID != v2Bob || got.PromptGroup.Category != nil || got.PromptGroup.Command == nil || *got.PromptGroup.Command != "sum" || len(got.Warnings) != 0 {
		t.Errorf("import = %s, want bob's copy with the command kept, the category dropped and no warnings", rec.Body)
	}

	rec = f.call(http.MethodPost, v2PromptGroupsPath+"/import", v2Bob, body)
	got = decodeData[chatv2.PromptImportResult](t, rec)
	if got.PromptGroup.Command == nil || *got.PromptGroup.Command != "sum-2" || len(got.Warnings) != 1 {
		t.Errorf("second import = %s, want the command renamed to sum-2 with one warning", rec.Body)
	}
	if got.Warnings == nil {
		t.Errorf("warnings is null, want an array")
	}
}

func TestChatV2PromptGroupImportReadsV1Export(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)

	v1Rec := httptest.NewRecorder()
	f.a.Mux().ServeHTTP(v1Rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/v1/prompts/groups/"+group.ID+"/export", nil), v2Alice))
	if v1Rec.Code != http.StatusOK || !strings.Contains(v1Rec.Body.String(), "originalCreatedAt") {
		t.Fatalf("v1 export = %d %s, want 200 with originalCreatedAt", v1Rec.Code, v1Rec.Body)
	}

	rec := f.call(http.MethodPost, v2PromptGroupsPath+"/import", v2Bob, `{"promptData":`+v1Rec.Body.String()+`}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("v2 import of a v1 export = %d %s, want 201", rec.Code, rec.Body)
	}

	rec = f.call(http.MethodPost, v2PromptGroupsPath+"/import", v2Bob, `{"promptData":{"version":"1.0","prompt":{"name":"n","promptText":"t","metadata":{"surprise":1}}}}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("import with an unknown metadata key = %d %s, want 400", rec.Code, rec.Body)
	}
}

func TestChatV2PromptGroupMatchesV1(t *testing.T) {
	f := newV2Session(t)
	group := f.createPromptGroup(v2Alice, newGroupBody)

	rec := f.call(http.MethodGet, v2PromptGroupsPath+"/"+group.ID, v2Alice, "")
	v2 := decodeData[chatv2.PromptGroup](t, rec)
	v1Rec := httptest.NewRecorder()
	f.a.Mux().ServeHTTP(v1Rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/v1/prompts/groups/"+group.ID, nil), v2Alice))
	v1 := decodeBody[PromptGroupResponse](t, v1Rec)
	if v1.Name != v2.Name || v1.UserID != v2.UserID || v1.ProductionPrompt == nil || v2.ProductionPrompt == nil || v1.ProductionPrompt.PromptText != v2.ProductionPrompt.PromptText {
		t.Errorf("v2 = %+v, v1 = %+v, want the same group", v2, v1)
	}
}

func TestChatV2PromptGroupEmptyCommandIsStoredAsNone(t *testing.T) {
	f := newV2Session(t)
	f.createPromptGroup(v2Alice, `{"name":"one","initialPrompt":"a","command":""}`)
	second := f.createPromptGroup(v2Alice, `{"name":"two","initialPrompt":"b","command":""}`)
	if second.Command != nil {
		t.Errorf("command = %q, want none", *second.Command)
	}
	rec := f.call(http.MethodPatch, v2PromptGroupsPath+"/"+second.ID, v2Alice, `{"command":""}`)
	if rec.Code != http.StatusOK {
		t.Errorf("clearing the command with an empty string = %d %s, want 200", rec.Code, rec.Body)
	}
}
