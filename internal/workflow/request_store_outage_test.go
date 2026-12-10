// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const (
	takeoverSettleTaskRequest = "SettleTaskRequest"

	startingTheRunLog = "starting the run"
	startingItOverLog = "starting it over"
	connectionLostLog = "the database connection failed while the stored run of a redelivered request was read or taken over"
)

var errCallCancelled = fmt.Errorf("retake workflow run: %w", context.Canceled)

type stopSignal string

const (
	intakePaused        stopSignal = "intake paused"
	instanceStopping    stopSignal = "instance stopping"
	processExitBegun    stopSignal = "process exit begun"
	undeployInProgress  stopSignal = "undeploy in progress"
	undeployAtExit      stopSignal = "undeploy while the process exits"
	cancelledDuringCall stopSignal = "cancelled during the call"
)

func (a *checkpointAWE) markStopping() {
	a.w.executionsMu.Lock()
	a.w.stopping = true
	a.w.executionsMu.Unlock()
}

func (a *checkpointAWE) signalStop(t *testing.T, signal stopSignal) {
	t.Helper()
	switch signal {
	case intakePaused:
		a.w.pauseRequestIntake(t.Context())
	case instanceStopping:
		a.markStopping()
	case processExitBegun:
		a.w.processStopping.Store(true)
	case undeployInProgress:
		a.w.undeploying.Store(true)
		a.markStopping()
	case undeployAtExit:
		a.w.undeploying.Store(true)
		a.w.processStopping.Store(true)
		a.markStopping()
	}
}

func (a *checkpointAWE) answeredAsStopped(taskID string) bool {
	for _, m := range a.brk.snapshot() {
		var resp a2a.Response
		if m.Topic != checkpointReplyTo || json.Unmarshal(m.Payload, &resp) != nil || resp.Error == nil {
			continue
		}
		if resp.ID == taskID && strings.Contains(resp.Error.Message, workflowInstanceStoppedMsg) {
			return true
		}
	}
	return false
}

func (s *storeAwayForProbes) SettleTaskRequest(ctx context.Context, taskID, closedStatus string, restore bool) (wfstore.RequestResult, error) {
	if s.away(takeoverSettleTaskRequest) {
		return wfstore.RequestResult{}, s.cause
	}
	return s.runTakeoverStore.SettleTaskRequest(ctx, taskID, closedStatus, restore)
}

func requestFromQueue(taskID string, settled *settleCounter, redelivered bool) (*a2a.Request, *broker.Message) {
	req, bmsg := authzTaskMessage(taskID, a2a.UserProperties{
		UserID: "alice", ReplyTo: checkpointReplyTo, A2AStatusTopic: checkpointStatusTopic,
	})
	msg := settled.message("m-"+taskID, "", bmsg.Payload, redelivered)
	msg.UserProperties = bmsg.UserProperties
	return req, msg
}

func requireRunStillHeld(t *testing.T, a *checkpointAWE, taskID string) {
	t.Helper()
	run, err := a.w.checkpointStore().LiveRunForTask(t.Context(), "four-steps", taskID)
	if err != nil || run == nil || run.Status != wfstore.RunHeld || run.HeldBy != wfstore.HeldByRequest {
		t.Fatalf("stored run = %+v, %v; want it still held by its request", run, err)
	}
}

func TestStoreOutage_ARequestDeliveredAgainWhileItsStoredRunCannotBeReachedIsKeptAndThenContinuesTheRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		taskID   string
		onlyCall string
	}{
		{name: "the stored run cannot be read", taskID: "019e0000-0000-7000-8000-00000c0da001", onlyCall: takeoverSettleTaskRequest},
		{name: "the stored run cannot be taken over", taskID: "019e0000-0000-7000-8000-00000c0da002", onlyCall: takeoverRetake},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			cancels := session.NewMemoryStore()
			inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, tc.taskID)
			var logs syncBuffer
			survivor := checkpointAWEWithCancels(t, dbURL, cancels, &logs)
			var settled settleCounter
			settledDuringOutage := 0
			store := loseStoreFor(survivor.w, 3, tc.onlyCall, func() { settledDuringOutage += settled.settles() })

			req, msg := requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(t.Context(), *req, msg)

			if settledDuringOutage != 0 {
				t.Errorf("the request was settled %d times while the database could not be reached, want it kept", settledDuringOutage)
			}
			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != 4 {
				t.Fatalf("nacks %d, acks %d after %d probes; want the request returned once, after the fourth probe reached the database",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load())
			}
			if executionFor(survivor.w, tc.taskID) != nil || survivor.sendsTo("agent1") != 0 || survivor.sendsTo("agent2") != 0 {
				t.Fatalf("resident=%v, first step sent %d times, second %d times; want no run started while the stored run could not be reached",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"), survivor.sendsTo("agent2"))
			}
			requireRunStillHeld(t, survivor, tc.taskID)
			outageLogs := logs.String()
			if kept, started := strings.Count(outageLogs, keptMessageLog),
				strings.Count(outageLogs, startingTheRunLog)+strings.Count(outageLogs, startingItOverLog); kept != 1 || started != 0 {
				t.Errorf("kept lines %d, start-over lines %d; want 1 and 0; logs:\n%s", kept, started, outageLogs)
			}
			if !strings.Contains(outageLogs, "taskID="+tc.taskID) {
				t.Errorf("the outage lines do not name the task %s; logs:\n%s", tc.taskID, outageLogs)
			}

			req, msg = requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(t.Context(), *req, msg)

			if executionFor(survivor.w, tc.taskID) == nil || survivor.sendsTo("agent1") != 0 {
				t.Fatalf("resident=%v, first step sent %d times; want the stored run continued from its second step",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"))
			}
			survivor.answerSubTask(t, inFlight, "output-of-n2")
			if got := survivor.sendsTo("agent3"); got != 1 {
				t.Errorf("third step sent %d times after the second step answered, want 1", got)
			}
			if settled.nacks.acks() != 1 {
				t.Errorf("nacks = %d, want only the one return after the outage", settled.nacks.acks())
			}
		})
	}
}

func TestStoreOutage_ARedeliveredRequestWhoseStoredRunLostItsConnectionIsReturnedEvenWhenTheDatabaseIsBackAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		taskID   string
		onlyCall string
	}{
		{name: "the connection failed while the stored run was read", taskID: "019e0000-0000-7000-8000-00000c0de001", onlyCall: takeoverSettleTaskRequest},
		{name: "the connection failed while the stored run was taken over", taskID: "019e0000-0000-7000-8000-00000c0de002", onlyCall: takeoverRetake},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			cancels := session.NewMemoryStore()
			inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, tc.taskID)
			var logs syncBuffer
			survivor := checkpointAWEWithCancels(t, dbURL, cancels, &logs)
			store := loseStoreFor(survivor.w, 0, tc.onlyCall, nil)
			var settled settleCounter

			req, msg := requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(t.Context(), *req, msg)

			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != 1 {
				t.Fatalf("nacks %d, acks %d after %d probes; want the request returned once after the one probe that reached the database",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load())
			}
			if executionFor(survivor.w, tc.taskID) != nil || survivor.sendsTo("agent1") != 0 || survivor.sendsTo("agent2") != 0 {
				t.Fatalf("resident=%v, first step sent %d times, second %d times; want no run started beside the stored one",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"), survivor.sendsTo("agent2"))
			}
			requireRunStillHeld(t, survivor, tc.taskID)
			returnLogs := logs.String()
			if returned, kept, started := strings.Count(returnLogs, connectionLostLog), strings.Count(returnLogs, keptMessageLog),
				strings.Count(returnLogs, startingTheRunLog)+strings.Count(returnLogs, startingItOverLog); returned != 1 || kept != 0 || started != 0 {
				t.Errorf("return lines %d, kept lines %d, start lines %d; want 1, 0 and 0; logs:\n%s", returned, kept, started, returnLogs)
			}
			if !logLineHas(returnLogs, connectionLostLog, warnLevelLog, "error=") {
				t.Errorf("the return line is not a warning that carries the error; logs:\n%s", returnLogs)
			}

			req, msg = requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(t.Context(), *req, msg)

			if executionFor(survivor.w, tc.taskID) == nil || survivor.sendsTo("agent1") != 0 {
				t.Fatalf("resident=%v, first step sent %d times; want the stored run continued from its second step",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"))
			}
			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 {
				t.Errorf("nacks %d, acks %d after the second delivery; want only the one return and the continued run still holding its request",
					settled.nacks.acks(), settled.acks.acks())
			}
			survivor.answerSubTask(t, inFlight, "output-of-n2")
			if got := survivor.sendsTo("agent3"); got != 1 {
				t.Errorf("third step sent %d times after the second step answered, want 1", got)
			}
		})
	}
}

func logLineHas(logs string, parts ...string) bool {
	for line := range strings.Lines(logs) {
		if !strings.Contains(line, parts[0]) {
			continue
		}
		matched := true
		for _, part := range parts[1:] {
			matched = matched && strings.Contains(line, part)
		}
		if matched {
			return true
		}
	}
	return false
}

func TestStoreOutage_ARequestWhoseReadLostItsConnectionWaitsTheLongestProbeWaitBeforeItIsReturned(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		taskID   string
		undeploy bool
	}{
		{name: "a stop ends the wait and the request is returned", taskID: "019e0000-0000-7000-8000-00000c0df001"},
		{name: "an undeploy ends the wait and the caller is answered", taskID: "019e0000-0000-7000-8000-00000c0df002", undeploy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			cancels := session.NewMemoryStore()
			killedWithItsSecondStepInFlight(t, dbURL, cancels, tc.taskID)
			var logs syncBuffer
			survivor := checkpointAWEWithCancels(t, dbURL, cancels, &logs)
			loseStoreFor(survivor.w, 0, takeoverSettleTaskRequest, nil)
			survivor.w.storeOutageWaits = []time.Duration{time.Millisecond, time.Hour}
			stopping, stop := context.WithCancel(t.Context())
			defer stop()
			var settled settleCounter
			req, msg := requestFromQueue(tc.taskID, &settled, true)

			handled := make(chan struct{})
			go func() {
				defer close(handled)
				survivor.w.handleTaskRequest(stopping, *req, msg)
			}()
			waitFor(t, "the warning that the request will be returned", func() bool {
				return strings.Contains(logs.String(), connectionLostLog)
			})
			if got := settled.settles(); got != 0 {
				t.Fatalf("the request was settled %d times before the wait ended, want it held for the longest wait", got)
			}
			if tc.undeploy {
				survivor.signalStop(t, undeployInProgress)
				stop()
			} else {
				survivor.signalStop(t, intakePaused)
			}
			select {
			case <-handled:
			case <-time.After(10 * time.Second):
				t.Fatal("the request was still held after the stop")
			}

			if executionFor(survivor.w, tc.taskID) != nil || survivor.sendsTo("agent1") != 0 {
				t.Errorf("resident=%v, first step sent %d times; want no run started",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"))
			}
			if tc.undeploy {
				if settled.nacks.acks() != 0 || settled.acks.acks() != 1 || !survivor.answeredAsStopped(tc.taskID) {
					t.Errorf("nacks %d, acks %d, answered as stopped %v; want the request acknowledged and answered, not returned to a queue the undeploy removes",
						settled.nacks.acks(), settled.acks.acks(), survivor.answeredAsStopped(tc.taskID))
				}
				return
			}
			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || survivor.answeredAsStopped(tc.taskID) {
				t.Errorf("nacks %d, acks %d, answered as stopped %v; want the request returned once without an answer",
					settled.nacks.acks(), settled.acks.acks(), survivor.answeredAsStopped(tc.taskID))
			}
			requireRunStillHeld(t, survivor, tc.taskID)
		})
	}
}

func TestStoreOutage_ARequestWhoseRunLookupFailsStartsTheRunWithoutBeingKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		taskID        string
		cause         error
		probesAway    int32
		firstDelivery bool
		notRedelivers bool
		intakePaused  bool
		wantProbes    int32
	}{
		{
			name:          "a first delivery",
			taskID:        "019e0000-0000-7000-8000-00000c0db001",
			cause:         errDatabaseUnreachable,
			probesAway:    3,
			firstDelivery: true,
		},
		{
			name:       "a failure that is not an outage",
			taskID:     "019e0000-0000-7000-8000-00000c0db002",
			cause:      errors.New("relation workflow_checkpoint does not exist"),
			probesAway: 3,
		},
		{
			name:       "a lookup that timed out while the database takes writes",
			taskID:     "019e0000-0000-7000-8000-00000c0db003",
			cause:      fmt.Errorf("settle workflow task request: %w", context.DeadlineExceeded),
			wantProbes: 1,
		},
		{
			name:          "a broker that does not deliver a returned request again",
			taskID:        "019e0000-0000-7000-8000-00000c0db004",
			cause:         errDatabaseUnreachable,
			probesAway:    3,
			notRedelivers: true,
		},
		{
			name:         "a failure that is not an outage on an AWE that stopped taking requests",
			taskID:       "019e0000-0000-7000-8000-00000c0db005",
			cause:        errors.New("relation workflow_checkpoint does not exist"),
			probesAway:   3,
			intakePaused: true,
		},
		{
			name:       "a cancelled lookup on an AWE that still takes requests",
			taskID:     "019e0000-0000-7000-8000-00000c0db007",
			cause:      errCallCancelled,
			probesAway: 3,
		},
		{
			name:          "a broker that does not deliver a returned request again on an AWE that stopped taking requests",
			taskID:        "019e0000-0000-7000-8000-00000c0db006",
			cause:         errDatabaseUnreachable,
			probesAway:    3,
			notRedelivers: true,
			intakePaused:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs syncBuffer
			awe := checkpointAWEWithCancels(t, sharedStoreURL(t), session.NewMemoryStore(), &logs)
			store := loseStoreFor(awe.w, tc.probesAway, takeoverSettleTaskRequest, nil)
			store.cause = tc.cause
			if tc.intakePaused {
				awe.w.pauseRequestIntake(t.Context())
			}
			var settled settleCounter
			req, msg := requestFromQueue(tc.taskID, &settled, !tc.firstDelivery)
			if tc.notRedelivers {
				notRedelivering := broker.NewDeliveredMessage(msg.ID, "", msg.Payload, func() { settled.acks.n.Add(1) }, func() { settled.nacks.n.Add(1) })
				notRedelivering.UserProperties = msg.UserProperties
				notRedelivering.Redelivered = true
				msg = notRedelivering
			}

			awe.w.handleTaskRequest(t.Context(), *req, msg)

			if got := store.probes.Load(); got != tc.wantProbes {
				t.Errorf("probes = %d, want %d", got, tc.wantProbes)
			}
			if executionFor(awe.w, tc.taskID) == nil || awe.sendsTo("agent1") != 1 || settled.nacks.acks() != 0 {
				t.Fatalf("resident=%v, first step sent %d times, nacks %d; want the run started and the request not returned",
					executionFor(awe.w, tc.taskID) != nil, awe.sendsTo("agent1"), settled.nacks.acks())
			}
			requestLogs := logs.String()
			if kept, started := strings.Count(requestLogs, keptMessageLog), strings.Count(requestLogs, startingTheRunLog); kept != 0 || started != 1 {
				t.Errorf("kept lines %d, start lines %d; want 0 and 1; logs:\n%s", kept, started, requestLogs)
			}
		})
	}
}

func TestStoreOutage_ARequestWhoseStoredRunAStoppingAWECannotReachIsReturnedWithoutStartingTheRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		taskID       string
		onlyCall     string
		cause        error
		stoppedBy    stopSignal
		stopAtProbe  int32
		databaseBack bool
		wantProbes   int32
	}{
		{
			name:      "it stopped taking requests before the lookup failed",
			taskID:    "019e0000-0000-7000-8000-00000c0dc001",
			onlyCall:  takeoverSettleTaskRequest,
			stoppedBy: intakePaused,
		},
		{
			name:      "it stopped taking requests before the takeover failed",
			taskID:    "019e0000-0000-7000-8000-00000c0dc002",
			onlyCall:  takeoverRetake,
			stoppedBy: intakePaused,
		},
		{
			name:        "it stops during the first probe after the lookup failed",
			taskID:      "019e0000-0000-7000-8000-00000c0dc003",
			onlyCall:    takeoverSettleTaskRequest,
			stopAtProbe: 1,
			wantProbes:  1,
		},
		{
			name:        "it stops during the first probe after the takeover failed",
			taskID:      "019e0000-0000-7000-8000-00000c0dc004",
			onlyCall:    takeoverRetake,
			stopAtProbe: 1,
			wantProbes:  1,
		},
		{
			name:        "it stops while a request whose lookup failed is kept",
			taskID:      "019e0000-0000-7000-8000-00000c0dc005",
			onlyCall:    takeoverSettleTaskRequest,
			stopAtProbe: 2,
			wantProbes:  2,
		},
		{
			name:        "it stops while a request whose takeover failed is kept",
			taskID:      "019e0000-0000-7000-8000-00000c0dc006",
			onlyCall:    takeoverRetake,
			stopAtProbe: 2,
			wantProbes:  2,
		},
		{
			name:      "the stop cancels its takeover call",
			taskID:    "019e0000-0000-7000-8000-00000c0dc007",
			onlyCall:  takeoverRetake,
			cause:     errCallCancelled,
			stoppedBy: cancelledDuringCall,
		},
		{
			name:         "it is stopping but still reads requests when the lookup failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc008",
			onlyCall:     takeoverSettleTaskRequest,
			stoppedBy:    instanceStopping,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "it is stopping but still reads requests when the takeover failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc009",
			onlyCall:     takeoverRetake,
			stoppedBy:    instanceStopping,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "it is stopping but still reads requests when the lookup timed out and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc00c",
			onlyCall:     takeoverSettleTaskRequest,
			cause:        fmt.Errorf("settle workflow task request: %w", context.DeadlineExceeded),
			stoppedBy:    instanceStopping,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "it stopped taking requests when the lookup timed out and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc00d",
			onlyCall:     takeoverSettleTaskRequest,
			cause:        fmt.Errorf("settle workflow task request: %w", context.DeadlineExceeded),
			stoppedBy:    intakePaused,
			databaseBack: true,
		},
		{
			name:         "its process began to exit when the lookup timed out and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc00e",
			onlyCall:     takeoverSettleTaskRequest,
			cause:        fmt.Errorf("settle workflow task request: %w", context.DeadlineExceeded),
			stoppedBy:    processExitBegun,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "its process began to exit but still reads requests when the lookup failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc00a",
			onlyCall:     takeoverSettleTaskRequest,
			stoppedBy:    processExitBegun,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "it is undeployed while its process exits, when the takeover failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dc00b",
			onlyCall:     takeoverRetake,
			stoppedBy:    undeployAtExit,
			databaseBack: true,
			wantProbes:   1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			cancels := session.NewMemoryStore()
			killedWithItsSecondStepInFlight(t, dbURL, cancels, tc.taskID)
			var logs syncBuffer
			survivor := checkpointAWEWithCancels(t, dbURL, cancels, &logs)
			stopping, stop := context.WithCancel(t.Context())
			defer stop()
			probesAway := int32(1000)
			if tc.databaseBack {
				probesAway = 0
			}
			var store *storeAwayForProbes
			store = loseStoreFor(survivor.w, probesAway, tc.onlyCall, func() {
				if store.probes.Load() == tc.stopAtProbe {
					stop()
				}
			})
			if tc.cause != nil {
				store.cause = tc.cause
			}
			if tc.stoppedBy == cancelledDuringCall {
				store.duringCall = stop
			}
			survivor.signalStop(t, tc.stoppedBy)
			var settled settleCounter

			req, msg := requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(stopping, *req, msg)

			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != tc.wantProbes {
				t.Fatalf("nacks %d, acks %d after %d probes; want the request returned once after %d probes",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load(), tc.wantProbes)
			}
			if executionFor(survivor.w, tc.taskID) != nil || survivor.sendsTo("agent1") != 0 {
				t.Errorf("resident=%v, first step sent %d times; want no run started by a stopping AWE",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"))
			}
			if survivor.answeredAsStopped(tc.taskID) {
				t.Error("the caller was told the workflow stopped, want the request left for another AWE without an answer")
			}
			requireRunStillHeld(t, survivor, tc.taskID)
			stopLogs := logs.String()
			if strings.Count(stopLogs, startingTheRunLog)+strings.Count(stopLogs, startingItOverLog) != 0 {
				t.Errorf("a stopping AWE logged that it starts the run; logs:\n%s", stopLogs)
			}
			if strings.Contains(stopLogs, connectionLostLog) {
				t.Errorf("a stopping AWE waited to return the request as if it still took requests; logs:\n%s", stopLogs)
			}
		})
	}
}

func TestStoreOutage_ARequestWhoseStoredRunCannotBeReachedDuringAnUndeployIsAnsweredAsStoppedInsteadOfReturned(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		taskID       string
		onlyCall     string
		cause        error
		stopAtProbe  int32
		duringCall   bool
		databaseBack bool
		wantProbes   int32
	}{
		{
			name:         "the lookup failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dd001",
			onlyCall:     takeoverSettleTaskRequest,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:         "the takeover failed and the database is back",
			taskID:       "019e0000-0000-7000-8000-00000c0dd002",
			onlyCall:     takeoverRetake,
			databaseBack: true,
			wantProbes:   1,
		},
		{
			name:        "the undeploy ends while a request whose lookup failed is kept",
			taskID:      "019e0000-0000-7000-8000-00000c0dd003",
			onlyCall:    takeoverSettleTaskRequest,
			stopAtProbe: 2,
			wantProbes:  2,
		},
		{
			name:        "the undeploy ends while a request whose takeover failed is kept",
			taskID:      "019e0000-0000-7000-8000-00000c0dd004",
			onlyCall:    takeoverRetake,
			stopAtProbe: 2,
			wantProbes:  2,
		},
		{
			name:       "the undeploy cancels its takeover call",
			taskID:     "019e0000-0000-7000-8000-00000c0dd005",
			onlyCall:   takeoverRetake,
			cause:      errCallCancelled,
			duringCall: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbURL := sharedStoreURL(t)
			cancels := session.NewMemoryStore()
			killedWithItsSecondStepInFlight(t, dbURL, cancels, tc.taskID)
			survivor := checkpointAWEWithCancels(t, dbURL, cancels, nil)
			undeploying, undeployEnds := context.WithCancel(t.Context())
			defer undeployEnds()
			probesAway := int32(1000)
			if tc.databaseBack {
				probesAway = 0
			}
			var store *storeAwayForProbes
			store = loseStoreFor(survivor.w, probesAway, tc.onlyCall, func() {
				if store.probes.Load() == tc.stopAtProbe {
					undeployEnds()
				}
			})
			if tc.cause != nil {
				store.cause = tc.cause
			}
			if tc.duringCall {
				store.duringCall = undeployEnds
			}
			survivor.signalStop(t, undeployInProgress)
			var settled settleCounter

			req, msg := requestFromQueue(tc.taskID, &settled, true)
			survivor.w.handleTaskRequest(undeploying, *req, msg)

			if settled.nacks.acks() != 0 || settled.acks.acks() != 1 || store.probes.Load() != tc.wantProbes {
				t.Fatalf("nacks %d, acks %d after %d probes; want the request acknowledged and not returned to a queue the undeploy removes, after %d probes",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load(), tc.wantProbes)
			}
			if !survivor.answeredAsStopped(tc.taskID) {
				t.Error("the caller got no terminal error saying the workflow stopped")
			}
			if executionFor(survivor.w, tc.taskID) != nil || survivor.sendsTo("agent1") != 0 {
				t.Errorf("resident=%v, first step sent %d times; want no run started by a workflow being undeployed",
					executionFor(survivor.w, tc.taskID) != nil, survivor.sendsTo("agent1"))
			}
		})
	}
}
