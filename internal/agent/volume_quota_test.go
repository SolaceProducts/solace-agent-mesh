// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

func TestBindStoredVolumeChecksObjectStoreOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		userID    string
		wantOwner string
		wantError string
	}{
		{name: "accepts exact owner", userID: "alice", wantOwner: "alice"},
		{name: "refuses a case variant", userID: "ALICE", wantError: "volume vol-data is not available to the call's user"},
		{name: "refuses an empty user", wantError: "a volume needs the user the call runs for"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			cfg := volume.FilesystemConfig{
				Root:    t.TempDir(),
				Objects: objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))),
			}
			store, err := volume.OpenFilesystemStore(ctx, cfg)
			if err != nil {
				t.Fatalf("OpenFilesystemStore: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			id, err := store.Create(ctx, volume.CreateOptions{
				ID: "vol-data", Name: "test-data", UserID: "alice", CreatorType: volume.CallerAgent, CreatorName: "test",
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			a := volumeTestAgentWithVolumeSvc(AgentConfig{Name: "test"}, store)
			binding := tool.VolumeBinding{VolumeID: id}
			err = a.bindStoredVolume(&volumeResolveCtx{ctx: ctx, userID: tc.userID}, &binding)

			var gotError string
			if err != nil {
				gotError = err.Error()
			}
			if gotError != tc.wantError || binding.OwnerUserID != tc.wantOwner {
				t.Errorf("bindStoredVolume for %q = error %q and owner %q, want %q and %q", tc.userID, gotError, binding.OwnerUserID, tc.wantError, tc.wantOwner)
			}
		})
	}
}

func TestResolveVolumeBindingsPassesTheQuotaLeftOfObjectStoreVolumes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		quota        int64
		mode         string
		directoryOld bool
		wantLeft     *int64
	}{
		{name: "a writable binding carries the bytes left", quota: 1000, mode: "readwrite", wantLeft: new(int64(600))},
		{name: "a writable binding over the quota carries zero so files can still be deleted", quota: 300, mode: "readwrite", wantLeft: new(int64(0))},
		{name: "a read-only binding is not checked", quota: 300, mode: "readonly"},
		{name: "no quota configured sends no limit", quota: 0, mode: "readwrite"},
		{name: "a directory-store volume sends no limit", quota: 300, mode: "readwrite", directoryOld: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := volume.FilesystemConfig{Root: t.TempDir()}
			if !tc.directoryOld {
				cfg.Objects = objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
			}
			store, err := volume.OpenFilesystemStore(t.Context(), cfg)
			if err != nil {
				t.Fatalf("OpenFilesystemStore: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			src := t.TempDir()
			if writeErr := os.WriteFile(filepath.Join(src, "f"), make([]byte, 400), 0o600); writeErr != nil {
				t.Fatalf("os.WriteFile: %v", writeErr)
			}
			id, err := store.Create(t.Context(), volume.CreateOptions{Name: "data", UserID: "u", CreatorType: volume.CallerHuman, CopyFromPath: src})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			store.SetPerUserQuotaBytes(tc.quota)
			a := volumeTestAgentWithVolumeSvc(AgentConfig{
				Name:               "test",
				VolumeSlots:        []VolumeSlot{{Name: "data", Provision: "static", VolumeID: id}},
				ToolVolumeBindings: map[string]map[string]string{"my-tool": {"workspace": "data"}},
			}, store)
			if registerErr := a.tools.Register(&mockVolumeParamTool{
				name:         "my-tool",
				volumeParams: []tool.VolumeParamInfo{{Name: "workspace", Mode: tc.mode, MountPath: "/workspace"}},
			}); registerErr != nil {
				t.Fatalf("register my-tool: %v", registerErr)
			}

			bindings, err := a.resolveVolumeBindings("my-tool", &volumeResolveCtx{ctx: t.Context(), userID: "u"})
			if err != nil {
				t.Fatalf("resolveVolumeBindings: %v", err)
			}
			if len(bindings) != 1 {
				t.Fatalf("got %d bindings, want 1", len(bindings))
			}
			got := bindings[0].QuotaBytesLeft
			if (got == nil) != (tc.wantLeft == nil) || got != nil && *got != *tc.wantLeft {
				t.Errorf("QuotaBytesLeft = %v, want %v", got, tc.wantLeft)
			}
			v, err := store.Get(t.Context(), id)
			if err != nil {
				t.Fatalf("Get %s: %v", id, err)
			}
			if bindings[0].Generation != v.Generation {
				t.Errorf("binding generation = %q, want the volume's %q", bindings[0].Generation, v.Generation)
			}
			wantOwner := "u"
			if tc.directoryOld {
				wantOwner = ""
			}
			if owner := bindings[0].OwnerUserID; owner != wantOwner {
				t.Errorf("static binding owner = %q, want %q", owner, wantOwner)
			}
		})
	}
}

func TestPrepareToolCallResolvesStaticVolumeForVerifiedUser(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		claimedUser string
		verified    string
		wantRefusal string
	}{
		{name: "verified owner", claimedUser: "bob", verified: "alice"},
		{name: "unsigned claim names the owner", claimedUser: "alice", verified: "bob",
			wantRefusal: "volume resolution for my-tool: volume slot \"data\" static: volume \"vol-data\" is not available"},
		{name: "local owner", claimedUser: "alice"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := volume.NewMemoryStore()
			id, err := store.Create(t.Context(), volume.CreateOptions{
				ID: "vol-data", Name: "data", UserID: "alice", CreatorType: volume.CallerHuman,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			a := volumeTestAgentWithVolumeSvc(AgentConfig{
				Name:               "test",
				VolumeSlots:        []VolumeSlot{{Name: "data", Provision: "static", VolumeID: id}},
				ToolVolumeBindings: map[string]map[string]string{"my-tool": {"workspace": "data"}},
			}, store)
			reg := features.NewRegistry()
			reg.Register(features.Definition{Key: features.KeyVolumes, Default: true})
			a.svc.(*mockServices).featureRegistry = reg
			tCtx := &tool.Context{UserID: tc.claimedUser, SessionID: "session-data"}
			if tc.verified != "" {
				tCtx.Identity = &auth.Identity{UserID: tc.verified}
			}

			refused := a.prepareToolCall(t.Context(), nil, "my-tool", tCtx)

			if tc.wantRefusal != "" {
				if refused == nil || refused.Message != tc.wantRefusal || len(tCtx.VolumeBindings) != 0 {
					t.Fatalf("prepareToolCall = %v with bindings %v, want %q and no bindings", refused, tCtx.VolumeBindings, tc.wantRefusal)
				}
			} else if refused != nil || len(tCtx.VolumeBindings) != 1 || tCtx.VolumeBindings[0].VolumeID != id {
				t.Fatalf("prepareToolCall = %v with bindings %v, want a binding for %s", refused, tCtx.VolumeBindings, id)
			}
		})
	}
}

type volumeStoreWithReadError struct {
	*volume.FilesystemStore
	nextReadErr error
}

func (s *volumeStoreWithReadError) Get(ctx context.Context, id string) (*volume.Volume, error) {
	if err := s.nextReadErr; err != nil {
		s.nextReadErr = nil
		return nil, err
	}
	return s.FilesystemStore.Get(ctx, id)
}

func TestResolveAutoCreateRechecksTheSharedVolumeList(t *testing.T) {
	t.Parallel()
	const cachedID = "vol-aaaaaaaaaaaaaaaa"
	const fallbackID = "vol-bbbbbbbbbbbbbbbb"
	type volumeRefusal struct {
		code    string
		message string
	}
	for _, tc := range []struct {
		name        string
		deletions   []string
		recreated   []string
		readErr     error
		wantIDs     []string
		wantRefusal volumeRefusal
	}{
		{name: "a live generation is reused", wantIDs: []string{cachedID}},
		{name: "a deleted volume falls back to the session volume", deletions: []string{cachedID}, wantIDs: []string{fallbackID}},
		{name: "a new generation under the same id falls back to the session volume", deletions: []string{cachedID}, recreated: []string{cachedID}, wantIDs: []string{fallbackID}},
		{
			name:    "a failed cached volume read refuses the binding",
			readErr: volume.ErrStoreUnavailable,
			wantRefusal: volumeRefusal{
				code:    "VOLUME_ERROR",
				message: `volume resolution for lookup: volume slot "workspace" auto_create: check cached volume ` + cachedID + ": the volume store is unavailable",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			cfg := volume.FilesystemConfig{
				Root: t.TempDir(), Objects: objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))),
			}
			stores := make([]*volume.FilesystemStore, 2)
			for i := range stores {
				store, err := volume.OpenFilesystemStore(ctx, cfg)
				if err != nil {
					t.Fatalf("OpenFilesystemStore: %v", err)
				}
				t.Cleanup(func() { _ = store.Close() })
				stores[i] = store
			}
			aweStore := &volumeStoreWithReadError{FilesystemStore: stores[0]}
			a := volumeTestAgentWithVolumeSvc(AgentConfig{
				Name:               "coder",
				VolumeSlots:        []VolumeSlot{{Name: "workspace", Provision: "auto_create", TTL: "24h"}},
				ToolVolumeBindings: map[string]map[string]string{"lookup": {"workspace": "workspace"}},
			}, aweStore)
			volumesOn := features.NewRegistry()
			volumesOn.Register(features.Definition{Key: features.KeyVolumes, Default: true})
			a.svc.(*mockServices).featureRegistry = volumesOn
			if err := a.tools.Register(strServedVolumeTool(map[string]int{"pod-a": remotetool.VolumeSyncVersion})); err != nil {
				t.Fatalf("register lookup: %v", err)
			}
			vrc := &volumeResolveCtx{ctx: ctx, userID: "alice", sessionID: "session-1"}
			create := func(id string) {
				t.Helper()
				if _, err := stores[1].Create(ctx, volume.CreateOptions{
					ID: id, Name: "coder-workspace", UserID: "alice", CreatorType: volume.CallerAgent, CreatorName: "coder",
				}); err != nil {
					t.Fatalf("Create(%q): %v", id, err)
				}
			}
			associate := func(id string) {
				t.Helper()
				if err := stores[1].AssociateSession(ctx, id, vrc.sessionID); err != nil {
					t.Fatalf("AssociateSession(%q): %v", id, err)
				}
			}

			create(cachedID)
			associate(cachedID)
			initial, err := a.resolveVolumeBindings("lookup", vrc)
			if err != nil || len(initial) != 1 || initial[0].VolumeID != cachedID || initial[0].Generation == "" {
				t.Fatalf("initial resolveVolumeBindings = (%+v, %v), want volume %q with a storage generation", initial, err, cachedID)
			}
			create(fallbackID)
			associate(fallbackID)
			for _, id := range tc.deletions {
				if deleteErr := stores[1].Delete(ctx, id, volume.CallerHuman); deleteErr != nil {
					t.Fatalf("Delete(%q): %v", id, deleteErr)
				}
			}
			for _, id := range tc.recreated {
				create(id)
			}
			var wantBindings []tool.VolumeBinding
			for _, id := range tc.wantIDs {
				current, getErr := stores[1].Get(ctx, id)
				if getErr != nil {
					t.Fatalf("Get(%q): %v", id, getErr)
				}
				wantBindings = append(wantBindings, tool.VolumeBinding{VolumeID: id, MountPath: "/workspace", Generation: current.Generation, OwnerUserID: current.UserID})
			}
			aweStore.nextReadErr = tc.readErr
			tCtx := &tool.Context{UserID: vrc.userID, SessionID: vrc.sessionID}
			refused := a.prepareToolCall(ctx, nil, "lookup", tCtx)
			var gotRefusal volumeRefusal
			if refused != nil {
				gotRefusal = volumeRefusal{code: refused.ErrorCode, message: refused.Message}
			}
			if gotRefusal != tc.wantRefusal {
				t.Errorf("prepareToolCall refusal = %+v, want %+v", gotRefusal, tc.wantRefusal)
			}
			if diff := cmp.Diff(wantBindings, tCtx.VolumeBindings); diff != "" {
				t.Errorf("prepareToolCall bindings mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
