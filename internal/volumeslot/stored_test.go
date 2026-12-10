// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"context"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

type ownerChangesOnAccess struct {
	*volume.FilesystemStore
	accessed bool
}

func (s *ownerChangesOnAccess) RecordAccess(ctx context.Context, id string) error {
	s.accessed = true
	return s.FilesystemStore.RecordAccess(ctx, id)
}

func (s *ownerChangesOnAccess) Get(ctx context.Context, id string) (*volume.Volume, error) {
	v, err := s.FilesystemStore.Get(ctx, id)
	if err == nil && s.accessed {
		v.UserID = "bob"
	}
	return v, err
}

func TestBindStored(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		userID         string
		ownerChanges   bool
		wantOwner      string
		wantGeneration bool
		wantErr        string
	}{
		{name: "owner binds and the binding carries owner and generation", userID: "alice", wantOwner: "alice", wantGeneration: true},
		{name: "another user is refused", userID: "mallory", wantErr: "volume vol-caches is not available to the call's user"},
		{name: "owner that changes after the access is recorded is refused", userID: "alice", ownerChanges: true, wantErr: "volume vol-caches is not available to the call's user"},
		{name: "call without a user is refused", userID: "", wantErr: "a volume needs the user the call runs for"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store, err := volume.OpenFilesystemStore(t.Context(), volume.FilesystemConfig{
				Root:    t.TempDir(),
				Objects: objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))),
			})
			if err != nil {
				t.Fatalf("OpenFilesystemStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if _, createErr := store.Create(t.Context(), volume.CreateOptions{
				ID: "vol-caches", Name: "caches", UserID: "alice", CreatorType: volume.CallerHuman, CreatorName: "alice",
			}); createErr != nil {
				t.Fatalf("Create() error = %v", createErr)
			}
			var svc volume.Service = store
			if tt.ownerChanges {
				svc = &ownerChangesOnAccess{FilesystemStore: store}
			}
			vb := tool.VolumeBinding{VolumeID: "vol-caches", ReadOnly: true}

			err = BindStored(t.Context(), svc, tt.userID, &vb, slog.Default())

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotErr != tt.wantErr || vb.OwnerUserID != tt.wantOwner || (vb.Generation != "") != tt.wantGeneration {
				t.Errorf("BindStored(as %q) = %q with owner %q generation %q, want %q with owner %q and generation set %v",
					tt.userID, gotErr, vb.OwnerUserID, vb.Generation, tt.wantErr, tt.wantOwner, tt.wantGeneration)
			}
		})
	}
}
