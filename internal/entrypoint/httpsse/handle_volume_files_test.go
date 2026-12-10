// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

const (
	v1VolumeFiles     = "/api/v1/volumes/"
	v2VolumeFiles     = "/api/v2/chat/volumes/"
	volumeFilesOwner  = "Alice"
	volumeFilesCaller = "alice"
	volumeReportPath  = "reports/summary.txt"
)

func savedVolumeRef(t *testing.T, env *volumeRoutesEnv) objectvol.Volume {
	t.Helper()
	id := env.seed(t, volumeFilesOwner)
	v, err := env.handler.volSvc.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get(%q): %v", id, err)
	}
	return objectvol.Volume{ID: v.ID, Owner: v.UserID, Generation: v.Generation}
}

func saveVolumeFiles(t *testing.T, objects *objectvol.Store, vol objectvol.Volume, root string, base objectvol.Manifest) {
	t.Helper()
	if _, err := objects.Save(t.Context(), vol, root, base, objectvol.SaveOptions{}); err != nil {
		t.Fatalf("Save(%q): %v", vol.ID, err)
	}
}

func TestVolumeFilesListPagesFromTheLatestSave(t *testing.T) {
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "reports"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "removed.txt", volumeReportPath} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saveVolumeFiles(t, objects, vol, root, objectvol.Manifest{})

	restored := t.TempDir()
	base, err := objects.Restore(t.Context(), vol, restored, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore(%q): %v", vol.ID, err)
	}
	if err := os.Remove(filepath.Join(restored, "removed.txt")); err != nil {
		t.Fatal(err)
	}
	saveVolumeFiles(t, objects, vol, restored, base)

	empty := env.seed(t, volumeFilesOwner)
	const pageTwo = "/files?pageNumber=2&pageSize=1"
	const secondPage = `{"pageNumber":2,"pageSize":1,"totalPages":2,"count":2,"nextPage":null}`
	const emptyPage = `{"pageNumber":1,"pageSize":20,"totalPages":0,"count":0,"nextPage":null}`
	tests := []struct {
		name, path, data, page string
	}{
		{"v1 lists the saved nested file", v1VolumeFiles + vol.ID + pageTwo, `[{"path":"reports/summary.txt","sizeBytes":19}]`, secondPage},
		{"v2 lists the saved nested file", v2VolumeFiles + vol.ID + pageTwo, `[{"path":"reports/summary.txt","sizeBytes":19}]`, secondPage},
		{"v2 returns an empty array before the first save", v2VolumeFiles + empty + "/files", "[]", emptyPage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, tc.path, "", rbac.ScopeVolumeRead)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200. Body: %s", tc.path, rec.Code, rec.Body)
			}
			want := `{"data":` + tc.data + `,"meta":{"pagination":` + tc.page + `}}`
			var wantJSON, gotJSON map[string]any
			if err := json.Unmarshal([]byte(want), &wantJSON); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &gotJSON); err != nil {
				t.Fatal(err)
			}
			items, _ := gotJSON["data"].([]any)
			for _, item := range items {
				fields, _ := item.(map[string]any)
				for _, key := range []string{"updatedAt", "updatedTime"} {
					if saved, ok := fields[key]; ok {
						if _, isTime := saved.(string); !isTime {
							t.Errorf("GET %s %s = %v, want the save time", tc.path, key, saved)
						}
						delete(fields, key)
					}
				}
			}
			if diff := cmp.Diff(wantJSON, gotJSON); diff != "" {
				t.Errorf("GET %s response (-want +got):\n%s", tc.path, diff)
			}
		})
	}
}

func TestVolumeReportsBrowsableExactlyWhenItsFilesCanBeListed(t *testing.T) {
	t.Parallel()
	listStatus := map[bool]int{true: http.StatusOK, false: http.StatusConflict}
	tests := []struct {
		name         string
		objectBacked bool
		linked       bool
		want         bool
	}{
		{name: "managed volume kept in the object store", objectBacked: true, want: true},
		{name: "linked volume", objectBacked: true, linked: true, want: false},
		{name: "managed volume on a filesystem deployment", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var objects *objectvol.Store
			if tc.objectBacked {
				objects = objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
			}
			env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
			id := env.seed(t, volumeFilesOwner)
			if tc.linked {
				var err error
				id, err = env.handler.volSvc.Create(t.Context(), volume.CreateOptions{
					Name: "linked", UserID: volumeFilesOwner, CreatorType: volume.CallerHuman, ExternalPath: t.TempDir(),
				})
				if err != nil {
					t.Fatalf("Create linked volume: %v", err)
				}
			}
			var v1 struct {
				Browsable bool `json:"browsable"`
			}
			var v2 struct {
				Data struct {
					Browsable bool `json:"browsable"`
				} `json:"data"`
			}
			for _, get := range []struct {
				path string
				into any
			}{{v1VolumeFiles + id, &v1}, {v2VolumeFiles + id, &v2}} {
				rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, get.path, "", rbac.ScopeVolumeRead)
				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s = %d, want 200. Body: %s", get.path, rec.Code, rec.Body)
				}
				if err := json.Unmarshal(rec.Body.Bytes(), get.into); err != nil {
					t.Fatalf("decode GET %s: %v", get.path, err)
				}
			}
			if v1.Browsable != tc.want || v2.Data.Browsable != tc.want {
				t.Errorf("browsable on v1 = %t and on v2 = %t, want %t", v1.Browsable, v2.Data.Browsable, tc.want)
			}
			for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
				rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, prefix+id+"/files", "", rbac.ScopeVolumeRead)
				if rec.Code != listStatus[tc.want] {
					t.Errorf("GET %s/files = %d, want %d. Body: %s", prefix+id, rec.Code, listStatus[tc.want], rec.Body)
				}
			}
		})
	}
}

func TestVolumeFileRoutesRefuseUnauthorizedAndInvalidReads(t *testing.T) {
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	linked, err := env.handler.volSvc.Create(t.Context(), volume.CreateOptions{
		Name: "linked", UserID: volumeFilesOwner, CreatorType: volume.CallerHuman, ExternalPath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Create linked volume: %v", err)
	}
	const (
		list      = "/files"
		download  = list + "/download?path=reports%2Fsummary.txt"
		traversal = list + "/download?path=%2E%2E%2Fsummary.txt"
	)
	for _, version := range []struct {
		prefix      string
		invalidPath int
	}{{v1VolumeFiles, http.StatusBadRequest}, {v2VolumeFiles, http.StatusUnprocessableEntity}} {
		prefix := version.prefix
		tests := []struct {
			name, path, caller, scope string
			want                      int
		}{
			{"list requires read scope", vol.ID + list, volumeFilesCaller, rbac.ScopeVolumeDelete, 403},
			{"download requires read scope", vol.ID + download, volumeFilesCaller, rbac.ScopeVolumeDelete, 403},
			{"foreign list", vol.ID + list, "bob", rbac.ScopeVolumeRead, 404},
			{"foreign download before path validation", vol.ID + traversal, "bob", rbac.ScopeVolumeRead, 404},
			{"traversal", vol.ID + traversal, volumeFilesCaller, rbac.ScopeVolumeRead, version.invalidPath},
			{"missing path", vol.ID + list + "/download", volumeFilesCaller, rbac.ScopeVolumeRead, version.invalidPath},
			{"file absent from manifest", vol.ID + download, volumeFilesCaller, rbac.ScopeVolumeRead, 404},
			{"linked list", linked + list, volumeFilesCaller, rbac.ScopeVolumeRead, 409},
			{"linked download", linked + download, volumeFilesCaller, rbac.ScopeVolumeRead, 409},
		}
		for _, tc := range tests {
			t.Run(prefix+tc.name, func(t *testing.T) {
				t.Parallel()
				rec := env.serveAs(t, tc.caller, http.MethodGet, prefix+tc.path, "", tc.scope)
				if rec.Code != tc.want {
					t.Errorf("GET %s as %s = %d, want %d. Body: %s", prefix+tc.path, tc.caller, rec.Code, tc.want, rec.Body)
				}
			})
		}
	}
}

func TestVolumeFilesListShowsTheRecordedSaveTimeOrNullForAnOlderManifest(t *testing.T) {
	bucket := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	objects := objectvol.New(bucket)
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(a.txt): %v", err)
	}
	saveVolumeFiles(t, objects, vol, root, objectvol.Manifest{})
	keys, err := bucket.List(t.Context(), objectvol.KeyRoot)
	if err != nil {
		t.Fatalf("List(%q): %v", objectvol.KeyRoot, err)
	}
	const recorded = `{"format":1,"number":1,"total_bytes":3,"files":{"new.txt":{"sha256":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","size":1,"modified_at":"2026-01-02T03:04:05.678Z"},"old.txt":{"sha256":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","size":2}}}`
	for _, key := range keys {
		if strings.HasSuffix(key, "/0000000001.json") {
			if err := bucket.Put(t.Context(), key, strings.NewReader(recorded)); err != nil {
				t.Fatalf("Put(%q): %v", key, err)
			}
		}
	}

	tests := []struct {
		prefix, want string
	}{
		{v1VolumeFiles, `[{"path":"new.txt","sizeBytes":1,"updatedAt":"2026-01-02T03:04:05.678000+00:00"},{"path":"old.txt","sizeBytes":2,"updatedAt":null}]`},
		{v2VolumeFiles, `[{"path":"new.txt","sizeBytes":1,"updatedTime":"2026-01-02T03:04:05.678Z"},{"path":"old.txt","sizeBytes":2,"updatedTime":null}]`},
	}
	for _, tc := range tests {
		t.Run(tc.prefix, func(t *testing.T) {
			t.Parallel()
			target := tc.prefix + vol.ID + "/files"
			rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, target, "", rbac.ScopeVolumeRead)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200. Body: %s", target, rec.Code, rec.Body)
			}
			var body struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode GET %s: %v", target, err)
			}
			var want, got any
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatalf("decode want %s: %v", tc.want, err)
			}
			if err := json.Unmarshal(body.Data, &got); err != nil {
				t.Fatalf("decode GET %s data: %v", target, err)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("GET %s data (-want +got):\n%s", target, diff)
			}
		})
	}
}

type volumeDownloadWriter struct {
	*httptest.ResponseRecorder
	bytes, largestWrite int
	hash                hash.Hash
}

func (w *volumeDownloadWriter) Write(p []byte) (int, error) {
	w.bytes += len(p)
	w.largestWrite = max(w.largestWrite, len(p))
	return w.hash.Write(p)
}

func TestVolumeDownloadStreamsFiftyMiBAsAnAttachment(t *testing.T) {
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	root := t.TempDir()
	const filename = "Quarterly report.pdf"
	const size = 50 << 20
	p := filepath.Join(root, filename)
	if err := os.WriteFile(p, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(p, size); err != nil {
		t.Fatal(err)
	}
	saveVolumeFiles(t, objects, vol, root, objectvol.Manifest{})

	file, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	expected := sha256.New()
	_, hashErr := io.Copy(expected, file)
	closeErr := file.Close()
	if hashErr != nil || closeErr != nil {
		t.Fatalf("hash saved file: %v, close: %v", hashErr, closeErr)
	}

	for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()
			target := prefix + vol.ID + "/files/download?path=Quarterly%20report.pdf"
			req := httptest.NewRequest(http.MethodGet, target, nil)
			subject := auth.NewTestSubject(auth.SubjectFields{UserID: volumeFilesCaller, Authenticated: true, Scopes: []string{rbac.ScopeVolumeRead}})
			req = req.WithContext(auth.ContextWithSubject(req.Context(), subject))
			w := &volumeDownloadWriter{ResponseRecorder: httptest.NewRecorder(), hash: sha256.New()}
			env.mux.ServeHTTP(w, req)

			if w.Code != http.StatusOK || w.bytes != size || w.largestWrite > 64<<10 {
				t.Errorf("GET %s returned status %d and %d bytes (largest write %d), want 200 and %d bytes in writes of at most 64 KiB", target, w.Code, w.bytes, w.largestWrite, size)
			}
			if diff := cmp.Diff(expected.Sum(nil), w.hash.Sum(nil)); diff != "" {
				t.Errorf("GET %s SHA-256 (-want +got):\n%s", target, diff)
			}
			for key, want := range map[string]string{
				"Content-Disposition":    "attachment; filename*=UTF-8''Quarterly%20report.pdf",
				"Content-Type":           "application/octet-stream",
				"X-Content-Type-Options": "nosniff",
			} {
				if got := w.Header().Get(key); got != want {
					t.Errorf("GET %s %s = %q, want %q", target, key, got, want)
				}
			}
		})
	}
}

func TestVolumeDownloadTreatsAMissingRecordedBlobAsCorruption(t *testing.T) {
	stored := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	objects := objectvol.New(stored)
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	root := t.TempDir()
	const content = "sales report"
	const filename = "report.txt"
	if err := os.WriteFile(filepath.Join(root, filename), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	saveVolumeFiles(t, objects, vol, root, objectvol.Manifest{})
	keys, err := stored.List(t.Context(), objectvol.KeyRoot)
	if err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("/%x", sha256.Sum256([]byte(content)))
	for _, key := range keys {
		if strings.HasSuffix(key, suffix) {
			if err := stored.Delete(t.Context(), key); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()
			target := prefix + vol.ID + "/files/download?path=" + filename
			rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, target, "", rbac.ScopeVolumeRead)
			if rec.Code != http.StatusInternalServerError {
				t.Errorf("GET %s = %d, want 500. Body: %s", target, rec.Code, rec.Body)
			}
		})
	}
}

func TestVolumeFileRoutesReportAnUnsupportedManifestAndEnforceTheConfiguredCap(t *testing.T) {
	bucket := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	objects := objectvol.New(bucket)
	const content = "sales report"
	const filename = "report.txt"
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{MaxBytes: int64(len(content) - 1)})
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, filename), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	newer := savedVolumeRef(t, env)
	saveVolumeFiles(t, objects, newer, root, objectvol.Manifest{})
	keys, err := bucket.List(t.Context(), objectvol.KeyRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if strings.HasSuffix(key, "/0000000001.json") {
			const newerManifest = `{"format":2,"number":1,"files":{}}`
			if err := bucket.Put(t.Context(), key, strings.NewReader(newerManifest)); err != nil {
				t.Fatal(err)
			}
		}
	}

	large := savedVolumeRef(t, env)
	saveVolumeFiles(t, objects, large, root, objectvol.Manifest{})

	const (
		download     = "/files/download?path=" + filename
		newerMessage = "The volume was saved by a newer version of Agent Mesh. Try again after the upgrade finishes."
		limitMessage = "The saved file exceeds the configured volume size limit."
	)
	tests := []struct {
		name, path, message string
		status              int
	}{
		{"list newer manifest", newer.ID + "/files", newerMessage, 503},
		{"download from newer manifest", newer.ID + download, newerMessage, 503},
		{"download over cap", large.ID + download, limitMessage, 413},
	}
	for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
		for _, tc := range tests {
			t.Run(prefix+tc.name, func(t *testing.T) {
				t.Parallel()
				target := prefix + tc.path
				rec := env.serveAs(t, volumeFilesCaller, http.MethodGet, target, "", rbac.ScopeVolumeRead)
				if rec.Code != tc.status {
					t.Fatalf("GET %s = %d, want %d. Body: %s", target, rec.Code, tc.status, rec.Body)
				}
				var body struct {
					Message string `json:"message"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode GET %s: %v", target, err)
				}
				if body.Message != tc.message {
					t.Errorf("GET %s message = %q, want %q", target, body.Message, tc.message)
				}
			})
		}
	}
}

func TestVolumeDownloadAbortsTheHTTPStreamForASameSizeTamperedBlob(t *testing.T) {
	bucket := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	objects := objectvol.New(bucket)
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	root := t.TempDir()
	const filename = "report.txt"
	const size = 16 << 10
	saved := strings.Repeat("a", size)
	if err := os.WriteFile(filepath.Join(root, filename), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	saveVolumeFiles(t, objects, vol, root, objectvol.Manifest{})
	keys, err := bucket.List(t.Context(), objectvol.KeyRoot)
	if err != nil {
		t.Fatal(err)
	}
	suffix := fmt.Sprintf("/%x", sha256.Sum256([]byte(saved)))
	for _, key := range keys {
		if strings.HasSuffix(key, suffix) {
			if err := bucket.Put(t.Context(), key, strings.NewReader(strings.Repeat("b", size))); err != nil {
				t.Fatal(err)
			}
		}
	}

	subject := auth.NewTestSubject(auth.SubjectFields{
		UserID: volumeFilesCaller, Authenticated: true, Scopes: []string{rbac.ScopeVolumeRead},
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mux.ServeHTTP(w, r.WithContext(auth.ContextWithSubject(r.Context(), subject)))
	}))
	t.Cleanup(server.Close)
	for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()
			target := prefix + vol.ID + "/files/download?path=" + filename
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+target, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", target, err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("GET %s initial status = %d, want 200", target, resp.StatusCode)
			}
			if _, err := io.Copy(io.Discard, resp.Body); !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Errorf("GET %s reading the stream = %v, want unexpected EOF", target, err)
			}
		})
	}
}

func TestVolumeDownloadRefusesHEADInBothAPIVersions(t *testing.T) {
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{})
	vol := savedVolumeRef(t, env)
	for _, prefix := range []string{v1VolumeFiles, v2VolumeFiles} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()
			target := prefix + vol.ID + "/files/download?path=report.txt"
			rec := env.serveAs(t, volumeFilesCaller, http.MethodHead, target, "", rbac.ScopeVolumeRead)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
				t.Errorf("HEAD %s = %d with Allow %q, want 405 with Allow GET", target, rec.Code, rec.Header().Get("Allow"))
			}
		})
	}
}
