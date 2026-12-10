// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestInvokeRequestUsesCallerSubjectForVolumeBindings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		verified    string
		withVolumes bool
		wantUser    string
	}{
		{name: "verified caller with volumes", verified: "verified-user", withVolumes: true, wantUser: "verified-user"},
		{name: "verified caller without volumes", verified: "verified-user", wantUser: "claimed-user"},
		{name: "local caller with volumes", withVolumes: true, wantUser: "claimed-user"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			remote := NewTool(&ToolConfig{ToolName: "read_data"}, nil)
			ctx := &tool.Context{UserID: "claimed-user"}
			if tc.verified != "" {
				ctx.Identity = &auth.Identity{UserID: tc.verified}
			}
			if tc.withVolumes {
				ctx.VolumeBindings = []tool.VolumeBinding{{VolumeID: "vol-data"}}
			}

			req := remote.invokeRequest(nil, ctx, "", nil, nil)

			if req.UserID != tc.wantUser {
				t.Errorf("invokeRequest UserID = %q, want %q", req.UserID, tc.wantUser)
			}
		})
	}
}

func TestRecordSavedVolumesReportsSavesAndMarksUnreportedWritableVolumesNotSaved(t *testing.T) {
	t.Parallel()
	writable := tool.VolumeBinding{VolumeID: "vol-rw", MountPath: "/workspace", Generation: "gen-rw"}
	readOnly := tool.VolumeBinding{VolumeID: "vol-ro", MountPath: "/ref", ReadOnly: true}
	notSavedNote := "The tool ran, but the files it changed in its volume were not saved (/workspace: " +
		volumesNotSyncedReason + "). Its other effects already happened; do not run it again only to save the files."
	tests := []struct {
		name         string
		bindings     []tool.VolumeBinding
		outcomes     []remotetool.VolumeOutcome
		status       string
		wantRecorded []tool.VolumeSaved
		wantStatus   string
		wantMessage  string
	}{
		{
			name:         "saved and unchanged outcomes are recorded",
			bindings:     []tool.VolumeBinding{writable, {VolumeID: "vol-2", MountPath: "/two", Generation: "gen-2"}},
			outcomes:     []remotetool.VolumeOutcome{{VolumeID: "vol-rw", Status: remotetool.VolumeSaved, Manifest: 3, TotalBytes: 40}, {VolumeID: "vol-2", Status: remotetool.VolumeUnchanged, Manifest: 1, TotalBytes: 7}},
			status:       tool.StatusSuccess,
			wantRecorded: []tool.VolumeSaved{{VolumeID: "vol-rw", Generation: "gen-rw", Manifest: 3, TotalBytes: 40}, {VolumeID: "vol-2", Generation: "gen-2", Manifest: 1, TotalBytes: 7}},
			wantStatus:   tool.StatusSuccess,
			wantMessage:  "done",
		},
		{
			name:         "an outcome for a volume the call did not bind is not recorded",
			bindings:     []tool.VolumeBinding{writable},
			outcomes:     []remotetool.VolumeOutcome{{VolumeID: "vol-other", Status: remotetool.VolumeSaved, Manifest: 2, TotalBytes: 9}, {VolumeID: "vol-rw", Status: remotetool.VolumeSaved, Manifest: 3, TotalBytes: 40}},
			status:       tool.StatusSuccess,
			wantRecorded: []tool.VolumeSaved{{VolumeID: "vol-rw", Generation: "gen-rw", Manifest: 3, TotalBytes: 40}},
			wantStatus:   tool.StatusSuccess,
			wantMessage:  "done",
		},
		{
			name:        "a not-saved outcome records nothing",
			bindings:    []tool.VolumeBinding{writable},
			outcomes:    []remotetool.VolumeOutcome{{VolumeID: "vol-rw", Status: remotetool.VolumeNotSaved, Manifest: 2, Reason: "conflict"}},
			status:      tool.StatusPartial,
			wantStatus:  tool.StatusPartial,
			wantMessage: "done",
		},
		{
			name:        "a result with no volumes from an old tool runtime is not saved",
			bindings:    []tool.VolumeBinding{writable, readOnly},
			status:      tool.StatusSuccess,
			wantStatus:  tool.StatusPartial,
			wantMessage: "done " + notSavedNote,
		},
		{
			name:        "a failed call is left as it is",
			bindings:    []tool.VolumeBinding{writable},
			status:      tool.StatusError,
			wantStatus:  tool.StatusError,
			wantMessage: "done",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var recorded []tool.VolumeSaved
			toolCtx := &tool.Context{
				VolumeBindings:    tc.bindings,
				RecordVolumeSaved: func(_ context.Context, saved tool.VolumeSaved) { recorded = append(recorded, saved) },
			}
			result := &tool.Result{Status: tc.status, Message: "done"}

			recordSavedVolumes(t.Context(), toolCtx, tc.outcomes, result)

			if diff := cmp.Diff(tc.wantRecorded, recorded); diff != "" {
				t.Errorf("recorded saves (-want +got):\n%s", diff)
			}
			if result.Status != tc.wantStatus || result.Message != tc.wantMessage {
				t.Errorf("result = %q %q, want %q %q", result.Status, result.Message, tc.wantStatus, tc.wantMessage)
			}
		})
	}
}

func TestRecordSavedVolumesLeavesResultsAloneWhenVolumesAreNotObjectBacked(t *testing.T) {
	t.Parallel()
	result := &tool.Result{Status: tool.StatusSuccess, Message: "done"}

	recordSavedVolumes(t.Context(), &tool.Context{VolumeBindings: []tool.VolumeBinding{{VolumeID: "vol-rw", MountPath: "/workspace"}}}, nil, result)

	if result.Status != tool.StatusSuccess || result.Message != "done" {
		t.Errorf("result = %q %q, want %q %q", result.Status, result.Message, tool.StatusSuccess, "done")
	}
}

func TestToolExecuteReportsWhetherTheRuntimeSavedTheBoundVolume(t *testing.T) {
	t.Parallel()
	const volumeID = "vol-workspace"
	for _, tc := range []struct {
		name         string
		outcomes     []remotetool.VolumeOutcome
		wantStatus   string
		wantRecorded []tool.VolumeSaved
	}{
		{
			name:         "save reported",
			outcomes:     []remotetool.VolumeOutcome{{VolumeID: volumeID, Status: remotetool.VolumeSaved, Manifest: 3, TotalBytes: 40}},
			wantStatus:   tool.StatusSuccess,
			wantRecorded: []tool.VolumeSaved{{VolumeID: volumeID, Generation: "gen-workspace", Manifest: 3, TotalBytes: 40}},
		},
		{
			name:       "writable volume missing from result",
			wantStatus: tool.StatusPartial,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := broker.NewDevBroker()
			if err := brk.Connect(t.Context()); err != nil {
				t.Fatalf("Connect: %v", err)
			}
			t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
			exe := NewExecutor(brk, testNamespace, testAgent, WithInitTimeout(2*time.Second), WithInvokeBuffer(2*time.Second))
			startExecutor(t, exe)
			rt := NewTool(&ToolConfig{ToolName: "echo", TimeoutSeconds: 5}, exe)
			simulateSTR(t, brk, "echo", func(corrID, replyTo, _ string) {
				resp := a2a.NewResponse(corrID, remotetool.InvokeResult{ToolResult: map[string]any{"message": "done"}, Volumes: tc.outcomes})
				payload, _ := json.Marshal(resp)
				_ = brk.Publish(t.Context(), replyTo, &broker.Message{Payload: payload})
			})
			var recorded []tool.VolumeSaved
			toolCtx := &tool.Context{
				UserID: "user-1", SessionID: "sess-1", AgentName: testAgent,
				VolumeBindings:    []tool.VolumeBinding{{VolumeID: volumeID, MountPath: "/workspace", Generation: "gen-workspace"}},
				RecordVolumeSaved: func(_ context.Context, saved tool.VolumeSaved) { recorded = append(recorded, saved) },
			}

			result, err := rt.Execute(t.Context(), map[string]any{}, toolCtx)
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if result.Status != tc.wantStatus {
				t.Errorf("Execute status = %q, want %q", result.Status, tc.wantStatus)
			}
			if diff := cmp.Diff(tc.wantRecorded, recorded); diff != "" {
				t.Errorf("Execute recorded saves (-want +got):\n%s", diff)
			}
		})
	}
}
