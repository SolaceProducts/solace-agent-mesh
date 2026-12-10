// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/eventlog"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/google/go-cmp/cmp"
)

type v2Projects struct {
	t       *testing.T
	core    *entrypoint.GatewayCore
	repo    *store.ProjectRepo
	svc     *artifact.ScopedService
	handler *projectHandler
	mux     *http.ServeMux
	events  *eventlog.MemoryEventLog
}

func newV2Projects(t *testing.T) *v2Projects {
	t.Helper()
	adapter, core, sessRepo, _, _ := setupTestAdapterWithDB(t)
	svc := &artifact.ScopedService{Inner: memory.New(), Scope: "namespace", Namespace: "test-ns"}
	repo := store.NewProjectRepo(core.Store())
	events := eventlog.NewMemoryEventLog()
	indexer := &projectIndexer{artSvc: svc, sseManager: NewSSEManager(16, adapter.logger), eventLog: events, logger: adapter.logger}
	ph := &projectHandler{
		core: core, projectRepo: repo, projectUserRepo: store.NewProjectUserRepo(core.Store()),
		sessRepo: sessRepo, artSvc: svc, logger: adapter.logger, indexer: indexer,
	}
	pah := &projectArtifactHandler{core: core, projectRepo: repo, artSvc: svc, logger: adapter.logger, indexer: indexer}
	ops := &operationHandler{core: core, reader: operationReader{eventLog: events}}

	routes := append(ph.chatV2Routes(), pah.chatV2Routes(ph)...)
	routes = append(routes, ops.chatV2Routes()...)
	mux := http.NewServeMux()
	apicontract.Mount(mux, chatv2.Prefix, routes, chatV2Guard(originPolicy{}), nil)
	return &v2Projects{t: t, core: core, repo: repo, svc: svc, handler: ph, mux: mux, events: events}
}

func (f *v2Projects) send(method, path, caller, contentType string, body io.Reader) *httptest.ResponseRecorder {
	f.t.Helper()
	req := withIdentity(httptest.NewRequest(method, chatv2.Prefix+path, body), caller)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

func (f *v2Projects) json(method, path, caller, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.send(method, path, caller, "application/json", strings.NewReader(body))
}

func (f *v2Projects) create(caller, name string) chatv2.Project {
	f.t.Helper()
	rec := f.json(http.MethodPost, "/projects", caller, `{"name":"`+name+`","description":"d"}`)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create project = %d %s, want 201", rec.Code, rec.Body)
	}
	return decodeData[chatv2.Project](f.t, rec)
}

func multipartBody(t *testing.T, fileName, content string, fields map[string]string) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(content))
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	_ = w.Close()
	return w.FormDataContentType(), &buf
}

func (f *v2Projects) upload(caller, projectID, fileName, content string) *httptest.ResponseRecorder {
	f.t.Helper()
	contentType, body := multipartBody(f.t, fileName, content, nil)
	return f.send(http.MethodPost, "/projects/"+projectID+"/artifacts", caller, contentType, body)
}

func (f *v2Projects) operationReaches(caller, operationID, status string) apicontract.Operation {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 5*time.Second)
	defer cancel()
	stream, err := f.events.Subscribe(ctx, operationID, 0)
	if err != nil {
		f.t.Fatalf("Subscribe(%s) = %v", operationID, err)
	}
	for event := range stream {
		var body operationEvent
		if json.Unmarshal(event.Payload, &body) == nil && (body.Type == "task_completed" || body.Type == "indexing_failed" || body.Type == "task_error") {
			break
		}
	}
	rec := f.json(http.MethodGet, "/operations/"+operationID, caller, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("get operation = %d %s, want 200", rec.Code, rec.Body)
	}
	op := decodeData[apicontract.Operation](f.t, rec)
	if op.Status != status {
		f.t.Fatalf("operation %s is %q, want %q", operationID, op.Status, status)
	}
	return op
}

func TestChatV2ProjectCRUD_OwnerCreatesReadsUpdatesAndDeletes(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Runbooks")
	if project.Type != "project" || project.CreatedBy != v2Alice || project.CreatedTime == 0 {
		t.Fatalf("created project = %+v, want type project owned by alice with a created time", project)
	}

	got := decodeData[chatv2.Project](t, f.json(http.MethodGet, "/projects/"+project.ID, v2Alice, ""))
	if got.ArtifactCount == nil || *got.ArtifactCount != 0 {
		t.Errorf("a single project's artifactCount = %v, want 0", got.ArtifactCount)
	}

	rec := f.json(http.MethodPatch, "/projects/"+project.ID, v2Alice, `{"description":null,"systemPrompt":"be brief"}`)
	updated := decodeData[chatv2.Project](t, rec)
	if rec.Code != http.StatusOK || updated.Description != nil || updated.SystemPrompt == nil || *updated.SystemPrompt != "be brief" || updated.Name != "Runbooks" {
		t.Fatalf("patch = %d %+v, want description cleared, prompt set, name kept", rec.Code, updated)
	}

	if rec := f.json(http.MethodDelete, "/projects/"+project.ID, v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := f.json(http.MethodGet, "/projects/"+project.ID, v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d, want 404", rec.Code)
	}
}

func TestChatV2ProjectCreate_RejectsABadNameWithAFieldAndADuplicateWith409(t *testing.T) {
	f := newV2Projects(t)
	f.create(v2Alice, "Runbooks")

	dup := f.json(http.MethodPost, "/projects", v2Alice, `{"name":"Runbooks"}`)
	if dup.Code != http.StatusConflict {
		t.Errorf("duplicate name = %d, want 409", dup.Code)
	}
	blank := f.json(http.MethodPost, "/projects", v2Alice, `{"name":"   "}`)
	if blank.Code != http.StatusUnprocessableEntity || !strings.Contains(blank.Body.String(), `"name"`) {
		t.Errorf("blank name = %d %s, want 422 naming the field", blank.Code, blank.Body)
	}
	if rec := f.json(http.MethodPost, "/projects", v2Bob, `{"name":"Runbooks"}`); rec.Code != http.StatusCreated {
		t.Errorf("another user's same name = %d, want 201", rec.Code)
	}
}

func TestChatV2ProjectUpdate_NullNameIs422(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Runbooks")
	rec := f.json(http.MethodPatch, "/projects/"+project.ID, v2Alice, `{"name":null}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("null name = %d %s, want 422", rec.Code, rec.Body)
	}
}

func TestChatV2ProjectList_PagesAndExpandsArtifactCount(t *testing.T) {
	f := newV2Projects(t)
	first := f.create(v2Alice, "A")
	f.create(v2Alice, "B")
	f.create(v2Bob, "Bobs")
	if rec := f.upload(v2Alice, first.ID, "notes.md", "# notes"); rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body)
	}

	rec := f.json(http.MethodGet, "/projects?pageSize=1&expand=artifactCount", v2Alice, "")
	var body struct {
		Data []chatv2.Project `json:"data"`
		Meta struct {
			Pagination struct {
				Count int `json:"count"`
			} `json:"pagination"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	if len(body.Data) != 1 || body.Meta.Pagination.Count != 2 {
		t.Errorf("page = %d items of %d, want 1 of 2 (bob's project is not alice's)", len(body.Data), body.Meta.Pagination.Count)
	}
	if body.Data[0].ArtifactCount == nil {
		t.Errorf("expand=artifactCount left artifactCount null")
	}
	if rec := f.json(http.MethodGet, "/projects?expand=bogus", v2Alice, ""); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("expand=bogus = %d, want 422", rec.Code)
	}
}

func TestChatV2ProjectList_EachPageHoldsDifferentProjectsAndTheTotalIsComplete(t *testing.T) {
	f := newV2Projects(t)
	want := map[string]bool{}
	for _, name := range []string{"A", "B", "C"} {
		want[f.create(v2Alice, name).ID] = true
	}
	f.create(v2Bob, "Bobs")

	got := map[string]bool{}
	for page := 1; page <= 4; page++ {
		rec := f.json(http.MethodGet, "/projects?pageSize=1&pageNumber="+strconv.Itoa(page), v2Alice, "")
		var body struct {
			Data []chatv2.Project `json:"data"`
			Meta struct {
				Pagination struct {
					Count int `json:"count"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("GET /projects page %d = %d %s", page, rec.Code, rec.Body)
		}
		if body.Meta.Pagination.Count != len(want) {
			t.Errorf("page %d count = %d, want %d", page, body.Meta.Pagination.Count, len(want))
		}
		wantItems := 1
		if page > len(want) {
			wantItems = 0
		}
		if len(body.Data) != wantItems {
			t.Fatalf("page %d holds %d projects, want %d", page, len(body.Data), wantItems)
		}
		for _, project := range body.Data {
			if got[project.ID] {
				t.Errorf("page %d repeats project %s", page, project.ID)
			}
			got[project.ID] = true
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("projects across pages mismatch (-want +got):\n%s", diff)
	}
}

func TestChatV2Project_AnotherUserGets404OnEveryRoute(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Secret")
	f.upload(v2Alice, project.ID, "plan.txt", "plan")

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/projects/" + project.ID, ""},
		{http.MethodPatch, "/projects/" + project.ID, `{"name":"Mine"}`},
		{http.MethodDelete, "/projects/" + project.ID, ""},
		{http.MethodPut, "/projects/" + project.ID + "/pin", `{"isPinned":true}`},
		{http.MethodGet, "/projects/" + project.ID + "/export", ""},
		{http.MethodGet, "/projects/" + project.ID + "/artifacts", ""},
		{http.MethodPatch, "/projects/" + project.ID + "/artifacts/plan.txt", `{"description":"x"}`},
		{http.MethodDelete, "/projects/" + project.ID + "/artifacts/plan.txt", ""},
	} {
		if rec := f.json(tc.method, tc.path, v2Bob, tc.body); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s as another user = %d %s, want 404", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
	contentType, body := multipartBody(t, "x.txt", "x", nil)
	if rec := f.send(http.MethodPost, "/projects/"+project.ID+"/artifacts", v2Bob, contentType, body); rec.Code != http.StatusNotFound {
		t.Errorf("upload as another user = %d, want 404", rec.Code)
	}
	if rec := f.send(http.MethodPost, "/projects/"+project.ID+"/artifacts", v2Bob, "multipart/form-data; boundary=x", strings.NewReader("not a form")); rec.Code != http.StatusNotFound {
		t.Errorf("upload of an unreadable form as another user = %d, want 404 before the form is read", rec.Code)
	}
	if rec := f.json(http.MethodGet, "/projects/"+project.ID, v2Alice, ""); rec.Code != http.StatusOK {
		t.Errorf("the owner's project was changed or lost: %d", rec.Code)
	}
}

func TestChatV2Project_SharedUserReadsButCannotWrite(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Shared")
	f.core.SetProjectSharingService(&mockProjectSharingService{hasAccess: true, sharedIDs: []string{project.ID}})

	if rec := f.json(http.MethodGet, "/projects/"+project.ID, v2Bob, ""); rec.Code != http.StatusOK {
		t.Errorf("shared read = %d, want 200", rec.Code)
	}
	if rec := f.json(http.MethodGet, "/projects/"+project.ID+"/artifacts", v2Bob, ""); rec.Code != http.StatusOK {
		t.Errorf("shared artifact list = %d, want 200", rec.Code)
	}
	if rec := f.json(http.MethodPatch, "/projects/"+project.ID, v2Bob, `{"name":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("shared write = %d, want 404", rec.Code)
	}
}

func TestChatV2Project_NonUUIDIdIs400(t *testing.T) {
	f := newV2Projects(t)
	for _, path := range []string{"/projects/not-a-uuid", "/projects/not-a-uuid/artifacts", "/projects/not-a-uuid/export", "/operations/not-a-uuid"} {
		if rec := f.json(http.MethodGet, path, v2Alice, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s = %d %s, want 400", path, rec.Code, rec.Body)
		}
	}
}

func TestChatV2ProjectPin_SetsRatherThanToggles(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Pinned")
	for range 2 {
		pinned := decodeData[chatv2.Project](t, f.json(http.MethodPut, "/projects/"+project.ID+"/pin", v2Alice, `{"isPinned":true}`))
		if !pinned.IsPinned {
			t.Fatalf("a repeated pin left isPinned false")
		}
	}
	if unpinned := decodeData[chatv2.Project](t, f.json(http.MethodPut, "/projects/"+project.ID+"/pin", v2Alice, `{"isPinned":false}`)); unpinned.IsPinned {
		t.Errorf("unpin left isPinned true")
	}
	if rec := f.json(http.MethodPut, "/projects/"+project.ID+"/pin", v2Alice, `{}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("pin with no isPinned = %d, want 422", rec.Code)
	}
}

func TestChatV2ProjectArtifact_UploadIsAnOperationThatSucceedsAndTheFileIsListed(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Files")

	rec := f.upload(v2Alice, project.ID, "guide.md", "# guide")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d %s, want 202", rec.Code, rec.Body)
	}
	op := decodeData[apicontract.Operation](t, rec)
	if op.ResourceID == nil || *op.ResourceID != project.ID || op.OperationType != chatv2.OperationIndexProject {
		t.Errorf("operation = %+v, want index_project on the project", op)
	}
	if got := rec.Header().Get("Location"); got != chatv2.Prefix+"/operations/"+op.ID {
		t.Errorf("Location = %q, want the operation's path", got)
	}
	done := f.operationReaches(v2Alice, op.ID, apicontract.OperationSucceeded)
	if done.CompletedTime == 0 {
		t.Errorf("a succeeded operation has no completedTime")
	}

	list := f.json(http.MethodGet, "/projects/"+project.ID+"/artifacts", v2Alice, "")
	files := decodeData[[]chatv2.ChatArtifact](t, list)
	found := false
	for _, file := range files {
		found = found || (file.ID == "guide.md" && file.ProjectID != nil && *file.ProjectID == project.ID)
	}
	if !found {
		t.Errorf("artifact list %s lacks guide.md in the project", list.Body)
	}
}

func TestChatV2ProjectArtifact_ImageOnlyUploadSucceedsAtOnce(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Images")
	contentType, body := multipartBody(t, "logo.png", "\x89PNG\r\n", nil)
	rec := f.send(http.MethodPost, "/projects/"+project.ID+"/artifacts", v2Alice, contentType, body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload = %d %s, want 202", rec.Code, rec.Body)
	}
	if op := decodeData[apicontract.Operation](t, rec); op.Status != apicontract.OperationSucceeded {
		t.Errorf("a file that needs no index returned status %q, want succeeded", op.Status)
	}
}

func TestChatV2Operation_AnotherUserGets404(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Files")
	op := decodeData[apicontract.Operation](t, f.upload(v2Alice, project.ID, "guide.md", "# guide"))
	if rec := f.json(http.MethodGet, "/operations/"+op.ID, v2Bob, ""); rec.Code != http.StatusNotFound {
		t.Errorf("another user's operation = %d, want 404", rec.Code)
	}
	if rec := f.json(http.MethodGet, "/operations/"+idgen.New(), v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown operation = %d, want 404", rec.Code)
	}
}

const acceptedIndexEvent = `{"type":"task_accepted","createdBy":"alice@example.com","resourceId":"p","operationType":"index_project"}`

func TestChatV2OperationReader_ReportsAFailedRebuildWithItsId(t *testing.T) {
	events := eventlog.NewMemoryEventLog()
	reader := operationReader{eventLog: events}
	id := idgen.New()
	ctx := context.Background()
	accepted := acceptedIndexEvent
	for _, payload := range []string{accepted, `{"type":"indexing_failed","error":"boom"}`, `{"type":"task_completed"}`} {
		if _, err := events.Append(ctx, id, "project-p", "alice@example.com", indexEventType, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	op, err := reader.read(ctx, "alice@example.com", apicontract.IDRequest{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != apicontract.OperationFailed || op.Error == nil || op.Error.ErrorID != id || op.CompletedTime == 0 {
		t.Errorf("operation = %+v, want failed with errorId %s and a completedTime", op, id)
	}
	if strings.Contains(op.Error.Message, "boom") {
		t.Errorf("the failure message carries the internal error text: %q", op.Error.Message)
	}
}

func TestChatV2OperationReader_ReportsAnUnfinishedRebuildAsFailedOnlyOnceItIsStale(t *testing.T) {
	events := eventlog.NewMemoryEventLog()
	id := idgen.New()
	accepted := acceptedIndexEvent
	if _, err := events.Append(t.Context(), id, "project-p", "alice@example.com", indexEventType, []byte(accepted)); err != nil {
		t.Fatalf("Append(accepted event) = %v", err)
	}
	for _, tc := range []struct {
		name       string
		age        time.Duration
		wantStatus string
	}{
		{"just inside the window", inProgressOperationFailsWithoutTerminalEventAfter - time.Minute, apicontract.OperationInProgress},
		{"past the window", inProgressOperationFailsWithoutTerminalEventAfter + time.Minute, apicontract.OperationFailed},
	} {
		age := tc.age
		reader := operationReader{eventLog: events, now: func() time.Time { return time.Now().Add(age) }}
		op, err := reader.read(t.Context(), "alice@example.com", apicontract.IDRequest{ID: id})
		if err != nil {
			t.Fatalf("%s: read(%s) = %v", tc.name, id, err)
		}
		if op.Status != tc.wantStatus {
			t.Errorf("%s: status = %q, want %q", tc.name, op.Status, tc.wantStatus)
		}
		if tc.wantStatus == apicontract.OperationFailed && (op.Error == nil || op.Error.ErrorID != id) {
			t.Errorf("%s: error = %+v, want one carrying errorId %s", tc.name, op.Error, id)
		}
	}
}

func TestChatV2ProjectArtifact_UpdateDescriptionAndDelete(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Files")
	f.upload(v2Alice, project.ID, "guide.md", "# guide")

	rec := f.json(http.MethodPatch, "/projects/"+project.ID+"/artifacts/guide.md", v2Alice, `{"description":"the guide"}`)
	if file := decodeData[chatv2.ChatArtifact](t, rec); rec.Code != http.StatusOK || file.Description == nil || *file.Description != "the guide" {
		t.Fatalf("update = %d %s, want the new description", rec.Code, rec.Body)
	}
	if rec := f.json(http.MethodPatch, "/projects/"+project.ID+"/artifacts/missing.md", v2Alice, `{"description":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("update of a missing file = %d, want 404", rec.Code)
	}
	if rec := f.json(http.MethodDelete, "/projects/"+project.ID+"/artifacts/guide.md", v2Alice, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := f.json(http.MethodDelete, "/projects/"+project.ID+"/artifacts/guide.md", v2Alice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete of a missing file = %d, want 404", rec.Code)
	}
}

func TestChatV2ProjectExportImport_RoundTripsWithInstantsAndAcceptsALegacyArchive(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Portable")
	f.upload(v2Alice, project.ID, "guide.md", "# guide")

	export := f.json(http.MethodGet, "/projects/"+project.ID+"/export", v2Alice, "")
	if export.Code != http.StatusOK || export.Header().Get("Content-Type") != zipContentType {
		t.Fatalf("export = %d %q, want a ZIP", export.Code, export.Header().Get("Content-Type"))
	}
	if got := export.Header().Get("Content-Disposition"); !strings.Contains(got, "project_Portable.zip") {
		t.Errorf("Content-Disposition = %q, want the project's file name", got)
	}
	manifest := readManifest(t, export.Body.Bytes())
	if manifest.Version != chatv2.ExportVersion || manifest.ExportedAt == 0 {
		t.Errorf("manifest version %q exportedAt %d, want 2.0 with an ISO time that parses as an instant", manifest.Version, manifest.ExportedAt)
	}

	contentType, body := multipartBody(t, "export.zip", export.Body.String(), map[string]string{"customName": "Imported"})
	imp := f.send(http.MethodPost, "/projects/import", v2Bob, contentType, body)
	if imp.Code != http.StatusAccepted {
		t.Fatalf("import = %d %s, want 202", imp.Code, imp.Body)
	}
	op := decodeData[apicontract.Operation](t, imp)
	f.operationReaches(v2Bob, op.ID, apicontract.OperationSucceeded)
	imported := decodeData[chatv2.Project](t, f.json(http.MethodGet, "/projects/"+*op.ResourceID, v2Bob, ""))
	if imported.Name != "Imported" || imported.ArtifactCount == nil || *imported.ArtifactCount != 1 || imported.CreatedBy != v2Bob {
		t.Errorf("imported project = %+v, want Imported owned by bob with 1 file", imported)
	}

	legacy := legacyArchive(t)
	contentType, body = multipartBody(t, "old.zip", legacy, nil)
	if rec := f.send(http.MethodPost, "/projects/import", v2Alice, contentType, body); rec.Code != http.StatusAccepted {
		t.Errorf("legacy 1.0 archive = %d %s, want 202", rec.Code, rec.Body)
	}
	contentType, body = multipartBody(t, "bad.zip", "not a zip", nil)
	if rec := f.send(http.MethodPost, "/projects/import", v2Alice, contentType, body); rec.Code != http.StatusBadRequest {
		t.Errorf("bad archive = %d, want 400", rec.Code)
	}
}

type exportManifest struct {
	Version    string              `json:"version"`
	ExportedAt apicontract.Instant `json:"exportedAt"`
}

func readManifest(t *testing.T, archive []byte) exportManifest {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range zr.File {
		if file.Name != "project.json" {
			continue
		}
		rc, _ := file.Open()
		var m exportManifest
		err := json.NewDecoder(rc).Decode(&m)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	t.Fatal("no project.json in the export")
	return exportManifest{}
}

func legacyArchive(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("project.json")
	_, _ = w.Write([]byte(`{"version":"1.0","exportedAt":1700000000000,"project":{"name":"Old","metadata":{"originalCreatedAt":1700000000000}},"artifacts":[]}`))
	_ = zw.Close()
	return buf.String()
}

func TestChatV2ProjectImport_V1AnswersAnArchiveErrorBeforeAnOptionsError(t *testing.T) {
	f := newV2Projects(t)
	contentType, body := multipartBody(t, "bad.zip", "not a zip", map[string]string{"options": "{not json"})
	req := withIdentity(httptest.NewRequest(http.MethodPost, "/api/v1/projects/import", body), v2Alice)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	f.handler.handleImport(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid ZIP file") {
		t.Errorf("v1 import = %d %s, want the archive error first", rec.Code, rec.Body)
	}
}

func TestChatV2ProjectImport_ABadCustomNameIsReportedUnderCustomName(t *testing.T) {
	f := newV2Projects(t)
	contentType, body := multipartBody(t, "old.zip", legacyArchive(t), map[string]string{"customName": strings.Repeat("n", 300)})
	rec := f.send(http.MethodPost, "/projects/import", v2Alice, contentType, body)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"customName"`) {
		t.Errorf("import = %d %s, want 422 naming customName", rec.Code, rec.Body)
	}
}

func TestChatV2ProjectArtifact_ReservedNamesAreNotFoundOnUpdateAndDelete(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Files")
	for _, name := range []string{artifact.BM25IndexFilename, "x.metadata.json"} {
		if rec := f.json(http.MethodDelete, "/projects/"+project.ID+"/artifacts/"+name, v2Alice, ""); rec.Code != http.StatusNotFound {
			t.Errorf("delete of %q = %d, want 404", name, rec.Code)
		}
		if rec := f.upload(v2Alice, project.ID, name, "x"); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("upload of %q = %d, want 422", name, rec.Code)
		}
	}
}

func TestChatV2ProjectCreate_CarriesAnArtifactCount(t *testing.T) {
	f := newV2Projects(t)
	if project := f.create(v2Alice, "Counted"); project.ArtifactCount == nil || *project.ArtifactCount != 0 {
		t.Errorf("created project artifactCount = %v, want 0", project.ArtifactCount)
	}
}

func TestChatV2ProjectImport_AReadableArchiveOfAnUnsupportedVersionAnswers422AndV1Keeps400(t *testing.T) {
	f := newV2Projects(t)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("project.json")
	if err != nil {
		t.Fatalf("Create(project.json) = %v", err)
	}
	if _, err := w.Write([]byte(`{"version":"9.9","exportedAt":1700000000000,"project":{"name":"Future"},"artifacts":[]}`)); err != nil {
		t.Fatalf("Write(project.json) = %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("Close(zip) = %v", err)
	}

	contentType, body := multipartBody(t, "future.zip", buf.String(), nil)
	if rec := f.send(http.MethodPost, "/projects/import", v2Alice, contentType, body); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("v2 import of version 9.9 = %d %s, want 422", rec.Code, rec.Body)
	}

	contentType, body = multipartBody(t, "future.zip", buf.String(), nil)
	req := withIdentity(httptest.NewRequest(http.MethodPost, "/api/v1/projects/import", body), v2Alice)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	f.handler.handleImport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("v1 import of version 9.9 = %d %s, want 400", rec.Code, rec.Body)
	}
}

type failingAppendLog struct{ eventlog.TaskEventLog }

func (failingAppendLog) Append(context.Context, string, string, string, string, []byte) (int64, error) {
	return 0, errors.New("event log down")
}

func TestChatV2ProjectImport_AnUnrecordedOperationLeavesNoProjectToDuplicateOnRetry(t *testing.T) {
	f := newV2Projects(t)
	f.handler.indexer.eventLog = failingAppendLog{f.handler.indexer.eventLog}

	contentType, body := multipartBody(t, "old.zip", legacyArchive(t), nil)
	rec := f.send(http.MethodPost, "/projects/import", v2Alice, contentType, body)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("import = %d %s, want 503", rec.Code, rec.Body)
	}
	list := f.json(http.MethodGet, "/projects", v2Alice, "")
	if list.Code != http.StatusOK {
		t.Fatalf("list = %d %s", list.Code, list.Body)
	}
	var got struct {
		Data []chatv2.Project `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 0 {
		t.Errorf("projects after a failed import = %+v, want none, so a retry cannot duplicate", got.Data)
	}
}

func TestProjectArtifactAdd_V1RejectsAReservedFileName(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Indexed")
	pah := &projectArtifactHandler{core: f.core, projectRepo: f.repo, artSvc: f.svc, logger: f.handler.logger, indexer: f.handler.indexer}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/projects/{id}/artifacts", pah.handleAdd)

	contentType, body := multipartBody(t, artifact.BM25IndexFilename, "not an index", nil)
	req := withIdentity(httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+project.ID+"/artifacts", body), v2Alice)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("upload of the index file name = %d %s, want 400", rec.Code, rec.Body)
	}
}

func TestProjectOwnerChecks_DoNotFoldNonASCIIRunes(t *testing.T) {
	f := newV2Projects(t)
	project := f.create("smith@example.com", "Mine")
	lookalikeFoldedByEqualFold := "\u017Fmith@example.com"

	if _, fail := f.handler.viewableProject(context.Background(), project.ID, lookalikeFoldedByEqualFold); fail == nil {
		t.Error("viewableProject let a lookalike id read the project")
	}
	if _, fail := f.handler.ownedProject(context.Background(), project.ID, lookalikeFoldedByEqualFold, "delete"); fail == nil {
		t.Error("ownedProject let a lookalike id change the project")
	}
}

func TestChatV2ProjectExport_V1ImportAcceptsAV2Archive(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Portable")
	f.upload(v2Alice, project.ID, "guide.md", "# guide")
	export := f.json(http.MethodGet, "/projects/"+project.ID+"/export", v2Alice, "")
	if manifest := readManifest(t, export.Body.Bytes()); manifest.Version != chatv2.ExportVersion {
		t.Fatalf("export version = %q, want %q", manifest.Version, chatv2.ExportVersion)
	}

	contentType, body := multipartBody(t, "export.zip", export.Body.String(), nil)
	req := withIdentity(httptest.NewRequest(http.MethodPost, "/api/v1/projects/import", body), v2Bob)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	f.handler.handleImport(rec, req)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusAccepted {
		t.Errorf("v1 import of a v2 archive = %d %s, want 201 or 202", rec.Code, rec.Body)
	}
}

func TestChatV2ProjectImport_AnOversizedArchiveAnswersTheCallersLimitStatus(t *testing.T) {
	f := newV2Projects(t)
	archive := make([]byte, maxZipUploadBytes+1)
	for _, tc := range []struct {
		name              string
		limitStatus, want int
	}{
		{"v2", http.StatusUnprocessableEntity, http.StatusUnprocessableEntity},
		{"v1", 0, http.StatusBadRequest},
	} {
		_, fail := f.handler.importProject(t.Context(), projectImportRequest{Archive: archive, UserID: v2Alice, LimitStatus: tc.limitStatus})
		if fail == nil || fail.status != tc.want {
			t.Errorf("%s oversized archive = %+v, want status %d", tc.name, fail, tc.want)
		}
	}
}

func TestChatV2ProjectArtifact_UploadIsRefusedBeforeStoringWhenTheOperationCannotBeRecorded(t *testing.T) {
	f := newV2Projects(t)
	project := f.create(v2Alice, "Files")
	f.handler.indexer.eventLog = failingAppendLog{f.handler.indexer.eventLog}

	rec := f.upload(v2Alice, project.ID, "guide.md", "# guide")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("upload = %d %s, want 503", rec.Code, rec.Body)
	}
	infos, err := listScopeArtifactInfos(t.Context(), f.svc, v2Alice, projectSessionPrefix+project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 0 {
		t.Errorf("files after a refused upload = %+v, want none, so a retry cannot store a second version", infos)
	}
}

func TestChatV2OperationReader_ASucceededRebuildThatCouldNotConvertAFileSaysSo(t *testing.T) {
	events := eventlog.NewMemoryEventLog()
	reader := operationReader{eventLog: events}
	id := idgen.New()
	ctx := context.Background()
	for _, payload := range []string{acceptedIndexEvent, `{"type":"conversion_failed","file":"scan.pdf","error":"boom"}`, `{"type":"task_completed"}`} {
		if _, err := events.Append(ctx, id, "project-p", "alice@example.com", indexEventType, []byte(payload)); err != nil {
			t.Fatal(err)
		}
	}
	op, err := reader.read(ctx, "alice@example.com", apicontract.IDRequest{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != apicontract.OperationSucceeded || op.Error == nil || op.Error.Message != operationUnconvertedMessage {
		t.Errorf("operation = %+v, want succeeded with the unconverted-files message", op)
	}
	if strings.Contains(op.Error.Message, "scan.pdf") || strings.Contains(op.Error.Message, "boom") {
		t.Errorf("the message carries a file name or internal error text: %q", op.Error.Message)
	}
}
