// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const volumeTool = "load_dataset"

type pickedVolumeTool struct {
	mockVolumeParamTool
	mu    sync.Mutex
	bound []string
}

func (p *pickedVolumeTool) Execute(_ context.Context, _ map[string]any, tCtx *tool.Context) (*tool.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, b := range tCtx.VolumeBindings {
		p.bound = append(p.bound, b.VolumeID)
	}
	return tool.OK("dataset loaded"), nil
}

func (p *pickedVolumeTool) runs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bound...)
}

func volumePickReplica(t *testing.T, store session.Store, name string) (*Agent, *mockLLM, *mockBroker, *pickedVolumeTool) {
	t.Helper()
	picked := &pickedVolumeTool{mockVolumeParamTool: mockVolumeParamTool{name: volumeTool, volumeParams: []tool.VolumeParamInfo{{Name: "input"}}}}
	replica, mock, brk := replicaOf(t, store, name, func(a *Agent) {
		a.cfg.VolumeSlots = []VolumeSlot{{Name: "dataset", Provision: "prompt_user", PromptMessage: "Select dataset"}}
		a.cfg.ToolVolumeBindings = map[string]map[string]string{volumeTool: {"input": "dataset"}}
		a.svc.(*mockServices).featureRegistry.Register(features.Definition{Key: features.KeyVolumes, Default: true})
		a.svc.(*mockServices).volumes = &mockVolumeService{getVolume: &volume.Volume{ID: "vol-picked", Name: "Picked", UserID: concurrentUser.UserID}}
	})
	if err := replica.Tools().Register(picked); err != nil {
		t.Fatalf("register %s: %v", volumeTool, err)
	}
	return replica, mock, brk, picked
}

func startVolumePickTask(t *testing.T, holder *Agent, mock *mockLLM, taskID string) (*TaskExecutionState, string) {
	t.Helper()
	mock.responses = []*llm.ChatResponse{{
		FinishReason: "tool_calls",
		ToolCalls:    []llm.ToolCall{{ID: "call-load", Name: volumeTool, Arguments: `{}`}},
	}, {Content: "All done."}}
	resp, err := holder.HandleTask(t.Context(), taskID, concUserMessage("load my dataset", "m-"+taskID), approvalUser(taskID))
	if err != nil || resp != nil {
		t.Fatalf("the task should pause on the volume pick: resp=%v err=%v", resp, err)
	}
	state := holder.pausedTasks.Load(taskID)
	if state == nil {
		t.Fatal("the task did not pause on its volume pick")
	}
	state.mu.Lock()
	pc := state.PendingCalls["call-load"]
	state.mu.Unlock()
	if pc == nil || pc.Kind != PendingCallVolumePick || pc.HILRequestID == "" {
		t.Fatalf("pending call = %+v, want a volume_pick call", pc)
	}
	return state, pc.HILRequestID
}

func pickVolume(requestID, volumeID string) *a2a.UserInputResponseData {
	return &a2a.UserInputResponseData{
		Type: "user_input_response", RequestID: requestID, Status: "answered",
		Data: map[string]any{"selected_volume": volumeID},
	}
}

func TestVolumePromptPausesTheTaskAndRunsTheCallWithThePickedVolume(t *testing.T) {
	forEachDurableStore(t, func(t *testing.T, store session.Store) {
		holder, mock, brk, picked := volumePickReplica(t, store, "holder")
		_, requestID := startVolumePickTask(t, holder, mock, "task-pick")

		if !brieflyBecomes(func() bool { return publishedUserInputRequest(brk, requestID) }) {
			t.Fatal("the volume picker was not shown to the user")
		}
		if len(picked.runs()) != 0 {
			t.Fatal("the call ran before a volume was picked")
		}

		if got := holder.routeUserInputResponse(t.Context(), pickVolume(requestID, "vol-picked"), hilSenderUser(concurrentUser.UserID)); got != hilDelivered {
			t.Fatalf("delivery = %v, want delivered", got)
		}

		assertResumedToCompletion(t, holder, mock, brk, "task-pick", "dataset loaded")
		if got := picked.runs(); len(got) != 1 || got[0] != "vol-picked" {
			t.Errorf("the call ran with volumes %v, want once with vol-picked", got)
		}
	})
}

func TestVolumePickAfterTheHolderDiedRunsTheCallOnceElsewhere(t *testing.T) {
	store := session.NewMemoryStore()
	holder, holderLLM, _, holderTool := volumePickReplica(t, store, "holder")
	survivor, survivorLLM, survivorBrk, survivorTool := volumePickReplica(t, store, "survivor")
	state, requestID := startVolumePickTask(t, holder, holderLLM, "task-pick-kill")
	holder.pausedTasks.Delete("task-pick-kill")
	loseOwner(t, store, state, 1)
	survivorLLM.responses = []*llm.ChatResponse{{Content: "All done."}}

	if got := survivor.routeUserInputResponse(t.Context(), pickVolume(requestID, "vol-picked"), hilSenderUser(concurrentUser.UserID)); got != hilDelivered {
		t.Fatalf("delivery = %v, want delivered", got)
	}

	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-pick-kill", "dataset loaded")
	if got := survivorTool.runs(); len(got) != 1 || got[0] != "vol-picked" || len(holderTool.runs()) != 0 {
		t.Errorf("runs: survivor %v, dead holder %v; want one run with vol-picked on the survivor", got, holderTool.runs())
	}
}

func TestVolumePickByAnotherUserIsRefused(t *testing.T) {
	store := session.NewMemoryStore()
	holder, mock, _, picked := volumePickReplica(t, store, "holder")
	other, _, _, _ := volumePickReplica(t, store, "other")
	_, requestID := startVolumePickTask(t, holder, mock, "task-pick-mallory")

	for _, replica := range []*Agent{other, holder} {
		if got := replica.routeUserInputResponse(t.Context(), pickVolume(requestID, "vol-picked"), hilSenderUser("mallory")); got != hilRefused {
			t.Fatalf("delivery = %v, want refused", got)
		}
	}
	if len(picked.runs()) != 0 {
		t.Error("another user's pick ran the call")
	}
}

func TestCancelledVolumePickTimesOutAsCancelled(t *testing.T) {
	holder, mock, brk, picked := volumePickReplica(t, session.NewMemoryStore(), "holder")
	_, requestID := startVolumePickTask(t, holder, mock, "task-pick-cancel")

	holder.routeUserInputResponse(t.Context(), &a2a.UserInputResponseData{Type: "user_input_response", RequestID: requestID, Status: "cancelled"}, hilSenderUser(concurrentUser.UserID))

	assertResumedToCompletion(t, holder, mock, brk, "task-pick-cancel", "volume selection cancelled by user")
	if len(picked.runs()) != 0 {
		t.Error("a cancelled pick ran the call")
	}
}

func TestVolumePickExpiresWhilePaused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		holder, mock, brk, picked := volumePickReplica(t, session.NewMemoryStore(), "holder")
		startVolumePickTask(t, holder, mock, "task-pick-expire")

		time.Sleep(volumePickTimeout + time.Second)
		synctest.Wait()

		assertResumedToCompletion(t, holder, mock, brk, "task-pick-expire", "volume selection timed out")
		if len(picked.runs()) != 0 {
			t.Error("an expired pick ran the call")
		}
	})
}

func TestVolumePickOfAGatedToolAsksForApprovalBeforeRunningTheCall(t *testing.T) {
	holder, mock, brk, picked := volumePickReplica(t, session.NewMemoryStore(), "holder")
	holder.SetHILToolConfigs(map[string]HILToolConfig{volumeTool: {RequireApproval: true, Timeout: time.Hour}})
	_, requestID := startVolumePickTask(t, holder, mock, "task-pick-gated")

	holder.routeUserInputResponse(t.Context(), pickVolume(requestID, "vol-picked"), hilSenderUser(concurrentUser.UserID))
	approvalID, _ := pendingApprovalID(t, holder)
	if len(picked.runs()) != 0 {
		t.Fatal("the gated call ran before it was approved")
	}
	holder.routeUserInputResponse(t.Context(), approve(approvalID, true), hilSenderUser(concurrentUser.UserID))

	assertResumedToCompletion(t, holder, mock, brk, "task-pick-gated", "dataset loaded")
	if got := picked.runs(); len(got) != 1 || got[0] != "vol-picked" {
		t.Errorf("the call ran with volumes %v, want once with vol-picked after approval", got)
	}
}

func TestVolumePickForAToolRemovedWhileWaitingDoesNotRun(t *testing.T) {
	holder, mock, brk, picked := volumePickReplica(t, session.NewMemoryStore(), "holder")
	_, requestID := startVolumePickTask(t, holder, mock, "task-pick-removed")
	holder.Tools().Unregister(volumeTool)

	holder.routeUserInputResponse(t.Context(), pickVolume(requestID, "vol-picked"), hilSenderUser(concurrentUser.UserID))

	assertResumedToCompletion(t, holder, mock, brk, "task-pick-removed", "was removed from this agent's tools")
	if len(picked.runs()) != 0 {
		t.Error("a removed tool ran")
	}
}
