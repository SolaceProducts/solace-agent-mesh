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
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const (
	takeoverAcceptAnswer   = "AcceptAnswer"
	takeoverRetake         = "Retake"
	takeoverTakeOverParked = "TakeOverParked"

	keptMessageLog       = "keeping the message until the database takes writes again"
	stillUnavailableLog  = "the database is still unavailable"
	stayedUnavailableLog = "the database has stayed unavailable"
	stoppedWaitingLog    = "stopped waiting for the database because the workflow is stopping"
	errorLevelLog        = "level=ERROR"
	warnLevelLog         = "level=WARN"
)

var errDatabaseUnreachable = &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}

type storeAwayForProbes struct {
	runTakeoverStore
	cause        error
	onlyCall     string
	probesAway   int32
	duringOutage func()
	duringCall   func()

	probes atomic.Int32
	back   atomic.Bool
}

func (s *storeAwayForProbes) away(call string) bool {
	away := !s.back.Load() && (s.onlyCall == "" || s.onlyCall == call)
	if away && s.duringCall != nil {
		s.duringCall()
	}
	return away
}

func (s *storeAwayForProbes) AcceptAnswer(ctx context.Context, workflowName, requestID, claimStatus, answerJSON string) (wfstore.AnswerResult, error) {
	if s.away(takeoverAcceptAnswer) {
		return wfstore.AnswerResult{}, s.cause
	}
	return s.runTakeoverStore.AcceptAnswer(ctx, workflowName, requestID, claimStatus, answerJSON)
}

func (s *storeAwayForProbes) Retake(ctx context.Context, executionID, heldBy, closedStatus string) (*wfstore.WorkflowRun, int64, error) {
	if s.away(takeoverRetake) {
		return nil, 0, s.cause
	}
	return s.runTakeoverStore.Retake(ctx, executionID, heldBy, closedStatus)
}

func (s *storeAwayForProbes) TakeOverParked(ctx context.Context, workflowName, executionID, heldBy string) (*wfstore.WorkflowRun, bool, error) {
	if s.away(takeoverTakeOverParked) {
		return nil, false, s.cause
	}
	return s.runTakeoverStore.TakeOverParked(ctx, workflowName, executionID, heldBy)
}

func (s *storeAwayForProbes) AcceptsWrites(ctx context.Context) error {
	if s.probes.Add(1) <= s.probesAway {
		if s.duringOutage != nil {
			s.duringOutage()
		}
		return s.cause
	}
	s.back.Store(true)
	return s.runTakeoverStore.AcceptsWrites(ctx)
}

func loseStoreFor(w *WorkflowInstance, probesAway int32, onlyCall string, duringOutage func()) *storeAwayForProbes {
	var reachable runTakeoverStore = w.runRepo()
	if paused := w.runStore(); paused != nil {
		reachable = paused
	}
	store := &storeAwayForProbes{
		runTakeoverStore: reachable,
		cause:            errDatabaseUnreachable,
		onlyCall:         onlyCall,
		probesAway:       probesAway,
		duringOutage:     duringOutage,
	}
	w.runTakeovers = store
	w.storeOutageWaits = []time.Duration{time.Millisecond}
	return store
}

func (c *settleCounter) settles() int { return c.acks.acks() + c.nacks.acks() }

func (c *settleCounter) message(id, topic string, payload []byte, redelivered bool) *broker.Message {
	msg := broker.NewRedeliverableMessage(id, topic, payload, func() { c.acks.n.Add(1) }, func() { c.nacks.n.Add(1) })
	msg.Redelivered = redelivered
	return msg
}

func approvalPayload(requestID string) []byte {
	payload, _ := json.Marshal(a2a.UserInputResponseData{
		Type: string(a2a.SignalUserInputResponse), RequestID: requestID, Status: "answered",
		Data: map[string]any{"approved": true},
	})
	return payload
}

func approvalFromQueue(w *WorkflowInstance, requestID string, settled *settleCounter, redelivered bool) *broker.Message {
	return settled.message("a-"+requestID, a2a.NotifyResponseTopic(w.cfg.Namespace, w.cfg.Name, requestID), approvalPayload(requestID), redelivered)
}

func TestStoreOutage_AnAnswerThatCannotBeRecordedIsKeptUntilTheDatabaseAnswersAndThenApplied(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                 string
		errorAfter           time.Duration
		wantStillUnavailable int
		wantStayed           int
	}{
		{
			name:                 "an outage shorter than a minute logs warnings only",
			errorAfter:           defaultStoreOutageErrorAfter,
			wantStillUnavailable: 2,
		},
		{
			name:                 "an outage that outlasts the limit is reported as an error once and the answer is still kept",
			errorAfter:           time.Nanosecond,
			wantStillUnavailable: 1,
			wantStayed:           1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := newHILWorkflow(t, gatedCallNode())
			b, recB, brkB := newPeer(t, a)
			replies := subscribed(t, brkB, requestAckReplyTo)
			requestID, executionID := parkedTask(t, a, "task-answer-in-outage")
			var settled settleCounter
			settledDuringOutage := 0
			store := loseStoreFor(b, 3, "", func() { settledDuringOutage += settled.settles() })
			b.storeOutageErrorAfter = tc.errorAfter
			logs := captureLogs(b)

			b.handleWorkflowHILResponse(t.Context(), approvalFromQueue(b, requestID, &settled, false))
			b.wg.Wait()

			if settledDuringOutage != 0 {
				t.Errorf("the answer was settled %d times while the database could not be reached, want it kept", settledDuringOutage)
			}
			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != 4 {
				t.Fatalf("nacks %d, acks %d after %d probes; want the answer returned once, after the fourth probe reached the database",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load())
			}
			if run := runRowOf(t, b, executionID); recB.executed() || run.Status != wfstore.RunParked {
				t.Fatalf("tool ran=%v, run = %s; want the run still parked until the answer is delivered again", recB.executed(), run.Status)
			}
			outageLogs := logs.String()
			if kept, still, stayed, errs := strings.Count(outageLogs, keptMessageLog), strings.Count(outageLogs, stillUnavailableLog),
				strings.Count(outageLogs, stayedUnavailableLog), strings.Count(outageLogs, errorLevelLog); kept != 1 ||
				still != tc.wantStillUnavailable || stayed != tc.wantStayed || errs != tc.wantStayed {
				t.Errorf("kept lines %d, still-unavailable warnings %d, stayed-unavailable errors %d, error lines %d; want 1, %d, %d, %d; logs:\n%s",
					kept, still, stayed, errs, tc.wantStillUnavailable, tc.wantStayed, tc.wantStayed, outageLogs)
			}
			if !strings.Contains(outageLogs, "requestID="+requestID) {
				t.Errorf("the outage lines do not name the request %s; logs:\n%s", requestID, outageLogs)
			}

			b.handleWorkflowHILResponse(t.Context(), approvalFromQueue(b, requestID, &settled, true))
			b.wg.Wait()

			if !recB.executed() {
				t.Error("the answer delivered again after the outage did not run the approved tool")
			}
			if got := finalState(t, brkB, replies); got != a2a.TaskStateCompleted {
				t.Errorf("final state = %q, want completed", got)
			}
			if run := runRowOf(t, b, executionID); run.Status != wfstore.RunEnded || settled.acks.acks() != 1 || settled.nacks.acks() != 1 {
				t.Errorf("run = %s with %d acks and %d nacks, want ended with the answer acknowledged once",
					run.Status, settled.acks.acks(), settled.nacks.acks())
			}
		})
	}
}

func TestStoreOutage_AnAnswerIsReturnedWithoutBeingKeptThroughAnOutage(t *testing.T) {
	t.Parallel()
	stopsTheAWE := func(stopAWE func(), _ chan struct{}) { stopAWE() }
	stopsTakingRequests := func(_ func(), intakeDone chan struct{}) { close(intakeDone) }
	for _, tc := range []struct {
		name          string
		cause         error
		probesAway    int32
		notRedelivers bool
		stopBefore    bool
		stopAt        int32
		stops         func(stopAWE func(), intakeDone chan struct{})
		wantProbes    int32
		wantErrors    int
		wantKept      int
		wantStopped   int
	}{
		{
			name:       "when the failure is not an unavailable database",
			cause:      errors.New("the answer does not fit the column"),
			probesAway: 1000,
			wantErrors: 1,
		},
		{
			name:       "when the call timed out and the database takes writes",
			cause:      fmt.Errorf("accept workflow answer: %w", context.DeadlineExceeded),
			wantProbes: 1,
			wantErrors: 1,
		},
		{
			name:          "when the event broker does not deliver a returned message again",
			cause:         errDatabaseUnreachable,
			probesAway:    1000,
			notRedelivers: true,
			wantErrors:    1,
		},
		{
			name:       "when the AWE is already stopping",
			cause:      errDatabaseUnreachable,
			probesAway: 1000,
			stopBefore: true,
			stops:      stopsTheAWE,
			wantErrors: 1,
		},
		{
			name:       "when the AWE has already stopped taking requests",
			cause:      errDatabaseUnreachable,
			probesAway: 1000,
			stopBefore: true,
			stops:      stopsTakingRequests,
			wantErrors: 1,
		},
		{
			name:        "once the AWE stops while the answer is kept",
			cause:       errDatabaseUnreachable,
			probesAway:  1000,
			stopAt:      2,
			stops:       stopsTheAWE,
			wantProbes:  2,
			wantKept:    1,
			wantStopped: 1,
		},
		{
			name:        "once the AWE stops taking requests while the answer is kept",
			cause:       errDatabaseUnreachable,
			probesAway:  1000,
			stopAt:      2,
			stops:       stopsTakingRequests,
			wantProbes:  2,
			wantKept:    1,
			wantStopped: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := newHILWorkflow(t, gatedCallNode())
			b, recB, _ := newPeer(t, a)
			requestID, executionID := parkedTask(t, a, "task-answer-returned")
			ctx, stopAWE := context.WithCancel(t.Context())
			defer stopAWE()
			b.requestIntakeDone = make(chan struct{})
			var store *storeAwayForProbes
			store = loseStoreFor(b, tc.probesAway, takeoverAcceptAnswer, func() {
				if store.probes.Load() == tc.stopAt {
					tc.stops(stopAWE, b.requestIntakeDone)
				}
			})
			store.cause = tc.cause
			b.storeOutageWaits = []time.Duration{time.Millisecond, time.Hour}
			if tc.stopBefore {
				tc.stops(stopAWE, b.requestIntakeDone)
			}
			logs := captureLogs(b)
			var settled settleCounter
			msg := approvalFromQueue(b, requestID, &settled, false)
			if tc.notRedelivers {
				msg = broker.NewDeliveredMessage(msg.ID, msg.Topic, msg.Payload, func() { settled.acks.n.Add(1) }, func() { settled.nacks.n.Add(1) })
			}

			returned := make(chan struct{})
			go func() {
				defer close(returned)
				b.handleWorkflowHILResponse(ctx, msg)
			}()
			select {
			case <-returned:
			case <-time.After(5 * time.Second):
				t.Fatal("the answer was still kept after 5 s")
			}

			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != tc.wantProbes {
				t.Errorf("nacks %d, acks %d after %d probes; want the answer returned once after %d probes",
					settled.nacks.acks(), settled.acks.acks(), store.probes.Load(), tc.wantProbes)
			}
			if run := runRowOf(t, b, executionID); recB.executed() || run.Status != wfstore.RunParked {
				t.Errorf("tool ran=%v, run = %s; want the run left parked", recB.executed(), run.Status)
			}
			got := logs.String()
			if errs, kept, stopped := strings.Count(got, errorLevelLog), strings.Count(got, keptMessageLog), strings.Count(got, stoppedWaitingLog); errs != tc.wantErrors ||
				kept != tc.wantKept || stopped != tc.wantStopped {
				t.Errorf("error lines %d, kept lines %d, stopped-waiting lines %d; want %d, %d, %d; logs:\n%s",
					errs, kept, stopped, tc.wantErrors, tc.wantKept, tc.wantStopped, got)
			}
			if tc.wantErrors == 1 && !strings.Contains(got, "could not record the answer; returning it to the queue") {
				t.Errorf("the error line is not the one that names the answer that could not be recorded; logs:\n%s", got)
			}
		})
	}
}

func TestStoreOutage_AnAnswerDeliveredAgainAfterItsAWEDiedIsKeptWhileTheRunCannotBeRetaken(t *testing.T) {
	t.Parallel()
	a, _ := newHILWorkflow(t, gatedCallNode(), afterNode())
	dead, recDead, _ := newPeer(t, a)
	requestID, executionID := parkedTask(t, a, "task-retake-in-outage")
	var deadSettled settleCounter
	dead.handleWorkflowHILResponse(t.Context(), approvalFromQueue(dead, requestID, &deadSettled, false))
	dead.wg.Wait()
	if !recDead.executed() || deadSettled.settles() != 0 {
		t.Fatalf("first AWE: tool ran=%v, answer settled %d times; want the run continued and the answer held",
			recDead.executed(), deadSettled.settles())
	}

	survivor, recSurvivor, _ := newPeer(t, a)
	var settled settleCounter
	settledDuringOutage := 0
	store := loseStoreFor(survivor, 2, takeoverRetake, func() { settledDuringOutage += settled.settles() })
	logs := captureLogs(survivor)

	survivor.handleWorkflowHILResponse(t.Context(), approvalFromQueue(survivor, requestID, &settled, true))
	survivor.wg.Wait()

	if settledDuringOutage != 0 || settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != 3 {
		t.Fatalf("settled %d times during the outage, then nacks %d, acks %d after %d probes; want the answer kept and returned once after the third probe",
			settledDuringOutage, settled.nacks.acks(), settled.acks.acks(), store.probes.Load())
	}
	if recSurvivor.executed() || survivor.residentByID(executionID) != nil {
		t.Fatalf("tool ran=%v, run resident=%v on the surviving AWE; want neither before the answer is delivered again",
			recSurvivor.executed(), survivor.residentByID(executionID) != nil)
	}
	if got := logs.String(); strings.Count(got, keptMessageLog) != 1 || strings.Contains(got, errorLevelLog) ||
		!strings.Contains(got, "executionID="+executionID) || !strings.Contains(got, "heldBy="+requestID) {
		t.Errorf("want one kept line that names the run and its holder and no error line; logs:\n%s", got)
	}

	survivor.handleWorkflowHILResponse(t.Context(), approvalFromQueue(survivor, requestID, &settled, true))
	survivor.wg.Wait()

	if !recSurvivor.executed() || survivor.residentByID(executionID) == nil {
		t.Errorf("tool ran=%v, run resident=%v on the surviving AWE; want the run continued there",
			recSurvivor.executed(), survivor.residentByID(executionID) != nil)
	}
}

func TestStoreOutage_AnEventForAParkedRunIsKeptUntilTheDatabaseAnswersAndThenApplied(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		park    func(t *testing.T) (*WorkflowInstance, string)
		event   func(w *WorkflowInstance, executionID string, settled *settleCounter, redelivered bool) *broker.Message
		deliver func(t *testing.T, w *WorkflowInstance, msg *broker.Message)
	}{
		{
			name: "a deadline",
			park: func(t *testing.T) (*WorkflowInstance, string) {
				w, _ := newHILWorkflow(t, gatedCallNode())
				_, executionID := parkedTask(t, w, "task-deadline-in-outage")
				return w, executionID
			},
			event: func(w *WorkflowInstance, executionID string, settled *settleCounter, redelivered bool) *broker.Message {
				return settled.message("deadline-m1", a2a.WorkflowDeadlineTopic(w.cfg.Namespace, w.cfg.Name, executionID), []byte("m1"), redelivered)
			},
			deliver: func(t *testing.T, w *WorkflowInstance, msg *broker.Message) { w.handleDeadline(t.Context(), msg) },
		},
		{
			name: "a wake",
			park: func(t *testing.T) (*WorkflowInstance, string) {
				w, _ := newDurableWaitWorkflow(t, map[string]any{"done": "yes"}, timerNode())
				executionID := startParked(t, w, "task-wake-in-outage")
				makeWakesDue(t, w, executionID)
				return w, executionID
			},
			event: func(w *WorkflowInstance, executionID string, settled *settleCounter, redelivered bool) *broker.Message {
				return settled.message("wake-m1", a2a.WorkflowWakeTopic(w.cfg.Namespace, w.cfg.Name, executionID), []byte("m1"), redelivered)
			},
			deliver: func(t *testing.T, w *WorkflowInstance, msg *broker.Message) { w.handleWakeMessage(t.Context(), msg) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, executionID := tc.park(t)
			var settled settleCounter
			settledDuringOutage := 0
			store := loseStoreFor(w, 2, "", func() { settledDuringOutage += settled.settles() })
			logs := captureLogs(w)

			tc.deliver(t, w, tc.event(w, executionID, &settled, false))
			w.wg.Wait()

			if settledDuringOutage != 0 || settled.nacks.acks() != 1 || settled.acks.acks() != 0 || store.probes.Load() != 3 {
				t.Fatalf("settled %d times during the outage, then nacks %d, acks %d after %d probes; want the message kept and returned once after the third probe",
					settledDuringOutage, settled.nacks.acks(), settled.acks.acks(), store.probes.Load())
			}
			if got := runRowOf(t, w, executionID).Status; got != wfstore.RunParked {
				t.Fatalf("run = %s after the outage, want it still parked until the message is delivered again", got)
			}
			if got := logs.String(); strings.Count(got, keptMessageLog) != 1 || strings.Count(got, warnLevelLog) != 2 || strings.Contains(got, errorLevelLog) ||
				!strings.Contains(got, "executionID="+executionID) {
				t.Errorf("want one kept line and one still-unavailable warning that name the run, and no error line; logs:\n%s", got)
			}

			tc.deliver(t, w, tc.event(w, executionID, &settled, true))
			w.wg.Wait()

			if run := runRowOf(t, w, executionID); run.Status != wfstore.RunEnded || settled.acks.acks() != 1 || settled.nacks.acks() != 1 {
				t.Errorf("run = %s with %d acks and %d nacks, want ended with the message acknowledged once",
					run.Status, settled.acks.acks(), settled.nacks.acks())
			}
		})
	}
}

func TestStoreOutage_AWorkflowBuiltForProductionKeepsMessagesWithABackoffThatGrowsToSeconds(t *testing.T) {
	t.Parallel()
	w := NewWorkflowInstance(&WorkflowConfig{Name: "kept-by-default", Namespace: "test-ns"})

	waits := w.storeOutageWaits
	if len(waits) == 0 {
		t.Fatal("no waits between probes, want messages kept through a database outage")
	}
	if waits[0] < 10*time.Millisecond || !slices.IsSorted(waits) {
		t.Errorf("waits %v, want a first wait of at least 10ms that never shrinks", waits)
	}
	if last := waits[len(waits)-1]; last < time.Second || last > 30*time.Second {
		t.Errorf("longest wait %v, want between 1s and 30s", last)
	}
	if w.storeOutageErrorAfter != time.Minute {
		t.Errorf("error reported after %v, want after a minute", w.storeOutageErrorAfter)
	}
}
