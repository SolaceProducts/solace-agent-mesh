// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

var errVolumeDatabaseDown = errors.New("volume database unavailable")

type failingVolumeStore struct {
	*volume.FilesystemStore
	failing string

	mu             sync.Mutex
	accessRecorded bool
}

func (f *failingVolumeStore) RecordAccess(ctx context.Context, id string) error {
	if f.failing == "record access" {
		return errVolumeDatabaseDown
	}
	f.mu.Lock()
	f.accessRecorded = true
	f.mu.Unlock()
	return f.FilesystemStore.RecordAccess(ctx, id)
}

func (f *failingVolumeStore) Get(ctx context.Context, id string) (*volume.Volume, error) {
	f.mu.Lock()
	recorded := f.accessRecorded
	f.mu.Unlock()
	if f.failing == "read after access" && recorded {
		return nil, errVolumeDatabaseDown
	}
	return f.FilesystemStore.Get(ctx, id)
}

func (f *failingVolumeStore) UserUsage(ctx context.Context, userID string) (int64, error) {
	if f.failing == "usage" {
		return 0, errVolumeDatabaseDown
	}
	return f.FilesystemStore.UserUsage(ctx, userID)
}

func (f *failingVolumeStore) RecordSavedSize(ctx context.Context, id, generation string, manifest, totalBytes int64) error {
	if f.failing == "record saved size" {
		return errVolumeDatabaseDown
	}
	return f.FilesystemStore.RecordSavedSize(ctx, id, generation, manifest, totalBytes)
}

func failingObjectSlotAgent(t *testing.T, failing string) *Agent {
	t.Helper()
	store, err := volume.NewFilesystemStore(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.SetObjectStoreBacked(true)
	store.SetPerUserQuotaBytes(1000)
	a := New(AgentConfig{
		Name:               "coder",
		VolumeSlots:        []VolumeSlot{{Name: "workspace", Provision: "auto_create", TTL: "1h"}},
		ToolVolumeBindings: map[string]map[string]string{"bash": {"workdir": "workspace"}},
	})
	fake := &failingVolumeStore{FilesystemStore: store, failing: failing}
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyVolumes, Default: true})
	a.svc = runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithVolumes(fake), runtime.WithFeatureRegistry(reg)).Services()
	return a
}

func TestResolveVolumeBindingsRefusesAnObjectVolumeItCannotPrepare(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		failing string
	}{
		{name: "the use of the volume cannot be recorded", failing: "record access"},
		{name: "the volume cannot be read once its use is recorded", failing: "read after access"},
		{name: "the owner's storage use cannot be read", failing: "usage"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := failingObjectSlotAgent(t, tc.failing)

			bindings, err := a.resolveVolumeBindings("bash", &volumeResolveCtx{ctx: t.Context(), sessionID: "session-1", userID: "alice"})
			if !errors.Is(err, errVolumeDatabaseDown) || bindings != nil {
				t.Errorf("resolveVolumeBindings = %v, %v, want no bindings and the volume database error", bindings, err)
			}
		})
	}
}

func TestAnAutoCreatedObjectSlotWhoseVolumeWasDeletedGetsANewOne(t *testing.T) {
	t.Parallel()
	a, store := objectSlotTestAgent(t, "1h")
	vrc := &volumeResolveCtx{ctx: t.Context(), sessionID: "session-1", userID: "alice"}
	first, err := a.resolveVolumeBindings("bash", vrc)
	if err != nil || len(first) != 1 {
		t.Fatalf("resolveVolumeBindings before the delete = %v, %v, want one binding", first, err)
	}
	if err = store.Delete(t.Context(), first[0].VolumeID, volume.CallerAgent); err != nil {
		t.Fatalf("Delete %s: %v", first[0].VolumeID, err)
	}

	next, err := a.resolveVolumeBindings("bash", vrc)
	if err != nil || len(next) != 1 {
		t.Fatalf("resolveVolumeBindings after the delete = %v, %v, want one binding", next, err)
	}
	v, err := store.Get(t.Context(), next[0].VolumeID)
	if err != nil {
		t.Fatalf("Get of the new binding's volume %s: %v", next[0].VolumeID, err)
	}
	if next[0].Generation != v.Generation || next[0].Generation == first[0].Generation {
		t.Errorf("binding generation after the delete = %q, want the new volume's %q, not the deleted %q", next[0].Generation, v.Generation, first[0].Generation)
	}
}

func TestAFailedRecordOfASavedVolumeSizeIsLoggedForTheSweep(t *testing.T) {
	t.Parallel()
	a := failingObjectSlotAgent(t, "record saved size")
	capture := &agentLogCapture{}
	a.logger = slog.New(capture)
	record := a.volumeSavedRecorder()
	if record == nil {
		t.Fatal("volumeSavedRecorder() = nil, want a recorder for an object-store volume service")
	}

	record(t.Context(), tool.VolumeSaved{VolumeID: "vol-1", Generation: "gen-1", Manifest: 1, TotalBytes: 40})

	want := "failed to record the size of a saved volume; the volume sweep reconciles it"
	if len(capture.warnings) != 1 || capture.warnings[0] != want {
		t.Errorf("warnings = %q, want [%q]", capture.warnings, want)
	}
}
