// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

type recordingVolumeAudit struct {
	auth.NoopAuditLogger

	mu     sync.Mutex
	events []auth.VolumeChangeEvent
}

func (r *recordingVolumeAudit) LogVolumeChange(_ context.Context, event auth.VolumeChangeEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *recordingVolumeAudit) recorded() []auth.VolumeChangeEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]auth.VolumeChangeEvent(nil), r.events...)
}

var coderWithAWorkspace = AgentConfig{
	Name:               "coder",
	VolumeSlots:        []VolumeSlot{{Name: "workspace", Provision: "auto_create", TTL: "24h"}},
	ToolVolumeBindings: map[string]map[string]string{"bash": {"workdir": "workspace"}},
}

func auditedVolumeAgent(volSvc volume.Service) (*Agent, *recordingVolumeAudit) {
	audit := &recordingVolumeAudit{}
	a := New(coderWithAWorkspace)
	a.svc = &mockServices{volumes: volSvc, auditLog: audit}
	return a, audit
}

func newFilesystemVolumeStore(t *testing.T) *volume.FilesystemStore {
	t.Helper()
	store, err := volume.NewFilesystemStore(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("volume.NewFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func agentVolumeEvent(action, volumeID string) auth.VolumeChangeEvent {
	return auth.VolumeChangeEvent{
		Actor: "coder", VolumeID: volumeID, Action: action, OwnerID: "alice",
		CreatorType: string(volume.CallerAgent), CreatorName: "coder",
	}
}

func TestAutoCreatedSlotVolumesAreAuditedWithTheAgentAsCreator(t *testing.T) {
	t.Parallel()
	slotID := sessionSlotVolumeID("session-1", "alice", "coder", "workspace")
	tests := []struct {
		name         string
		existingTTL  *time.Duration
		resolveTwice bool
		want         []auth.VolumeChangeEvent
	}{
		{
			name: "a new slot volume is audited once as created",
			want: []auth.VolumeChangeEvent{agentVolumeEvent(auth.VolumeChangeCreate, slotID)},
		},
		{
			name:         "resolving the slot again writes nothing more",
			resolveTwice: true,
			want:         []auth.VolumeChangeEvent{agentVolumeEvent(auth.VolumeChangeCreate, slotID)},
		},
		{
			name:        "a live volume another process created is adopted without an event",
			existingTTL: new(24 * time.Hour),
			want:        nil,
		},
		{
			name:        "an expired volume the slot replaces is audited as expired before the new one is created",
			existingTTL: new(-time.Hour),
			want: []auth.VolumeChangeEvent{
				agentVolumeEvent(auth.VolumeChangeExpire, slotID),
				agentVolumeEvent(auth.VolumeChangeCreate, slotID),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := newFilesystemVolumeStore(t)
			if tc.existingTTL != nil {
				existing := volume.CreateOptions{ID: slotID, Name: "coder-workspace", UserID: "alice", CreatorType: volume.CallerAgent, CreatorName: "coder", TTL: tc.existingTTL}
				if _, err := store.Create(t.Context(), existing); err != nil {
					t.Fatalf("store.Create(%s): %v", slotID, err)
				}
			}
			a, audit := auditedVolumeAgent(store)
			vrc := &volumeResolveCtx{ctx: t.Context(), userID: "alice", sessionID: "session-1"}
			resolves := 1
			if tc.resolveTwice {
				resolves = 2
			}
			for range resolves {
				if _, err := a.resolveVolumeBindings("bash", vrc); err != nil {
					t.Fatalf("resolveVolumeBindings: %v", err)
				}
			}
			if diff := cmp.Diff(tc.want, audit.recorded()); diff != "" {
				t.Errorf("audit events (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTheDuplicateOfARacingSessionlessSlotIsAuditedAsDeleted(t *testing.T) {
	t.Parallel()
	store := newFilesystemVolumeStore(t)
	a, audit := auditedVolumeAgent(&createsMeetBeforeEitherReturns{Service: store, meet: make(chan struct{})})
	ctx := t.Context()

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			_, errs[i] = a.resolveVolumeBindings("bash", &volumeResolveCtx{ctx: ctx, userID: "alice"})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("task %d: %v", i, err)
		}
	}

	kept, err := store.List(ctx, "alice", volume.ListFilter{})
	if err != nil || len(kept) != 1 {
		t.Fatalf("volumes left: %+v, err=%v; want one", kept, err)
	}
	var created []string
	var deleted []auth.VolumeChangeEvent
	for _, event := range audit.recorded() {
		switch event.Action {
		case auth.VolumeChangeCreate:
			created = append(created, event.VolumeID)
		case auth.VolumeChangeDelete:
			deleted = append(deleted, event)
		default:
			t.Errorf("unexpected audit event %+v", event)
		}
	}
	if len(created) != 2 {
		t.Fatalf("created events for %v, want two", created)
	}
	duplicate := created[0]
	if duplicate == kept[0].ID {
		duplicate = created[1]
	}
	if diff := cmp.Diff([]auth.VolumeChangeEvent{agentVolumeEvent(auth.VolumeChangeDelete, duplicate)}, deleted); diff != "" {
		t.Errorf("delete events (-want +got):\n%s", diff)
	}
}
