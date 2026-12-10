// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

func approvalWaitPart(meta any) a2a.Part {
	part := a2a.NewTextPart("Waiting for an approver.")
	part.Metadata = map[string]any{a2a.PartMetaAwaitingApproval: meta}
	return part
}

func statusWith(parts ...a2a.Part) *a2a.TaskStatusUpdateEvent {
	return &a2a.TaskStatusUpdateEvent{Status: a2a.TaskStatus{State: a2a.TaskStateWorking, Message: &a2a.Message{Parts: parts}}}
}

func TestApprovalWaitOf_ReadsOnlyAWellFormedMarker(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		event   *a2a.TaskStatusUpdateEvent
		want    a2a.AwaitingApproval
		wantOK  bool
		wantDue int64
	}{
		"no message":      {event: &a2a.TaskStatusUpdateEvent{}},
		"no marker":       {event: statusWith(a2a.NewTextPart("working"))},
		"not an object":   {event: statusWith(approvalWaitPart("waiting"))},
		"no request":      {event: statusWith(approvalWaitPart(map[string]any{"sinceMs": 10}))},
		"no start":        {event: statusWith(approvalWaitPart(map[string]any{"requestId": "r1"}))},
		"cannot be coded": {event: statusWith(approvalWaitPart(map[string]any{"requestId": make(chan int)}))},
		"an open wait": {
			event:  statusWith(a2a.NewTextPart("first"), approvalWaitPart(a2a.AwaitingApproval{RequestID: "r1", Approvers: []string{"alice@example.com"}, SinceMs: 10, ExpiresAtMs: 5000})),
			want:   a2a.AwaitingApproval{RequestID: "r1", Approvers: []string{"alice@example.com"}, SinceMs: 10, ExpiresAtMs: 5000},
			wantOK: true, wantDue: 5000 + store.ApprovalWaitGraceMs,
		},
		"an open wait read from the wire": {
			event:  statusWith(approvalWaitPart(map[string]any{"requestId": "r1", "sinceMs": float64(10)})),
			want:   a2a.AwaitingApproval{RequestID: "r1", SinceMs: 10},
			wantOK: true,
		},
		"an ended wait": {
			event:  statusWith(approvalWaitPart(a2a.AwaitingApproval{RequestID: "r1", SinceMs: 10, ExpiresAtMs: 5000, Ended: true})),
			want:   a2a.AwaitingApproval{RequestID: "r1", SinceMs: 10, ExpiresAtMs: 5000, Ended: true},
			wantOK: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := approvalWaitOf(tc.event)
			if ok != tc.wantOK || got.RequestID != tc.want.RequestID || got.SinceMs != tc.want.SinceMs ||
				got.ExpiresAtMs != tc.want.ExpiresAtMs || got.Ended != tc.want.Ended || len(got.Approvers) != len(tc.want.Approvers) {
				t.Errorf("approvalWaitOf = %+v, %v; want %+v, %v", got, ok, tc.want, tc.wantOK)
			}
			requestID, due, waiting := approvalWaitingUntil(tc.event)
			if waiting != (tc.wantDue > 0) || due != tc.wantDue || (waiting && requestID != tc.want.RequestID) {
				t.Errorf("approvalWaitingUntil = %q, %d, %v; want %d", requestID, due, waiting, tc.wantDue)
			}
			endedID, ended := endedApprovalWaitOf(tc.event)
			if ended != (tc.wantOK && tc.want.Ended) || (ended && endedID != tc.want.RequestID) {
				t.Errorf("endedApprovalWaitOf = %q, %v; want ended %v", endedID, ended, tc.wantOK && tc.want.Ended)
			}
		})
	}
}

func TestHandleStatusEvent_AnApprovalWaitHoldsTheTaskOneHardTimeoutPastItsExpiryAndItsEndReleasesIt(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	expires := time.Now().Add(3 * time.Hour)
	wait := a2a.AwaitingApproval{RequestID: "r1", SinceMs: time.Now().UnixMilli(), ExpiresAtMs: expires.UnixMilli()}

	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(wait))

	grace := time.Duration(store.ApprovalWaitGraceMs) * time.Millisecond
	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), expires.Add(grace+time.Hour))
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil != expires.UnixMilli()+store.ApprovalWaitGraceMs {
		t.Errorf("the task must record the wait, got %+v", info)
	}

	wait.Ended = true
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(wait))

	if _, tiers, armed := armedTimerTiers(core, taskID); !armed || tiers != 2 {
		t.Errorf("want both timeouts back after the wait ended, got armed %v with %d tiers", armed, tiers)
	}
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
		t.Errorf("the wait must be cleared, got %+v", info)
	}
}

func TestHandleStatusEvent_AnApprovalWaitIsHeldAcrossLaterEventsAndUntilEveryWaitHasEnded(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	now := time.Now()
	expires := now.Add(3 * time.Hour)
	first := a2a.AwaitingApproval{RequestID: "r1", SinceMs: now.UnixMilli(), ExpiresAtMs: expires.UnixMilli()}
	second := a2a.AwaitingApproval{RequestID: "r2", SinceMs: now.UnixMilli(), ExpiresAtMs: expires.UnixMilli()}
	held := func(step string) {
		t.Helper()
		assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), expires.Add(time.Duration(store.ApprovalWaitGraceMs)*time.Millisecond+time.Hour))
		if info := core.tasks.Get(taskID); info == nil || info.WaitUntil == nil {
			t.Errorf("%s: the hold was released, got %+v", step, info)
		}
	}

	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(first))
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, a2a.NewTextPart("a parallel tool finished"))
	held("a status event without the marker")

	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(second))
	first.Ended = true
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(first))
	held("the end of one of two waits")

	second.Ended = true
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, approvalWaitPart(second))
	if _, tiers, armed := armedTimerTiers(core, taskID); !armed || tiers != 2 {
		t.Errorf("want both timeouts back after the last wait ended, got armed %v with %d tiers", armed, tiers)
	}
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil != nil || info.WaitingRequestID != "" {
		t.Errorf("the hold must be released once no wait is open, got %+v", info)
	}
}

func TestObserveStatus_HandsEveryStatusToEachObserver(t *testing.T) {
	saved := withheldStatusObservers
	t.Cleanup(func() { withheldStatusObservers = saved })
	var seen []string
	withheldStatusObservers = []func(context.Context, *ScheduledTaskService, string, *a2a.TaskStatusUpdateEvent){
		func(_ context.Context, _ *ScheduledTaskService, id string, _ *a2a.TaskStatusUpdateEvent) {
			seen = append(seen, "first:"+id)
		},
		func(_ context.Context, _ *ScheduledTaskService, id string, _ *a2a.TaskStatusUpdateEvent) {
			seen = append(seen, "second:"+id)
		},
	}

	(&ScheduledTaskService{}).handleInteractiveState(t.Context(), "task-1", statusWith(a2a.NewTextPart("working")))

	if len(seen) != 2 || seen[0] != "first:task-1" || seen[1] != "second:task-1" {
		t.Errorf("observers saw %v, want both in order", seen)
	}
}
