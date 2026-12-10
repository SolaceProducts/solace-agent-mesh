// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func longWaitGateway(t *testing.T) *GatewayCore {
	t.Helper()
	core := hilTimerGateway(t)
	core.cfg.TaskHardTimeoutSeconds = 3600
	return core
}

func emitStatusParts(t *testing.T, core *GatewayCore, taskID string, state a2a.TaskState, parts ...a2a.Part) {
	t.Helper()
	payload, err := json.Marshal(a2a.Response{Result: &a2a.TaskStatusUpdateEvent{
		Kind:   "status-update",
		TaskID: taskID,
		Status: a2a.TaskStatus{State: state, Message: &a2a.Message{Role: "agent", Parts: parts}},
	}})
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	core.handleStatusEvent(t.Context(), &broker.Message{Topic: "test-ns/a2a/v1/gateway/status/test-gw/" + taskID, Payload: payload})
}

func workflowWaitingPart(until string) a2a.Part {
	return a2a.NewDataPart(a2a.WorkflowWaitingData{Type: string(a2a.SignalWorkflowWaiting), Until: until})
}

func emitWorkflowWaiting(t *testing.T, core *GatewayCore, taskID, until string) {
	t.Helper()
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, workflowWaitingPart(until))
}

func registeredTimedTask(t *testing.T, core *GatewayCore) string {
	t.Helper()
	taskID := idgen.New()
	if err := core.tasks.Register(taskID, "workflow_a", "u1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	core.startTaskTimeout(taskID)
	return taskID
}

func hardDeadlineOf(t *testing.T, core *GatewayCore, taskID string) time.Time {
	t.Helper()
	if !onlyHardTimeoutArmed(core, taskID) {
		next, tiers, armed := armedTimerTiers(core, taskID)
		t.Fatalf("want the hard timeout alone, got armed %v with %d tiers (next %s)", armed, tiers, next)
	}
	core.taskTimers.mu.Lock()
	defer core.taskTimers.mu.Unlock()
	return core.taskTimers.timers[taskID].hardDeadline
}

func assertDeadlineNear(t *testing.T, got, want time.Time) {
	t.Helper()
	if d := got.Sub(want); d < -3*time.Second || d > 3*time.Second {
		t.Errorf("hard deadline = %s, want about %s", got, want)
	}
}

func TestHandleStatusEvent_AWorkflowWaitingUntilALaterTimeHoldsTheTaskOneHardTimeoutPastIt(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	until := time.Now().Add(3 * time.Hour)

	emitWorkflowWaiting(t, core, taskID, until.UTC().Format(time.RFC3339))

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), until.Add(time.Hour))
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil/1000 != until.Unix() {
		t.Errorf("the task must record the wait, got %+v", info)
	}
}

func TestHandleStatusEvent_AWorkflowWaitingUntilAPastTimeKeepsTheConfiguredHardTimeout(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)

	emitWorkflowWaiting(t, core, taskID, time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339))

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(time.Hour))
}

func TestHandleStatusEvent_AWorkflowWaitingWithNoBoundHoldsTheTaskForTheLongestWait(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)

	emitWorkflowWaiting(t, core, taskID, "")

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(maxTaskWait+time.Hour))
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil != store.WaitUnbounded {
		t.Errorf("the task must record a wait with no bound, got %+v", info)
	}
}

func TestHandleStatusEvent_AWorkflowWaitingFarInTheFutureIsCappedAtTheLongestWait(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)

	emitWorkflowWaiting(t, core, taskID, "9999-12-31T23:59:59Z")

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(maxTaskWait+time.Hour))
}

func TestHandleStatusEvent_AWorkflowWaitingWithAnUnreadableUntilIsTreatedAsActivity(t *testing.T) {
	t.Parallel()
	for name, until := range map[string]any{
		"not a time":    "next tuesday",
		"empty":         "",
		"a number":      1.8e12,
		"null":          nil,
		"the epoch":     "1970-01-01T00:00:00Z",
		"before epoch":  "1969-07-20T20:17:00Z",
		"not RFC 3339":  "2030-01-01",
		"a JSON object": map[string]any{"at": "2030-01-01T00:00:00Z"},
	} {
		t.Run(name, func(t *testing.T) {
			core := longWaitGateway(t)
			taskID := registeredTimedTask(t, core)

			emitStatusParts(t, core, taskID, a2a.TaskStateWorking,
				a2a.NewDataPart(map[string]any{"type": string(a2a.SignalWorkflowWaiting), "until": until}))

			if _, tiers, armed := armedTimerTiers(core, taskID); !armed || tiers != 2 {
				t.Errorf("want both timeouts re-armed, got armed %v with %d tiers", armed, tiers)
			}
			if info := core.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
				t.Errorf("an unreadable until must not record a wait, got %+v", info)
			}
		})
	}
}

func TestHandleStatusEvent_AFinalStatusCarryingAWorkflowWaitingEndsTheTimers(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	payload, err := json.Marshal(a2a.Response{Result: &a2a.TaskStatusUpdateEvent{
		Kind:   "status-update",
		TaskID: taskID,
		Final:  true,
		Status: a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: &a2a.Message{Role: "agent", Parts: []a2a.Part{workflowWaitingPart("")}}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	core.handleStatusEvent(t.Context(), &broker.Message{Topic: "test-ns/a2a/v1/gateway/status/test-gw/" + taskID, Payload: payload})

	if idleTimerArmed(core, taskID) {
		t.Error("a final status must end the task's timers even when it carries a workflow wait")
	}
}

func TestSubmitUserInputResponse_KeepsTheRunsWaitUntilItsNextEvent(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := "task-wait-answered"
	if err := core.tasks.Register(taskID, "agent-x", "u1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	emitInputRequired(t, core, taskID, "req-approve")
	until := time.Now().Add(6 * time.Hour)
	emitWorkflowWaiting(t, core, taskID, until.UTC().Format(time.RFC3339))

	resp := a2a.UserInputResponseData{Type: "user_input_response", RequestID: "req-approve", Status: "answered"}
	if err := core.SubmitUserInputResponse(t.Context(), "agent-x", taskID, resp, auth.NewTestSubject(auth.SubjectFields{UserID: "u1"})); err != nil {
		t.Fatalf("SubmitUserInputResponse: %v", err)
	}

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), until.Add(time.Hour))
	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, a2a.NewTextPart("approved, carrying on"))
	if _, tiers, armed := armedTimerTiers(core, taskID); !armed || tiers != 2 {
		t.Errorf("want both timeouts back after the run's next event, got armed %v with %d tiers", armed, tiers)
	}
}

func TestHandleStatusEvent_ActivityAfterAWorkflowWaitEndsTheWait(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	emitWorkflowWaiting(t, core, taskID, "")

	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, a2a.NewTextPart("the timer fired"))

	if _, tiers, armed := armedTimerTiers(core, taskID); !armed || tiers != 2 {
		t.Errorf("want both timeouts back, got armed %v with %d tiers", armed, tiers)
	}
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
		t.Errorf("the wait must be cleared, got %+v", info)
	}
}

func TestHandleStatusEvent_AnInputRequestThatExpiresLaterHoldsTheTaskOneHardTimeoutPastItsExpiry(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	expires := time.Now().Add(5 * time.Hour)

	emitStatusParts(t, core, taskID, a2a.TaskStateInputNeeded, a2a.NewDataPart(map[string]any{
		"type": "user_input_request", "request_id": "req-long", "expires_at": expires.UTC().Format(time.RFC3339),
	}))

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), expires.Add(time.Hour))
}

func TestHandleStatusEvent_ActivityWhileAnInputRequestIsOpenKeepsItsExpiry(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)
	expires := time.Now().Add(5 * time.Hour)
	emitStatusParts(t, core, taskID, a2a.TaskStateInputNeeded, a2a.NewDataPart(map[string]any{
		"type": "user_input_request", "request_id": "req-long", "expires_at": expires.UTC().Format(time.RFC3339),
	}))

	emitStatusParts(t, core, taskID, a2a.TaskStateWorking, a2a.NewTextPart("still thinking"))

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), expires.Add(time.Hour))
}

func TestHandleStatusEvent_AnInputRequestWithNoExpiryKeepsTheConfiguredHardTimeout(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	taskID := registeredTimedTask(t, core)

	emitInputRequired(t, core, taskID, "req-plain")

	assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(time.Hour))
	if info := core.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
		t.Errorf("an input request with no expiry must not record a wait, got %+v", info)
	}
}

func TestActiveSweepTakesAWorkflowWaitWithItsStretchedHardTimeout(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	active.cfg.TaskHardTimeoutSeconds = 3600
	taskID := idgen.New()
	if err := standby.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(4 * time.Hour)
	untilMs := until.UnixMilli()
	standby.tasks.SetWaitUntil(taskID, &untilMs)

	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	assertDeadlineNear(t, hardDeadlineOf(t, active, taskID), until.Add(time.Hour))
}

func TestActiveSweepTakesAWorkflowWaitWithNoBoundWithTheLongestWait(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	active.cfg.TaskHardTimeoutSeconds = 3600
	taskID := idgen.New()
	if err := standby.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	unbounded := store.WaitUnbounded
	standby.tasks.SetWaitUntil(taskID, &unbounded)

	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))
	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	assertDeadlineNear(t, hardDeadlineOf(t, active, taskID), time.Now().Add(maxTaskWait+time.Hour))
}

func TestEventPathWaitOnTheDBRegistryStretchesTheHardTimeout(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	active.cfg.TaskHardTimeoutSeconds = 3600
	taskID := registeredTimedTask(t, active)
	until := time.Now().Add(3 * time.Hour)

	emitWorkflowWaiting(t, active, taskID, until.UTC().Format(time.RFC3339))

	assertDeadlineNear(t, hardDeadlineOf(t, active, taskID), until.Add(time.Hour))
}

func TestAFailedWaitUntilWriteIsKeptAcrossSweepsAndRetried(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()

	active.tasks.SetWaitUntil(taskID, &until)
	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	if info := active.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil != until {
		t.Fatalf("a sweep replaced the unwritten wait with the stale row, got %+v", info)
	}
	allowWaitUntilWrites(t, active)
	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	if rec := taskRow(t, active, taskID); rec.WaitUntil == nil || *rec.WaitUntil != until {
		t.Fatalf("row wait_until = %v, want the retried write", rec.WaitUntil)
	}
}

func TestEventPathWaitOnAStandbyTakesTheTaskAndRecordsTheWaitOnTheRow(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	taskID := idgen.New()
	if err := standby.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}

	emitWorkflowWaiting(t, active, taskID, "")

	if !active.tasks.Holds(taskID) {
		t.Fatal("the active instance must hold the task after the wait event")
	}
	rec, err := store.NewTaskRecordRepo(active.db, "test-gw").Get(t.Context(), taskID)
	if err != nil || rec == nil || rec.WaitUntil == nil || *rec.WaitUntil != store.WaitUnbounded {
		t.Fatalf("row wait_until = %v (%v), want the unbounded wait recorded", rec, err)
	}
}

func TestHeldTaskInALongWaitCountsAsWaiting(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	taskID := idgen.New()
	if err := standby.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	unbounded := store.WaitUnbounded
	standby.tasks.SetWaitUntil(taskID, &unbounded)

	held, ok := active.tasks.(taskRecordSweeper).takeAll(t.Context(), active.instanceID)
	if !ok || len(held) != 1 || !held[0].waiting {
		t.Errorf("held = %+v (%v), want the one task counted as waiting so a restart does not judge it lost", held, ok)
	}
}

func TestTheWaitCapBoundary(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		in, want time.Duration
	}{
		"just under the cap": {maxTaskWait - 24*time.Hour, maxTaskWait - 24*time.Hour},
		"just over the cap":  {maxTaskWait + 24*time.Hour, maxTaskWait},
	} {
		t.Run(name, func(t *testing.T) {
			core := longWaitGateway(t)
			taskID := registeredTimedTask(t, core)

			emitWorkflowWaiting(t, core, taskID, time.Now().Add(tc.in).UTC().Format(time.RFC3339))

			assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(tc.want+time.Hour))
		})
	}
}

func TestTheSweepSafetyNetArmsAHeldWaitWithItsStretchedHardTimeout(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	active.cfg.TaskHardTimeoutSeconds = 3600
	taskID := registeredTimedTask(t, active)
	until := time.Now().Add(3 * time.Hour)
	emitWorkflowWaiting(t, active, taskID, until.UTC().Format(time.RFC3339))
	active.cancelTaskTimeout(taskID)

	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	assertDeadlineNear(t, hardDeadlineOf(t, active, taskID), until.Add(time.Hour))
}

func TestAWaitEventOnAnInstanceThatDoesNotHoldTheTaskLeavesTheRowAlone(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)

	emitWorkflowWaiting(t, standby, taskID, time.Now().Add(3*time.Hour).UTC().Format(time.RFC3339))

	if rec := taskRow(t, active, taskID); rec.WaitUntil != nil {
		t.Errorf("an instance that does not hold the task wrote wait_until %d", *rec.WaitUntil)
	}
	if idleTimerArmed(standby, taskID) {
		t.Error("an instance armed a timer for a task it does not hold")
	}
}

func TestARefreshKeepsAnUnwrittenWait(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &until)

	active.holdTaskForEvent(taskID)

	if info := active.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil != until {
		t.Errorf("a refresh replaced the unwritten wait with the stale row: %+v", info)
	}
}

func TestAWaitEndedWhileItsWriteWasPendingIsNotResurrectedByTheRetry(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &until)
	allowWaitUntilWrites(t, active)

	active.tasks.SetWaitUntil(taskID, nil)
	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	if info := active.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
		t.Errorf("memory = %+v, want the ended wait", info)
	}
	if rec := taskRow(t, active, taskID); rec.WaitUntil != nil {
		t.Errorf("row wait_until = %d, want NULL: the retry replayed a superseded write", *rec.WaitUntil)
	}
}

func TestALandedRetryIsNotReappliedOverLaterRowChanges(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &until)
	allowWaitUntilWrites(t, active)
	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))
	if err := store.NewTaskRecordRepo(active.db, "test-gw").SetWaitUntil(t.Context(), taskID, nil); err != nil {
		t.Fatal(err)
	}

	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	if info := active.tasks.Get(taskID); info == nil || info.WaitUntil != nil {
		t.Errorf("memory = %+v, want it to follow the row once the retry landed", info)
	}
}

func TestAPendingWaitDiesWithItsTask(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &until)
	active.tasks.Remove(taskID)
	allowWaitUntilWrites(t, active)
	if err := active.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}

	active.takeAppTasks(t.Context(), active.tasks.(taskRecordSweeper))

	if rec := taskRow(t, active, taskID); rec.WaitUntil != nil {
		t.Errorf("a new task with a reused id inherited wait_until %d", *rec.WaitUntil)
	}
}

func TestAPendingWaitIsNotReplayedOntoARowAnotherInstanceHolds(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	stale := time.Now().Add(3 * time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &stale)
	allowWaitUntilWrites(t, active)
	if _, err := active.db.ExecContext(t.Context(),
		`UPDATE task_records SET gateway_instance_id = 'other-instance', wait_until = NULL WHERE task_id = ?`, taskID); err != nil {
		t.Fatal(err)
	}

	active.tasks.(*dbTaskRegistry).retryFailedWrites(t.Context())

	if rec := taskRow(t, active, taskID); rec.WaitUntil != nil {
		t.Errorf("an instance that lost the task overwrote the new holder's wait_until with %d", *rec.WaitUntil)
	}
	if hasPendingWait(active, taskID) {
		t.Error("the write for a task held elsewhere must be dropped, not kept for the next sweep")
	}
}

func TestAFailedWaitWriteForATaskThisInstanceDoesNotHoldIsNotKept(t *testing.T) {
	t.Parallel()
	active, standby := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	failWaitUntilWrites(t, active)
	until := time.Now().Add(3 * time.Hour).UnixMilli()

	standby.tasks.SetWaitUntil(taskID, &until)

	if hasPendingWait(standby, taskID) {
		t.Error("a failed wait_until write for a task this instance does not hold was kept for replay")
	}
}

func TestAWaitWriteHoldsItsTasksLockAndNoOtherTasksLock(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	reg := active.tasks.(*dbTaskRegistry)
	taskID := registeredDBTask(t, active)
	other := idOnAnotherWaitStripe(t, reg, taskID)
	held := 0
	reg.waits.lockedHook = func(id string) {
		if id != taskID {
			return
		}
		held++
		if own := reg.waits.stripeOf(taskID); own.TryLock() {
			own.Unlock()
			t.Error("a wait write ran without holding its task's lock")
		}
		if lock := reg.waits.stripeOf(other); lock.TryLock() {
			lock.Unlock()
		} else {
			t.Error("a wait write held the lock of a task on another stripe")
		}
	}
	until := time.Now().Add(3 * time.Hour).UnixMilli()

	reg.SetWaitUntil(taskID, &until)
	reg.mu.Lock()
	reg.pendingWaitUntilOrClear[taskID] = &until
	reg.mu.Unlock()
	reg.retryWaitUntilOf(t.Context(), taskID)

	if held != 2 {
		t.Errorf("wait writes run under the lock = %d, want the write and its retry", held)
	}
}

func idOnAnotherWaitStripe(t *testing.T, reg *dbTaskRegistry, taskID string) string {
	t.Helper()
	for range 1000 {
		if id := idgen.New(); reg.waits.stripeOf(id) != reg.waits.stripeOf(taskID) {
			return id
		}
	}
	t.Fatal("every task id maps to the same wait lock")
	return ""
}

func hasPendingWait(core *GatewayCore, taskID string) bool {
	reg := core.tasks.(*dbTaskRegistry)
	reg.mu.RLock()
	defer reg.mu.RUnlock()
	_, pending := reg.pendingWaitUntilOrClear[taskID]
	return pending
}

func registeredDBTask(t *testing.T, core *GatewayCore) string {
	t.Helper()
	taskID := idgen.New()
	if err := core.tasks.Register(taskID, "workflow_a", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	return taskID
}

func taskRow(t *testing.T, core *GatewayCore, taskID string) *store.TaskRecord {
	t.Helper()
	rec, err := store.NewTaskRecordRepo(core.db, "test-gw").Get(t.Context(), taskID)
	if err != nil || rec == nil {
		t.Fatalf("read the task row: %v, %v", rec, err)
	}
	return rec
}

func failWaitUntilWrites(t *testing.T, core *GatewayCore) {
	t.Helper()
	if dbURL := os.Getenv("SAM_TEST_GATEWAY_DB_URL"); strings.HasPrefix(dbURL, "postgres") {
		t.Skip("sqlite-only test: the write failure is injected with a SQLite trigger")
	}
	if _, err := core.db.ExecContext(t.Context(), `CREATE TRIGGER fail_wait_until BEFORE UPDATE OF wait_until ON task_records
		BEGIN SELECT RAISE(ABORT, 'injected wait_until failure'); END`); err != nil {
		t.Fatalf("create the failing trigger: %v", err)
	}
}

func allowWaitUntilWrites(t *testing.T, core *GatewayCore) {
	t.Helper()
	if _, err := core.db.ExecContext(t.Context(), `DROP TRIGGER fail_wait_until`); err != nil {
		t.Fatalf("drop the failing trigger: %v", err)
	}
}

func TestAWorkflowWaitWithNoHardTimeoutConfiguredArmsNoTimer(t *testing.T) {
	t.Parallel()
	core := longWaitGateway(t)
	core.cfg.TaskHardTimeoutSeconds = 0
	taskID := registeredTimedTask(t, core)

	emitWorkflowWaiting(t, core, taskID, time.Now().Add(3*time.Hour).UTC().Format(time.RFC3339))

	if next, tiers, armed := armedTimerTiers(core, taskID); armed {
		t.Errorf("a wait with no hard timeout configured armed %d tiers (next %s), want no timer", tiers, next)
	}
}

func TestAnInputRequestDuringAWorkflowWaitKeepsTheLaterWait(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for name, tc := range map[string]struct {
		wait, expires, want time.Time
		unbounded           bool
	}{
		"a long wait then a shorter expiry": {
			wait: now.Add(5 * time.Hour), expires: now.Add(2 * time.Hour), want: now.Add(5 * time.Hour),
		},
		"a short wait then a longer expiry": {
			wait: now.Add(2 * time.Hour), expires: now.Add(5 * time.Hour), want: now.Add(5 * time.Hour),
		},
		"a wait with no bound then an expiry": {
			unbounded: true, expires: now.Add(2 * time.Hour),
		},
	} {
		t.Run(name, func(t *testing.T) {
			core := longWaitGateway(t)
			taskID := registeredTimedTask(t, core)
			until := ""
			if !tc.unbounded {
				until = tc.wait.UTC().Format(time.RFC3339)
			}
			emitWorkflowWaiting(t, core, taskID, until)

			emitStatusParts(t, core, taskID, a2a.TaskStateInputNeeded, a2a.NewDataPart(map[string]any{
				"type": "user_input_request", "request_id": "req-during-wait", "expires_at": tc.expires.UTC().Format(time.RFC3339),
			}))

			info := core.tasks.Get(taskID)
			if info == nil || info.WaitUntil == nil {
				t.Fatalf("the task lost its wait: %+v", info)
			}
			if tc.unbounded {
				if *info.WaitUntil != store.WaitUnbounded {
					t.Errorf("wait until = %d, want the wait with no bound kept", *info.WaitUntil)
				}
				assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), time.Now().Add(maxTaskWait+time.Hour))
				return
			}
			if *info.WaitUntil/1000 != tc.want.Unix() {
				t.Errorf("wait until = %s, want %s", time.UnixMilli(*info.WaitUntil), tc.want)
			}
			assertDeadlineNear(t, hardDeadlineOf(t, core, taskID), tc.want.Add(time.Hour))
		})
	}
}

func TestAHeldTaskInAWorkflowWaitPicksUpTheRowsNewWaitOnItsNextEvent(t *testing.T) {
	t.Parallel()
	active, _ := twoGatewayInstances(t)
	taskID := registeredDBTask(t, active)
	first := time.Now().Add(time.Hour).UnixMilli()
	active.tasks.SetWaitUntil(taskID, &first)
	later := time.Now().Add(6 * time.Hour).UnixMilli()
	if err := store.NewTaskRecordRepo(active.db, "test-gw").SetWaitUntil(t.Context(), taskID, &later); err != nil {
		t.Fatal(err)
	}

	active.holdTaskForEvent(taskID)

	if info := active.tasks.Get(taskID); info == nil || info.WaitUntil == nil || *info.WaitUntil != later {
		t.Errorf("held task = %+v, want the row's new wait until %d", info, later)
	}
}
