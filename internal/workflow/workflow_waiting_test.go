// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const waitingStatusTopic = "test/status/workflow-waiting"

func parkWatchingStatus(t *testing.T, w *WorkflowInstance, taskID string) broker.Queue {
	t.Helper()
	brk := w.svc.Broker()
	status := subscribed(t, brk, waitingStatusTopic)
	props := callerProps()
	props.A2AStatusTopic = waitingStatusTopic
	var acks ackCounter
	req, msg := deliveredRequestFor(taskID, props, &acks, false)
	w.handleTaskRequest(t.Context(), *req, msg)
	w.wg.Wait()
	if acks.acks() != 1 {
		t.Fatalf("request acks = %d, want 1: the run must have parked", acks.acks())
	}
	return status
}

func waitingAnnouncements(t *testing.T, brk broker.Broker, q broker.Queue) []a2a.WorkflowWaitingData {
	t.Helper()
	var got []a2a.WorkflowWaitingData
	for {
		wait := 2 * time.Second
		if len(got) > 0 {
			wait = 300 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(t.Context(), wait)
		msg, err := brk.Receive(ctx, q)
		cancel()
		if err != nil {
			return got
		}
		var resp struct {
			Result a2a.TaskStatusUpdateEvent `json:"result"`
		}
		if err := json.Unmarshal(msg.Payload, &resp); err != nil {
			t.Fatalf("status payload is not a status update: %s", msg.Payload)
		}
		if resp.Result.Final {
			t.Fatalf("a parked run published a final status: %s", msg.Payload)
		}
		for _, part := range resp.Result.Status.Message.Parts {
			data, _ := part.Data.(map[string]any)
			if data["type"] != string(a2a.SignalWorkflowWaiting) {
				continue
			}
			until, _ := data["until"].(string)
			got = append(got, a2a.WorkflowWaitingData{Type: string(a2a.SignalWorkflowWaiting), Until: until})
		}
	}
}

func onlyAnnouncedUntil(t *testing.T, announced []a2a.WorkflowWaitingData) string {
	t.Helper()
	if len(announced) != 1 {
		t.Fatalf("workflow_waiting announcements = %+v, want exactly one when the run parks", announced)
	}
	return announced[0].Until
}

func assertUntilNear(t *testing.T, until string, want time.Time) {
	t.Helper()
	at, err := time.Parse(time.RFC3339, until)
	if err != nil {
		t.Fatalf("until = %q, want an RFC 3339 time: %v", until, err)
	}
	if d := at.Sub(want); d < -2*time.Second || d > 2*time.Second {
		t.Errorf("until = %s, want about %s", at, want.UTC())
	}
}

func TestWorkflowWaiting_AParkedTimerRunAnnouncesWhenItWakes(t *testing.T) {
	t.Parallel()
	w, brk := newDurableWaitWorkflow(t, map[string]any{"done": "yes"}, timerNode())
	status := parkWatchingStatus(t, w, "task-waiting-timer")

	assertUntilNear(t, onlyAnnouncedUntil(t, waitingAnnouncements(t, brk, status)), time.Now().Add(time.Hour))
}

func TestWorkflowWaiting_AWaitWithNoTimeoutAnnouncesNoBound(t *testing.T) {
	t.Parallel()
	w, brk := newDurableWaitWorkflow(t, map[string]any{"done": "yes"}, waitNode(0))
	status := parkWatchingStatus(t, w, "task-waiting-signal")

	if until := onlyAnnouncedUntil(t, waitingAnnouncements(t, brk, status)); until != "" {
		t.Errorf("until = %q, want none: a wait with no timeout has no bound", until)
	}
}

func TestWorkflowWaiting_AWaitWithATimeoutAnnouncesTheTimeout(t *testing.T) {
	t.Parallel()
	w, brk := newDurableWaitWorkflow(t, map[string]any{"done": "yes"}, waitNode(5*time.Hour))
	status := parkWatchingStatus(t, w, "task-waiting-signal-timeout")

	assertUntilNear(t, onlyAnnouncedUntil(t, waitingAnnouncements(t, brk, status)), time.Now().Add(5*time.Hour))
}

func TestWorkflowWaiting_AnApprovalAnnouncesItsExpiry(t *testing.T) {
	t.Parallel()
	w, _ := newHILWorkflow(t, gatedCallNode())
	w.hilToolConfigs = map[string]tool.HILToolConfig{"gated_call": {RequireApproval: true, Timeout: 3 * time.Hour}}
	w.tools.SetHILConfigs(w.hilToolConfigs)
	status := parkWatchingStatus(t, w, "task-waiting-approval")

	assertUntilNear(t, onlyAnnouncedUntil(t, waitingAnnouncements(t, w.svc.Broker(), status)), time.Now().Add(3*time.Hour))
}

func TestParkedUntil_IsTheEarliestOfTheTimersThePauseExpiriesAndTheDeadline(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for _, tc := range []struct {
		name     string
		timers   []Timer
		pauses   map[string]parkedStep
		deadline time.Time
		want     time.Time
	}{
		{name: "nothing bounds the wait"},
		{
			name:   "a pause with no expiry adds no bound",
			pauses: map[string]parkedStep{"signal": {nodeID: "pay"}},
		},
		{
			name:   "the earliest timer",
			timers: []Timer{{Kind: TimerKindWake, NodeID: "late", FiresAt: now.Add(2 * time.Hour)}, {Kind: TimerKindWake, NodeID: "soon", FiresAt: now.Add(time.Hour)}},
			want:   now.Add(time.Hour),
		},
		{
			name:   "an approval expiring before the timer",
			timers: []Timer{{Kind: TimerKindWake, NodeID: "cool", FiresAt: now.Add(2 * time.Hour)}},
			pauses: map[string]parkedStep{"approval": {nodeID: "call", expiresAt: now.Add(30 * time.Minute)}},
			want:   now.Add(30 * time.Minute),
		},
		{
			name:     "the run's deadline before everything else",
			timers:   []Timer{{Kind: TimerKindWake, NodeID: "cool", FiresAt: now.Add(2 * time.Hour)}},
			deadline: now.Add(10 * time.Minute),
			want:     now.Add(10 * time.Minute),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewExecutionState("wf", "exec-until")
			state.Timers = tc.timers
			state.WorkflowDeadline = tc.deadline
			e := &DAGExecutor{state: state, parkedPauses: tc.pauses}
			if got := e.parkedUntilLocked(); !got.Equal(tc.want) {
				t.Errorf("parked until = %s, want %s", got, tc.want)
			}
		})
	}
}

type announceBroker struct {
	broker.Broker
	acks       *ackCounter
	guaranteed atomic.Int32
	ackedFirst atomic.Bool
	failing    atomic.Bool
}

func (b *announceBroker) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if topic == waitingStatusTopic {
		b.guaranteed.Add(1)
		if b.acks.acks() > 0 {
			b.ackedFirst.Store(true)
		}
		if b.failing.Load() {
			return errors.New("broker unavailable")
		}
	}
	return b.Broker.PublishGuaranteed(ctx, topic, msg)
}

type announceRetries struct {
	mu      sync.Mutex
	pending []func()
}

func (r *announceRetries) schedule(_ time.Duration, f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = append(r.pending, f)
}

func (r *announceRetries) fire() int {
	r.mu.Lock()
	due := r.pending
	r.pending = nil
	r.mu.Unlock()
	for _, f := range due {
		f()
	}
	return len(due)
}

type announcePark struct {
	w       *WorkflowInstance
	brk     *announceBroker
	acks    *ackCounter
	retries *announceRetries
	taskID  string
}

func parkOnAnnounceBroker(t *testing.T, taskID string, failing bool) announcePark {
	t.Helper()
	w, inner := newDurableWaitWorkflow(t, map[string]any{"done": "yes"}, timerNode())
	p := announcePark{w: w, acks: &ackCounter{}, retries: &announceRetries{}, taskID: taskID}
	p.brk = &announceBroker{Broker: inner, acks: p.acks}
	p.brk.failing.Store(failing)
	w.svc = servicesOn{Services: w.svc, brk: p.brk}
	w.announceAfter = p.retries.schedule
	props := callerProps()
	props.A2AStatusTopic = waitingStatusTopic
	req, msg := deliveredRequestFor(taskID, props, p.acks, false)
	w.handleTaskRequest(t.Context(), *req, msg)
	w.wg.Wait()
	return p
}

func TestWorkflowWaiting_TheAnnouncementIsGuaranteedAndPublishedBeforeTheAck(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-ok", false)

	if p.brk.guaranteed.Load() != 1 {
		t.Errorf("guaranteed announcements = %d, want 1", p.brk.guaranteed.Load())
	}
	if p.brk.ackedFirst.Load() {
		t.Error("the request was acknowledged before the announcement was published")
	}
	if p.acks.acks() != 1 {
		t.Errorf("acks = %d, want 1", p.acks.acks())
	}
	if n := p.retries.fire(); n != 0 {
		t.Errorf("retries scheduled = %d, want none after a published announcement", n)
	}
}

func TestWorkflowWaiting_AFailedAnnouncementHoldsTheRequestUntilARetrySucceeds(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-failing", true)
	if p.acks.acks() != 0 {
		t.Fatalf("acks = %d, want the request held while the announcement cannot be published", p.acks.acks())
	}

	if n := p.retries.fire(); n != 1 {
		t.Fatalf("retries after the first failure = %d, want 1", n)
	}
	if p.acks.acks() != 0 {
		t.Fatalf("acks = %d after a second failure, want the request still held", p.acks.acks())
	}

	p.brk.failing.Store(false)
	if n := p.retries.fire(); n != 1 {
		t.Fatalf("retries after the second failure = %d, want 1", n)
	}
	if p.acks.acks() != 1 {
		t.Fatalf("acks = %d after the broker recovered, want the retried announcement to release the request", p.acks.acks())
	}
	if got := p.brk.guaranteed.Load(); got != 3 {
		t.Errorf("guaranteed publishes = %d, want two failures and the retry that landed", got)
	}
	if n := p.retries.fire(); n != 0 {
		t.Errorf("retries after the announcement landed = %d, want none", n)
	}
}

func TestWorkflowWaiting_AnAnnouncementThatNeverLandsGivesUpAndReleasesTheRequest(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-never", true)

	for range maxAnnounceAttempts {
		if p.retries.fire() == 0 {
			break
		}
	}
	if got := p.brk.guaranteed.Load(); got != maxAnnounceAttempts {
		t.Errorf("guaranteed publishes = %d, want %d", got, maxAnnounceAttempts)
	}
	if p.acks.acks() != 1 {
		t.Errorf("acks = %d, want the request released once the attempts run out", p.acks.acks())
	}
	if n := p.retries.fire(); n != 0 {
		t.Errorf("retries after giving up = %d, want none", n)
	}
}

func TestWorkflowWaiting_ARetryForARunWokenSinceReleasesTheRequestWithoutAnnouncing(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-woken", true)
	run, err := p.w.runStore().LiveRunForTask(t.Context(), p.w.cfg.Name, p.taskID)
	if err != nil || run == nil {
		t.Fatalf("read the parked run: %v, %v", run, err)
	}
	makeWakesDue(t, p.w, run.ExecutionID)
	deliverWake(t, p.w, run.ExecutionID, "m1")
	before := p.brk.guaranteed.Load()

	if n := p.retries.fire(); n != 1 {
		t.Fatalf("retries = %d, want the one scheduled by the failed announcement", n)
	}
	if got := p.brk.guaranteed.Load(); got != before {
		t.Errorf("guaranteed publishes went %d -> %d: a stale workflow_waiting was announced for a woken run", before, got)
	}
	if p.acks.acks() != 1 {
		t.Errorf("acks = %d, want the old request released once", p.acks.acks())
	}
	if n := p.retries.fire(); n != 0 {
		t.Errorf("retries after the run moved on = %d, want none", n)
	}
}

func TestWorkflowWaiting_ARetryWhoseParkedCheckFailsStillAnnouncesAndReleasesTheRequest(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-check-fails", true)
	p.brk.failing.Store(false)
	before := p.brk.guaranteed.Load()
	if err := p.w.pausedDB.Close(); err != nil {
		t.Fatal(err)
	}

	p.retries.fire()

	if got := p.brk.guaranteed.Load(); got != before+1 {
		t.Errorf("guaranteed publishes went %d -> %d, want the announcement despite the failed check", before, got)
	}
	if p.acks.acks() != 1 {
		t.Errorf("acks = %d, want 1", p.acks.acks())
	}
}

func TestWorkflowWaiting_ARetryWhileTheInstanceStopsNeitherAnnouncesNorReleasesTheRequest(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-stopping", true)
	p.brk.failing.Store(false)
	before := p.brk.guaranteed.Load()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	p.w.ctx = stopped

	p.retries.fire()

	if got := p.brk.guaranteed.Load(); got != before {
		t.Errorf("guaranteed publishes went %d -> %d while the instance was stopping", before, got)
	}
	if p.acks.acks() != 0 {
		t.Errorf("acks = %d, want the request left unacknowledged by a stopping instance", p.acks.acks())
	}
}

func TestWorkflowWaiting_WithoutARetryHookTheRetryRunsAfterTheRetryDelay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := parkOnAnnounceBroker(t, "task-announce-timer", true)
		p.w.announceAfter = nil
		if n := p.retries.fire(); n != 1 {
			t.Fatalf("retries = %d, want the one scheduled by the first failure", n)
		}
		before := p.brk.guaranteed.Load()
		p.brk.failing.Store(false)

		time.Sleep(parkRetryDelay - time.Millisecond)
		synctest.Wait()
		if got := p.brk.guaranteed.Load(); got != before {
			t.Fatalf("guaranteed publishes went %d -> %d before the retry delay passed", before, got)
		}

		time.Sleep(time.Millisecond)
		synctest.Wait()
		if got := p.brk.guaranteed.Load(); got != before+1 {
			t.Errorf("guaranteed publishes went %d -> %d, want the timer's retry to announce the park", before, got)
		}
		if p.acks.acks() != 1 {
			t.Errorf("acks = %d, want the timer's retry to release the request", p.acks.acks())
		}
	})
}

func TestWorkflowWaiting_ARedeliveryDuringAPendingRetryLeavesTheAnnouncementToTheRetry(t *testing.T) {
	t.Parallel()
	p := parkOnAnnounceBroker(t, "task-announce-redelivered", true)
	p.brk.failing.Store(false)
	before := p.brk.guaranteed.Load()

	peer, _, _ := newPeer(t, p.w)
	peer.svc = servicesOn{Services: peer.svc, brk: p.brk}
	props := callerProps()
	props.A2AStatusTopic = waitingStatusTopic
	redeliveryAcks := &ackCounter{}
	req, msg := deliveredRequestFor(p.taskID, props, redeliveryAcks, true)
	peer.handleTaskRequest(t.Context(), *req, msg)
	peer.wg.Wait()

	if got := p.brk.guaranteed.Load(); got != before {
		t.Errorf("guaranteed publishes went %d -> %d on the redelivery, want it dropped without one", before, got)
	}
	if redeliveryAcks.acks() != 1 {
		t.Errorf("redelivery acks = %d, want the dropped copy acknowledged", redeliveryAcks.acks())
	}

	p.retries.fire()

	if got := p.brk.guaranteed.Load(); got != before+1 {
		t.Errorf("guaranteed publishes went %d -> %d, want the pending retry to announce the park once", before, got)
	}
	if p.acks.acks() != 1 {
		t.Errorf("acks = %d, want the original request released by the retry", p.acks.acks())
	}
}

func TestRebuiltPausesBoundTheAnnouncedWaitByTheirStoredExpiry(t *testing.T) {
	t.Parallel()
	w, _ := newHILWorkflow(t, gatedCallNode(), otherAgentNode())
	w.checkpointRepo = wfstore.NewRunRepo(w.pausedDB)
	const taskID = "task-rebuilt-pause-expiry"
	var acks ackCounter
	req, msg := deliveredRequest(taskID, &acks, false)
	w.handleTaskRequest(t.Context(), *req, msg)
	w.wg.Wait()
	pause := onlyPausedRow(t, w, taskID)
	expires := time.Now().Add(7 * time.Hour).Truncate(time.Millisecond)
	if _, err := w.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_paused SET expires_at = ? WHERE request_id = ?`, expires.UnixMilli(), pause.RequestID); err != nil {
		t.Fatalf("set the stored expiry: %v", err)
	}
	exec := w.residentByID(pause.ExecutionID)
	if exec == nil {
		t.Fatal("the parked run is not resident")
	}
	run, err := w.runOfTask(t.Context(), taskID)
	if err != nil || run == nil {
		t.Fatalf("read the stored run: %v, %v", run, err)
	}

	for name, rebuild := range map[string]func() error{
		"a rebuilt run":                func() error { return w.recordPausesParkedBeforeRebuild(t.Context(), exec) },
		"a run held by its open pause": func() error { return w.recordOpenPausesOnce(t.Context(), exec, run, pause.RequestID) },
	} {
		e := exec.Executor
		e.mu.Lock()
		clear(e.parkedPauses)
		e.mu.Unlock()
		if err := rebuild(); err != nil {
			t.Fatalf("%s: record the open pauses: %v", name, err)
		}
		e.mu.Lock()
		got := e.parkedUntilLocked()
		e.mu.Unlock()
		if !got.Equal(expires) {
			t.Errorf("%s: the announced wait ends %s, want the stored expiry %s", name, got, expires)
		}
	}
}
