// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

func TestOwnedStaticVolume(t *testing.T) {
	t.Parallel()
	expired := -time.Hour
	tests := []struct {
		name      string
		owner     string
		ttl       *time.Duration
		provision string
		volumeID  string
		userID    string
		wantID    string
		wantErr   string
	}{
		{name: "volume the run user owns resolves", owner: "alice", provision: "static", volumeID: "vol-caches", userID: "alice", wantID: "vol-caches"},
		{name: "volume another user owns is refused", owner: "bob", provision: "static", volumeID: "vol-caches", userID: "alice", wantErr: "volume vol-caches is not available to this user"},
		{name: "run without a user is refused", owner: "alice", provision: "static", volumeID: "vol-caches", userID: "", wantErr: "volume vol-caches is not available to this user"},
		{name: "expired volume is refused", owner: "alice", ttl: &expired, provision: "static", volumeID: "vol-caches", userID: "alice", wantErr: "volume vol-caches has expired"},
		{name: "missing volume is refused", owner: "alice", provision: "static", volumeID: "vol-missing", userID: "alice", wantErr: "volume vol-missing not found"},
		{name: "auto_create slot is refused", owner: "alice", provision: "auto_create", volumeID: "vol-caches", userID: "alice", wantErr: `provision "auto_create" is not supported here; use static`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, err := volume.NewFilesystemStore(t.TempDir(), slog.Default())
			if err != nil {
				t.Fatalf("NewFilesystemStore() error = %v", err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			if _, createErr := svc.Create(t.Context(), volume.CreateOptions{
				ID: "vol-caches", Name: "caches", UserID: tt.owner, CreatorType: volume.CallerHuman, CreatorName: tt.owner, TTL: tt.ttl,
			}); createErr != nil {
				t.Fatalf("Create() error = %v", createErr)
			}

			gotID, err := OwnedStaticVolume(t.Context(), svc, &Slot{Name: "caches", Provision: tt.provision, VolumeID: tt.volumeID}, tt.userID)

			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotID != tt.wantID || gotErr != tt.wantErr {
				t.Errorf("OwnedStaticVolume(%q as %q) = (%q, %q), want (%q, %q)", tt.volumeID, tt.userID, gotID, gotErr, tt.wantID, tt.wantErr)
			}
		})
	}
}

func TestOwnedStaticVolume_RefusesWithoutAVolumeService(t *testing.T) {
	t.Parallel()
	_, err := OwnedStaticVolume(t.Context(), nil, &Slot{Name: "caches", Provision: "static", VolumeID: "vol-caches"}, "alice")
	if !errors.Is(err, ErrServiceUnavailable) {
		t.Errorf("OwnedStaticVolume(nil service) error = %v, want %v", err, ErrServiceUnavailable)
	}
}

func TestResolve_RefusesABindingToAVolumeParamTheToolDoesNotDeclare(t *testing.T) {
	t.Parallel()
	provisioned := false
	params := map[string]tool.VolumeParamInfo{"seed": {Name: "seed", Mode: "readonly", MountPath: "/seed"}}

	got, err := Resolve([]Slot{{Name: "caches", Provision: ProvisionStatic, VolumeID: "vol-caches"}},
		map[string]string{"cache_dir": "caches"}, params,
		func(*Slot) (string, error) { provisioned = true; return "vol-caches", nil })

	want := `volume binding "cache_dir" -> slot "caches": the tool declares no volume param "cache_dir" (it declares seed)`
	if err == nil || err.Error() != want || got != nil || provisioned {
		t.Errorf("Resolve() = (%v, %v) after provisioning %v, want (nil, %q) without provisioning", got, err, provisioned, want)
	}
}
