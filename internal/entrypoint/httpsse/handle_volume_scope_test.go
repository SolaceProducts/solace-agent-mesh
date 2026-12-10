// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	coreauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

type recordingVolumeAudit struct {
	coreauth.NoopAuditLogger

	mu     sync.Mutex
	events []coreauth.VolumeChangeEvent
}

func (r *recordingVolumeAudit) LogVolumeChange(_ context.Context, event coreauth.VolumeChangeEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recordingVolumeAudit) recorded() []coreauth.VolumeChangeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]coreauth.VolumeChangeEvent(nil), r.events...)
}

var allVolumeScopes = []string{rbac.ScopeVolumeRead, rbac.ScopeVolumeCreate, rbac.ScopeVolumeDelete}

type volumeRoutesEnv struct {
	handler *volumeHandler
	audit   *recordingVolumeAudit
	mux     *http.ServeMux
}

func newVolumeRoutesEnv(t *testing.T) *volumeRoutesEnv {
	t.Helper()
	return newVolumeRoutesEnvWithObjects(t, nil, objectvol.Limits{})
}

func newVolumeRoutesEnvWithObjects(t *testing.T, objects *objectvol.Store, limits objectvol.Limits) *volumeRoutesEnv {
	t.Helper()
	adapter, core, _, _, _ := setupTestAdapterWithDB(t)
	return mountVolumeTestRoutesWithObjects(t, adapter, core, objects, limits)
}

func mountVolumeTestRoutes(t *testing.T, adapter *HTTPSSEAdapter, core *entrypoint.GatewayCore) *volumeRoutesEnv {
	t.Helper()
	return mountVolumeTestRoutesWithObjects(t, adapter, core, nil, objectvol.Limits{})
}

func mountVolumeTestRoutesWithObjects(t *testing.T, adapter *HTTPSSEAdapter, core *entrypoint.GatewayCore, objects *objectvol.Store, limits objectvol.Limits) *volumeRoutesEnv {
	t.Helper()
	store, err := volume.OpenFilesystemStore(t.Context(), volume.FilesystemConfig{Root: t.TempDir(), Objects: objects, ObjectLimits: limits})
	if err != nil {
		t.Fatalf("volume.OpenFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	core.Config().AllowHostPathVolumes = true
	env := &volumeRoutesEnv{audit: &recordingVolumeAudit{}, mux: http.NewServeMux()}
	env.handler = &volumeHandler{core: core, volSvc: store, audit: env.audit, logger: adapter.logger}
	adapter.registerVolumeRoutes(env.mux, env.handler)
	return env
}

func (env *volumeRoutesEnv) seed(t *testing.T, owner string) string {
	t.Helper()
	id, err := env.handler.volSvc.Create(t.Context(), volume.CreateOptions{Name: "seeded", UserID: owner, CreatorType: volume.CallerHuman, CreatorName: owner})
	if err != nil {
		t.Fatalf("seed volume: %v", err)
	}
	return id
}

func (env *volumeRoutesEnv) serveAs(t *testing.T, userID, method, path, body string, scopes ...string) *httptest.ResponseRecorder {
	t.Helper()
	return serveVolumeRoute(env.mux, userID, method, path, body, scopes...)
}

func serveVolumeRoute(mux *http.ServeMux, userID, method, path, body string, scopes ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	subject := auth.NewTestSubject(auth.SubjectFields{UserID: userID, Authenticated: true, Scopes: scopes})
	req = req.WithContext(auth.ContextWithSubject(req.Context(), subject))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (env *volumeRoutesEnv) volumesOf(t *testing.T, owner string) int {
	t.Helper()
	vols, err := env.handler.volSvc.List(t.Context(), owner, volume.ListFilter{})
	if err != nil {
		t.Fatalf("list volumes: %v", err)
	}
	return len(vols)
}

func withoutScope(scope string) []string {
	var out []string
	for _, s := range allVolumeScopes {
		if s != scope {
			out = append(out, s)
		}
	}
	return out
}

func TestVolumeRoutesRequireTheirScope(t *testing.T) {
	routes := []struct {
		name, method, path, body string
		scope                    string
		okStatus                 int
		volumesAfterOK           int
	}{
		{name: "v1 create", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"new"}`, scope: rbac.ScopeVolumeCreate, okStatus: http.StatusCreated, volumesAfterOK: 2},
		{name: "v1 list", method: http.MethodGet, path: "/api/v1/volumes", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v1 get", method: http.MethodGet, path: "/api/v1/volumes/{own}", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v1 usage", method: http.MethodGet, path: "/api/v1/user/volumes/usage", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v1 delete", method: http.MethodDelete, path: "/api/v1/volumes/{own}", scope: rbac.ScopeVolumeDelete, okStatus: http.StatusNoContent, volumesAfterOK: 0},
		{name: "v2 create", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"new"}`, scope: rbac.ScopeVolumeCreate, okStatus: http.StatusCreated, volumesAfterOK: 2},
		{name: "v2 list", method: http.MethodGet, path: "/api/v2/chat/volumes", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v2 get", method: http.MethodGet, path: "/api/v2/chat/volumes/{own}", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v2 usage", method: http.MethodGet, path: "/api/v2/chat/volumes/usage", scope: rbac.ScopeVolumeRead, okStatus: http.StatusOK, volumesAfterOK: 1},
		{name: "v2 delete", method: http.MethodDelete, path: "/api/v2/chat/volumes/{own}", scope: rbac.ScopeVolumeDelete, okStatus: http.StatusNoContent, volumesAfterOK: 0},
	}
	for _, rt := range routes {
		for _, held := range []struct {
			name       string
			scopes     []string
			wantStatus int
			wantCount  int
		}{
			{name: "without its scope is refused", scopes: withoutScope(rt.scope), wantStatus: http.StatusForbidden, wantCount: 1},
			{name: "with only its scope is served", scopes: []string{rt.scope}, wantStatus: rt.okStatus, wantCount: rt.volumesAfterOK},
		} {
			t.Run(rt.name+" "+held.name, func(t *testing.T) {
				env := newVolumeRoutesEnv(t)
				own := env.seed(t, "alice")
				rec := env.serveAs(t, "alice", rt.method, strings.ReplaceAll(rt.path, "{own}", own), rt.body, held.scopes...)
				if rec.Code != held.wantStatus {
					t.Fatalf("status %d, want %d; body: %s", rec.Code, held.wantStatus, rec.Body.String())
				}
				if got := env.volumesOf(t, "alice"); got != held.wantCount {
					t.Errorf("alice's volumes after the request = %d, want %d", got, held.wantCount)
				}
			})
		}
	}
}

func TestVolumeOfAnotherUserIsNotFoundEvenWithEveryVolumeScope(t *testing.T) {
	tests := []struct {
		name, method, path string
	}{
		{name: "v1 get", method: http.MethodGet, path: "/api/v1/volumes/"},
		{name: "v1 delete", method: http.MethodDelete, path: "/api/v1/volumes/"},
		{name: "v2 get", method: http.MethodGet, path: "/api/v2/chat/volumes/"},
		{name: "v2 delete", method: http.MethodDelete, path: "/api/v2/chat/volumes/"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			bobs := env.seed(t, "bob")
			rec := env.serveAs(t, "alice", tc.method, tc.path+bobs, "", allVolumeScopes...)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status %d, want 404; body: %s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "seeded") {
				t.Errorf("the 404 leaked the volume's name: %s", rec.Body.String())
			}
			if got := env.volumesOf(t, "bob"); got != 1 {
				t.Errorf("bob's volumes = %d, want 1", got)
			}
			if events := env.audit.recorded(); len(events) != 0 {
				t.Errorf("audit events = %+v, want none", events)
			}
		})
	}
}

func TestVolumeChangesThroughTheAPIAreAudited(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		wantAction string
	}{
		{name: "v1 create", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"plain"}`, wantAction: coreauth.VolumeChangeCreate},
		{name: "v1 link", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"linked","linkedPath":"{dir}"}`, wantAction: coreauth.VolumeChangeLink},
		{name: "v1 seed", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"seeded","copyFromPath":"{dir}"}`, wantAction: coreauth.VolumeChangeSeed},
		{name: "v1 delete", method: http.MethodDelete, path: "/api/v1/volumes/{own}", body: "", wantAction: coreauth.VolumeChangeDelete},
		{name: "v2 create", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"plain"}`, wantAction: coreauth.VolumeChangeCreate},
		{name: "v2 link", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"linked","linkedPath":"{dir}"}`, wantAction: coreauth.VolumeChangeLink},
		{name: "v2 seed", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"seeded","copyFromPath":"{dir}"}`, wantAction: coreauth.VolumeChangeSeed},
		{name: "v2 delete", method: http.MethodDelete, path: "/api/v2/chat/volumes/{own}", body: "", wantAction: coreauth.VolumeChangeDelete},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			own := env.seed(t, "alice")
			hostDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(hostDir, "seed.txt"), []byte("seeded"), 0o600); err != nil {
				t.Fatalf("write the seed file into %s: %v", hostDir, err)
			}

			rec := env.serveAs(t, "alice", tc.method, strings.ReplaceAll(tc.path, "{own}", own), strings.ReplaceAll(tc.body, "{dir}", hostDir), allVolumeScopes...)
			if rec.Code >= 300 {
				t.Fatalf("status %d, want success; body: %s", rec.Code, rec.Body.String())
			}
			wantID := own
			if tc.method == http.MethodPost {
				var created struct {
					ID   string `json:"id"`
					Data struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
					t.Fatalf("decode created volume %s: %v", rec.Body.String(), err)
				}
				wantID = created.ID + created.Data.ID
			}
			want := []coreauth.VolumeChangeEvent{{
				Actor: "alice", VolumeID: wantID, Action: tc.wantAction,
				OwnerID: "alice", CreatorType: string(volume.CallerHuman), CreatorName: "alice",
			}}
			if diff := cmp.Diff(want, env.audit.recorded()); diff != "" {
				t.Errorf("audit events (-want +got):\n%s", diff)
			}
		})
	}
}

func TestChatV2VolumeRefusals(t *testing.T) {
	tests := []struct {
		name        string
		method      string
		path        string
		body        string
		hostPaths   bool
		objectStore bool
		lockOwn     bool
		wantStatus  int
		wantDetails map[string][]string
	}{
		{name: "unknown creatorType", method: http.MethodGet, path: "/api/v2/chat/volumes?creatorType=bogus", hostPaths: true, wantStatus: http.StatusUnprocessableEntity},
		{name: "empty name", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":""}`, hostPaths: true, wantStatus: http.StatusUnprocessableEntity},
		{name: "linkedPath and copyFromPath together", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"x","linkedPath":"/a","copyFromPath":"/b"}`, hostPaths: true, wantStatus: http.StatusUnprocessableEntity},
		{name: "host paths not allowed", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"x","linkedPath":"/a"}`, wantStatus: http.StatusUnprocessableEntity, wantDetails: map[string][]string{"linkedPath": {"requires host-path volumes to be enabled"}}},
		{name: "linked path with volumes in object storage", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"x","linkedPath":"/a"}`, hostPaths: true, objectStore: true, wantStatus: http.StatusUnprocessableEntity, wantDetails: map[string][]string{"linkedPath": {"is not supported when volumes are kept in object storage"}}},
		{name: "relative linked path", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"x","linkedPath":"relative"}`, hostPaths: true, wantStatus: http.StatusUnprocessableEntity, wantDetails: map[string][]string{"linkedPath": {"must be an absolute path to an existing directory that is not a symlink"}}},
		{name: "id that is not a volume id", method: http.MethodGet, path: "/api/v2/chat/volumes/not-a-volume", hostPaths: true, wantStatus: http.StatusBadRequest},
		{name: "unknown volume", method: http.MethodGet, path: "/api/v2/chat/volumes/vol-unknown", hostPaths: true, wantStatus: http.StatusNotFound},
		{name: "locked volume is kept", method: http.MethodDelete, path: "/api/v2/chat/volumes/{own}", hostPaths: true, lockOwn: true, wantStatus: http.StatusConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.handler.core.Config().AllowHostPathVolumes = tc.hostPaths
			env.handler.volSvc.(*volume.FilesystemStore).SetObjectStoreBacked(tc.objectStore)
			own := env.seed(t, "alice")
			if tc.lockOwn {
				if err := env.handler.volSvc.AcquireWriteLock(t.Context(), own, "coder", time.Minute); err != nil {
					t.Fatalf("lock %s: %v", own, err)
				}
			}
			rec := env.serveAs(t, "alice", tc.method, strings.ReplaceAll(tc.path, "{own}", own), tc.body, allVolumeScopes...)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d; body: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantDetails != nil {
				var refusal struct {
					ValidationDetails map[string][]string `json:"validationDetails"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
					t.Fatalf("decode refusal %s: %v", rec.Body.String(), err)
				}
				if diff := cmp.Diff(tc.wantDetails, refusal.ValidationDetails); diff != "" {
					t.Errorf("validationDetails (-want +got):\n%s", diff)
				}
			}
			if got := env.volumesOf(t, "alice"); got != 1 {
				t.Errorf("alice's volumes = %d, want 1", got)
			}
			if events := env.audit.recorded(); len(events) != 0 {
				t.Errorf("audit events = %+v, want none", events)
			}
		})
	}
}

func TestInitializedGatewayAuditsVolumeCreation(t *testing.T) {
	audit := &recordingVolumeAudit{}
	mux := newCoverageAdapterWithRuntimeOptions(t, []runtime.Option{runtime.WithAuditLogger(audit)}).Mux()
	const path = "/api/v2/chat/volumes"
	rec := serveVolumeRoute(mux, "alice", http.MethodPost, path, `{"name":"new"}`, rbac.ScopeVolumeCreate)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST %s = %d, want 201. Body: %s", path, rec.Code, rec.Body)
	}
	var got struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Data.ID == "" {
		t.Fatalf("POST %s = %s, want a created volume ID. Decode error: %v", path, rec.Body, err)
	}
	want := []coreauth.VolumeChangeEvent{{
		Actor: "alice", VolumeID: got.Data.ID, Action: "create",
		OwnerID: "alice", CreatorType: "human", CreatorName: "alice",
	}}
	if diff := cmp.Diff(want, audit.recorded()); diff != "" {
		t.Errorf("POST %s audit events (-want +got):\n%s", path, diff)
	}
}

func TestChatV2VolumeListReturnsOnlyCallerVolumes(t *testing.T) {
	env := newVolumeRoutesEnv(t)
	own := env.seed(t, "alice")
	env.seed(t, "bob")

	const path = "/api/v2/chat/volumes"
	rec := env.serveAs(t, "alice", http.MethodGet, path, "", rbac.ScopeVolumeRead)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200. Body: %s", path, rec.Code, rec.Body)
	}
	type volumeIdentity struct {
		ID      string `json:"id"`
		OwnerID string `json:"ownerId"`
	}
	var got struct {
		Data []volumeIdentity `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET %s = %v, want a volume list", path, err)
	}
	if diff := cmp.Diff([]volumeIdentity{{ID: own, OwnerID: "alice"}}, got.Data); diff != "" {
		t.Errorf("GET %s as alice (-want +got):\n%s", path, diff)
	}
}

func TestChatV2VolumeUsageCountsOnlyCallerVolumes(t *testing.T) {
	env := newVolumeRoutesEnv(t)
	dir := t.TempDir()
	seedPath := filepath.Join(dir, "seed.txt")
	if err := os.WriteFile(seedPath, []byte("data"), 0o600); err != nil {
		t.Fatalf("write seed file %q: %v", seedPath, err)
	}
	for _, opts := range []volume.CreateOptions{
		{Name: "managed", UserID: "alice", CopyFromPath: dir},
		{Name: "linked", UserID: "alice", ExternalPath: dir},
		{Name: "managed", UserID: "bob"},
	} {
		if _, err := env.handler.volSvc.Create(t.Context(), opts); err != nil {
			t.Fatalf("create %s volume for %s: %v", opts.Name, opts.UserID, err)
		}
	}

	const path = "/api/v2/chat/volumes/usage"
	rec := env.serveAs(t, "alice", http.MethodGet, path, "", rbac.ScopeVolumeRead)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200. Body: %s", path, rec.Code, rec.Body)
	}
	want := map[string]any{"data": map[string]any{
		"usedBytes": float64(4), "limitBytes": float64(0), "volumeCount": float64(2),
		"managedCount": float64(1), "linkedCount": float64(1), "hostPathsAllowed": true, "linkedVolumesAllowed": true,
	}}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET %s = %v, want a volume usage object", path, err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("GET %s as alice (-want +got):\n%s", path, diff)
	}
}

type volumeCapabilities struct {
	HostPathsAllowed     *bool `json:"hostPathsAllowed"`
	LinkedVolumesAllowed *bool `json:"linkedVolumesAllowed"`
}

func volumeCapabilitiesOf(t *testing.T, path string, rec *httptest.ResponseRecorder) volumeCapabilities {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200. Body: %s", path, rec.Code, rec.Body)
	}
	var got struct {
		volumeCapabilities
		Data *volumeCapabilities `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET %s = %v, want a volume usage object", path, err)
	}
	if got.Data != nil {
		return *got.Data
	}
	return got.volumeCapabilities
}

func TestVolumeUsageSaysWhichFolderVolumesCanBeCreated(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		path          string
		hostPaths     bool
		objectStore   bool
		wantHostPaths bool
		wantLinked    bool
	}{
		{name: "v1 host paths allowed on local disk", path: "/api/v1/user/volumes/usage", hostPaths: true, wantHostPaths: true, wantLinked: true},
		{name: "v1 host paths not allowed", path: "/api/v1/user/volumes/usage"},
		{name: "v1 host paths allowed with volumes in object storage", path: "/api/v1/user/volumes/usage", hostPaths: true, objectStore: true, wantHostPaths: true},
		{name: "v2 host paths allowed on local disk", path: "/api/v2/chat/volumes/usage", hostPaths: true, wantHostPaths: true, wantLinked: true},
		{name: "v2 host paths not allowed", path: "/api/v2/chat/volumes/usage"},
		{name: "v2 host paths allowed with volumes in object storage", path: "/api/v2/chat/volumes/usage", hostPaths: true, objectStore: true, wantHostPaths: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.handler.core.Config().AllowHostPathVolumes = tc.hostPaths
			env.handler.volSvc.(*volume.FilesystemStore).SetObjectStoreBacked(tc.objectStore)
			rec := env.serveAs(t, "alice", http.MethodGet, tc.path, "", rbac.ScopeVolumeRead)
			want := volumeCapabilities{HostPathsAllowed: &tc.wantHostPaths, LinkedVolumesAllowed: &tc.wantLinked}
			if diff := cmp.Diff(want, volumeCapabilitiesOf(t, tc.path, rec)); diff != "" {
				t.Errorf("GET %s (-want +got):\n%s", tc.path, diff)
			}
		})
	}
}

func TestVolumeUsageSaysLinkedVolumesCannotBeCreatedWithoutARequiredHostMountScope(t *testing.T) {
	t.Setenv("SAM_CONTAINER_HOST_MOUNT_SCOPE", "none")
	for _, path := range []string{"/api/v1/user/volumes/usage", "/api/v2/chat/volumes/usage"} {
		t.Run(path, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.handler.core.Config().RequireContainerMountForLinked = true
			rec := env.serveAs(t, "alice", http.MethodGet, path, "", rbac.ScopeVolumeRead)
			want := volumeCapabilities{HostPathsAllowed: new(true), LinkedVolumesAllowed: new(false)}
			if diff := cmp.Diff(want, volumeCapabilitiesOf(t, path, rec)); diff != "" {
				t.Errorf("GET %s (-want +got):\n%s", path, diff)
			}
		})
	}
}

func TestCopiedFolderVolumeIsStoredWhenVolumesAreKeptInObjectStorage(t *testing.T) {
	t.Parallel()
	withinCaps := map[string]string{"report.txt": "12345"}
	pastFileCap := map[string]string{"a.txt": "1", "b.txt": "2"}
	tests := []struct {
		name        string
		path        string
		files       map[string]string
		wantStatus  int
		wantVolumes int
	}{
		{name: "v1 folder within the caps", path: "/api/v1/volumes", files: withinCaps, wantStatus: http.StatusCreated, wantVolumes: 1},
		{name: "v2 folder within the caps", path: "/api/v2/chat/volumes", files: withinCaps, wantStatus: http.StatusCreated, wantVolumes: 1},
		{name: "v1 folder past the file cap", path: "/api/v1/volumes", files: pastFileCap, wantStatus: http.StatusBadRequest},
		{name: "v2 folder past the file cap", path: "/api/v2/chat/volumes", files: pastFileCap, wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
			env := newVolumeRoutesEnvWithObjects(t, objects, objectvol.Limits{MaxFiles: 1})
			env.handler.volSvc.(*volume.FilesystemStore).SetObjectStoreBacked(true)
			src := t.TempDir()
			for name, content := range tc.files {
				if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o600); err != nil {
					t.Fatalf("os.WriteFile: %v", err)
				}
			}

			rec := env.serveAs(t, "alice", http.MethodPost, tc.path, `{"name":"reports","copyFromPath":"`+src+`"}`, allVolumeScopes...)

			if rec.Code != tc.wantStatus {
				t.Fatalf("POST %s with copyFromPath = %d, want %d; body: %s", tc.path, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusCreated {
				var refusal struct {
					ValidationDetails map[string][]string `json:"validationDetails"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
					t.Fatalf("decode refusal %s: %v", rec.Body.String(), err)
				}
				if refusal.ValidationDetails != nil {
					t.Errorf("POST %s with a folder past the file cap validationDetails = %v, want none", tc.path, refusal.ValidationDetails)
				}
			}
			vols, err := env.handler.volSvc.List(t.Context(), "alice", volume.ListFilter{})
			if err != nil {
				t.Fatalf("list volumes: %v", err)
			}
			if len(vols) != tc.wantVolumes {
				t.Fatalf("alice's volumes = %d, want %d", len(vols), tc.wantVolumes)
			}
			for _, v := range vols {
				if v.Generation == "" || v.SizeBytes != 5 {
					t.Errorf("copied volume generation = %q, size = %d; want a stored generation and 5 bytes", v.Generation, v.SizeBytes)
				}
			}
		})
	}
}

func TestChatV2VolumeCreateTTLSeconds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, body string
		wantStatus int
		wantTTL    int64
		wantDetail []string
	}{
		{name: "largest representable TTL", body: `{"name":"ttl","ttlSeconds":9223372036}`, wantStatus: http.StatusCreated, wantTTL: 9223372036},
		{name: "first overflowing TTL", body: `{"name":"ttl","ttlSeconds":9223372037}`, wantStatus: http.StatusUnprocessableEntity, wantDetail: []string{"ttlSeconds must be at most 9223372036"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			const path = "/api/v2/chat/volumes"
			rec := env.serveAs(t, "alice", http.MethodPost, path, tc.body, rbac.ScopeVolumeCreate)
			if rec.Code != tc.wantStatus {
				t.Fatalf("POST %s with %s = %d, want %d. Body: %s", path, tc.body, rec.Code, tc.wantStatus, rec.Body)
			}
			var got struct {
				Data struct {
					TTLSeconds int64 `json:"ttlSeconds"`
				} `json:"data"`
				ValidationDetails map[string][]string `json:"validationDetails"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode POST %s with %s = %v, want a JSON response", path, tc.body, err)
			}
			if got.Data.TTLSeconds != tc.wantTTL {
				t.Errorf("POST %s with %s returned ttlSeconds = %d, want %d", path, tc.body, got.Data.TTLSeconds, tc.wantTTL)
			}
			if diff := cmp.Diff(tc.wantDetail, got.ValidationDetails["ttlSeconds"]); diff != "" {
				t.Errorf("POST %s with %s ttlSeconds validation (-want +got):\n%s", path, tc.body, diff)
			}
			wantCount := 1
			if tc.wantDetail != nil {
				wantCount = 0
			}
			if count := env.volumesOf(t, "alice"); count != wantCount {
				t.Errorf("alice's volumes after POST %s with %s = %d, want %d", path, tc.body, count, wantCount)
			}
		})
	}
}

func TestChatV2VolumeCreateRefusalsKeepHostPathsOutOfLogs(t *testing.T) {
	const scope = "/mount-scope-canary"
	const outside = "/outside-scope-canary"
	const invalid = "invalid-host-path-canary"
	tests := []struct {
		name, body, path, field, detail string
		requireMount                    bool
	}{
		{name: "outside mount scope", body: `{"name":"x","linkedPath":"` + outside + `"}`, path: outside, field: "linkedPath",
			detail: "must be within the configured container host mount scope", requireMount: true},
		{name: "invalid store path", body: `{"name":"x","copyFromPath":"` + invalid + `"}`, path: invalid, field: "copyFromPath",
			detail: "must be an absolute path to an existing directory that is not a symlink"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SAM_CONTAINER_HOST_MOUNT_SCOPE", scope)
			adapter, core, _ := setupTestAdapter(t)
			env := mountVolumeTestRoutes(t, adapter, core)
			env.handler.core.Config().RequireContainerMountForLinked = tc.requireMount
			logs, _ := captureAllLogs(t)
			const path = "/api/v2/chat/volumes"
			rec := env.serveAs(t, "alice", http.MethodPost, path, tc.body, rbac.ScopeVolumeCreate)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("POST %s with %s = %d, want 422. Body: %s", path, tc.body, rec.Code, rec.Body)
			}
			var got struct {
				ErrorID           string              `json:"errorId"`
				ValidationDetails map[string][]string `json:"validationDetails"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode POST %s with %s = %v, want a validation response", path, tc.body, err)
			}
			if diff := cmp.Diff(map[string][]string{tc.field: {tc.detail}}, got.ValidationDetails); diff != "" {
				t.Errorf("POST %s with %s validation (-want +got):\n%s", path, tc.body, diff)
			}
			if got.ErrorID == "" || !strings.Contains(logs.String(), got.ErrorID) || !strings.Contains(logs.String(), `"level":"WARN"`) {
				t.Errorf("POST %s with %s logs = %q, want a warning with the response errorId", path, tc.body, logs)
			}
			for _, marker := range []string{tc.path, scope} {
				if strings.Contains(logs.String(), marker) {
					t.Errorf("POST %s with %s logged host path %q", path, tc.body, marker)
				}
			}
		})
	}
}

func TestChatV2VolumeWireShape(t *testing.T) {
	tests := []struct {
		name string
		opts volume.CreateOptions
		lock bool
		want string
	}{
		{
			name: "managed volume with a ttl and a writer",
			opts: volume.CreateOptions{Name: "work", Description: "notes", UserID: "alice", CreatorType: volume.CallerAgent, CreatorName: "coder", TTL: new(time.Hour)},
			lock: true,
			want: `{"type":"volume","name":"work","description":"notes","ownerId":"alice","creatorType":"agent","creatorName":"coder",` +
				`"kind":"managed","linkedPath":null,"sizeBytes":0,"ttlSeconds":3600,"writeLock":{"holder":"coder"},"browsable":false}`,
		},
		{
			name: "linked volume that never expires",
			opts: volume.CreateOptions{Name: "host", UserID: "alice", CreatorType: volume.CallerHuman, CreatorName: "alice", ExternalPath: "{dir}"},
			want: `{"type":"volume","name":"host","description":null,"ownerId":"alice","creatorType":"human","creatorName":"alice",` +
				`"kind":"linked","linkedPath":"{dir}","sizeBytes":null,"ttlSeconds":null,"expiresTime":null,"writeLock":null,"browsable":false}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("filepath.EvalSymlinks: %v", err)
			}
			opts := tc.opts
			opts.ExternalPath = strings.ReplaceAll(opts.ExternalPath, "{dir}", dir)
			id, err := env.handler.volSvc.Create(t.Context(), opts)
			if err != nil {
				t.Fatalf("create %+v: %v", opts, err)
			}
			if tc.lock {
				if err := env.handler.volSvc.AcquireWriteLock(t.Context(), id, "coder", time.Minute); err != nil {
					t.Fatalf("lock %s: %v", id, err)
				}
			}
			rec := env.serveAs(t, "alice", http.MethodGet, "/api/v2/chat/volumes/"+id, "", rbac.ScopeVolumeRead)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d, want 200; body: %s", rec.Code, rec.Body.String())
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %s: %v", rec.Body.String(), err)
			}
			data, ok := got["data"].(map[string]any)
			if !ok {
				t.Fatalf("response %s has no data object", rec.Body.String())
			}
			if data["id"] != id {
				t.Errorf("id = %v, want %s", data["id"], id)
			}
			delete(data, "id")
			for _, clock := range []string{"createdTime", "lastAccessTime"} {
				if data[clock] == nil {
					t.Errorf("%s is null, want a time", clock)
				}
				delete(data, clock)
			}
			if tc.opts.TTL != nil {
				if data["expiresTime"] == nil {
					t.Error("expiresTime is null for a volume with a ttl")
				}
				delete(data, "expiresTime")
			}
			if lock, ok := data["writeLock"].(map[string]any); ok {
				for _, clock := range []string{"acquiredTime", "maxExpiryTime"} {
					if lock[clock] == nil {
						t.Errorf("writeLock.%s is null, want a time", clock)
					}
					delete(lock, clock)
				}
			}
			var want map[string]any
			if err := json.Unmarshal(bytes.ReplaceAll([]byte(tc.want), []byte("{dir}"), []byte(dir)), &want); err != nil {
				t.Fatalf("decode want %s: %v", tc.want, err)
			}
			if diff := cmp.Diff(want, data); diff != "" {
				t.Errorf("volume (-want +got):\n%s", diff)
			}
		})
	}
}

func TestVolumeRoutesRefuseAPathIDThatIsNotAVolumeID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path string
	}{
		{name: "v1 get", method: http.MethodGet, path: "/api/v1/volumes/not-a-volume"},
		{name: "v1 delete", method: http.MethodDelete, path: "/api/v1/volumes/not-a-volume"},
		{name: "v2 get", method: http.MethodGet, path: "/api/v2/chat/volumes/not-a-volume"},
		{name: "v2 delete", method: http.MethodDelete, path: "/api/v2/chat/volumes/not-a-volume"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.seed(t, "alice")
			rec := env.serveAs(t, "alice", tc.method, tc.path, "", allVolumeScopes...)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400; body: %s", rec.Code, rec.Body.String())
			}
			if got := env.volumesOf(t, "alice"); got != 1 {
				t.Errorf("alice's volumes = %d, want 1", got)
			}
		})
	}
}

func TestVolumeOwnerMatchFoldsOnlyASCIICase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, owner, caller, method, path string
		wantStatus                        int
		wantVolumesAfter                  int
	}{
		{name: "v1 get across ASCII case", owner: "Alice", caller: "alice", method: http.MethodGet, path: "/api/v1/volumes/", wantStatus: http.StatusOK, wantVolumesAfter: 1},
		{name: "v1 delete across ASCII case", owner: "Alice", caller: "alice", method: http.MethodDelete, path: "/api/v1/volumes/", wantStatus: http.StatusNoContent, wantVolumesAfter: 0},
		{name: "v2 get across ASCII case", owner: "Alice", caller: "alice", method: http.MethodGet, path: "/api/v2/chat/volumes/", wantStatus: http.StatusOK, wantVolumesAfter: 1},
		{name: "v2 delete across ASCII case", owner: "Alice", caller: "alice", method: http.MethodDelete, path: "/api/v2/chat/volumes/", wantStatus: http.StatusNoContent, wantVolumesAfter: 0},
		{name: "v1 get across non-ASCII case", owner: "Ålice", caller: "ålice", method: http.MethodGet, path: "/api/v1/volumes/", wantStatus: http.StatusNotFound, wantVolumesAfter: 1},
		{name: "v2 delete across non-ASCII case", owner: "Ålice", caller: "ålice", method: http.MethodDelete, path: "/api/v2/chat/volumes/", wantStatus: http.StatusNotFound, wantVolumesAfter: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			id := env.seed(t, tc.owner)
			rec := env.serveAs(t, tc.caller, tc.method, tc.path+id, "", allVolumeScopes...)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d; body: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := env.volumesOf(t, tc.owner); got != tc.wantVolumesAfter {
				t.Errorf("%s's volumes = %d, want %d", tc.owner, got, tc.wantVolumesAfter)
			}
		})
	}
}

type unreachableVolumeStore struct {
	volume.Service
}

const unreachableBucketDetail = "dial tcp 10.0.0.9:9000: connection refused"

var errUnreachableBucket = fmt.Errorf("%w: %s", volume.ErrStoreUnavailable, unreachableBucketDetail)

func (unreachableVolumeStore) Create(context.Context, volume.CreateOptions) (string, error) {
	return "", errUnreachableBucket
}

func (unreachableVolumeStore) Get(context.Context, string) (*volume.Volume, error) {
	return nil, errUnreachableBucket
}

func (unreachableVolumeStore) List(context.Context, string, volume.ListFilter) ([]*volume.Volume, error) {
	return nil, errUnreachableBucket
}

func (unreachableVolumeStore) Delete(context.Context, string, volume.CallerType) error {
	return errUnreachableBucket
}

func (unreachableVolumeStore) UserUsage(context.Context, string) (int64, error) {
	return 0, errUnreachableBucket
}

func TestVolumeRoutesAnswer503WhenTheVolumeStoreIsUnreachable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, body string
	}{
		{name: "v1 create", method: http.MethodPost, path: "/api/v1/volumes", body: `{"name":"new"}`},
		{name: "v1 list", method: http.MethodGet, path: "/api/v1/volumes"},
		{name: "v1 get", method: http.MethodGet, path: "/api/v1/volumes/vol-unreachable"},
		{name: "v1 list files", method: http.MethodGet, path: "/api/v1/volumes/vol-unreachable/files"},
		{name: "v1 download file", method: http.MethodGet, path: "/api/v1/volumes/vol-unreachable/files/download?path=report.txt"},
		{name: "v1 usage", method: http.MethodGet, path: "/api/v1/user/volumes/usage"},
		{name: "v1 delete", method: http.MethodDelete, path: "/api/v1/volumes/vol-unreachable"},
		{name: "v2 create", method: http.MethodPost, path: "/api/v2/chat/volumes", body: `{"name":"new"}`},
		{name: "v2 list", method: http.MethodGet, path: "/api/v2/chat/volumes"},
		{name: "v2 get", method: http.MethodGet, path: "/api/v2/chat/volumes/vol-unreachable"},
		{name: "v2 list files", method: http.MethodGet, path: "/api/v2/chat/volumes/vol-unreachable/files"},
		{name: "v2 download file", method: http.MethodGet, path: "/api/v2/chat/volumes/vol-unreachable/files/download?path=report.txt"},
		{name: "v2 usage", method: http.MethodGet, path: "/api/v2/chat/volumes/usage"},
		{name: "v2 delete", method: http.MethodDelete, path: "/api/v2/chat/volumes/vol-unreachable"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newVolumeRoutesEnv(t)
			env.handler.volSvc = unreachableVolumeStore{Service: env.handler.volSvc}
			rec := env.serveAs(t, "alice", tc.method, tc.path, tc.body, allVolumeScopes...)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status %d, want 503; body: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode %s: %v", rec.Body.String(), err)
			}
			if body.Message != msgVolumeStoreUnavailable {
				t.Errorf("message = %q, want %q", body.Message, msgVolumeStoreUnavailable)
			}
			if events := env.audit.recorded(); len(events) != 0 {
				t.Errorf("audit events = %+v, want none", events)
			}
		})
	}
}

func newVolumesConfigCore(t *testing.T, flagOn bool, store volume.Service) *entrypoint.GatewayCore {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect the dev broker: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
	core := entrypoint.NewGatewayCore(NewHTTPSSEAdapter(), map[string]any{
		"namespace": "test-ns", "session_secret_key": "test-secret", "gateway_id": "test-gw",
		"fastapi_host": "127.0.0.1", "fastapi_port": 0, "default_user_identity": "sam_dev_user",
	})
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyVolumes, Name: "volumes", Default: flagOn})
	opts := []runtime.Option{runtime.WithLogger(slog.Default()), runtime.WithFeatureRegistry(reg)}
	if store != nil {
		opts = append(opts, runtime.WithVolumes(store))
	}
	core.SetServices(runtime.NewRuntime(brk, nil, opts...).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatalf("init the gateway core: %v", err)
	}
	return core
}

func TestConfigSaysVolumesAvailableOnlyWithTheFlagOnAndAVolumeStore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		flagOn bool
		store  bool
		want   bool
	}{
		{name: "flag on with a store", flagOn: true, store: true, want: true},
		{name: "flag off with a store", flagOn: false, store: true, want: false},
		{name: "flag on without a store", flagOn: true, store: false, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var store volume.Service
			if tc.store {
				store = volume.NewMemoryStore()
			}
			h := &configHandler{core: newVolumesConfigCore(t, tc.flagOn, store), logger: slog.Default()}

			rec := httptest.NewRecorder()
			h.handleConfig(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
			var v1 struct {
				VolumesAvailable *bool `json:"volumesAvailable"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &v1); err != nil {
				t.Fatalf("decode v1 config %s: %v", rec.Body.String(), err)
			}
			if v1.VolumesAvailable == nil || *v1.VolumesAvailable != tc.want {
				t.Errorf("v1 volumesAvailable = %v, want %v", v1.VolumesAvailable, tc.want)
			}

			v2, err := h.readChatConfig(t.Context())
			if err != nil {
				t.Fatalf("read v2 config: %v", err)
			}
			if v2.VolumesAvailable != tc.want {
				t.Errorf("v2 volumesAvailable = %v, want %v", v2.VolumesAvailable, tc.want)
			}
		})
	}
}
