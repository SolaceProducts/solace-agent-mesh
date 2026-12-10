// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/remote"
)

type settledReply struct {
	msg    *broker.Message
	acked  chan bool
	nacked chan struct{}
}

func replyOnRequestQueue(topic string, payload []byte, userProps map[string]string, recordedAtAck func() bool) *settledReply {
	return replyDeliveredBy(broker.NewRedeliverableMessage, topic, payload, userProps, recordedAtAck)
}

func replyDeliveredBy(deliver func(id, topic string, payload []byte, ack, nack func()) *broker.Message, topic string, payload []byte, userProps map[string]string, recordedAtAck func() bool) *settledReply {
	settled := &settledReply{acked: make(chan bool, 4), nacked: make(chan struct{}, 4)}
	settled.msg = deliver("reply-"+idgen.New(), topic, payload,
		func() { settled.acked <- recordedAtAck() },
		func() { settled.nacked <- struct{}{} },
	)
	settled.msg.UserProperties = userProps
	return settled
}

func returningQueuedRepliesAfter(wait time.Duration) func(*Agent) {
	return func(a *Agent) { a.queuedReplyReturnWait = wait }
}

func (r *settledReply) waitNacked(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case <-r.nacked:
	case <-r.acked:
		t.Fatal("the queued reply was acked although it was never recorded, so it is lost")
	case <-time.After(within):
		t.Fatal("the queued reply was neither acked nor nacked")
	}
}

type parkedLookupStore struct {
	session.Store
	gate          chan struct{}
	parkedFillers atomic.Int32
}

const fillerCorrIDPrefix = "filler-"

func (s *parkedLookupStore) LookupPendingCall(ctx context.Context, agentName, corrID string) (*session.PendingCall, error) {
	if strings.HasPrefix(corrID, fillerCorrIDPrefix) {
		s.parkedFillers.Add(1)
		<-s.gate
	}
	return s.Store.LookupPendingCall(ctx, agentName, corrID)
}

func fillOrphanQueue(t *testing.T, a *Agent, store *parkedLookupStore) {
	t.Helper()
	filler := func(i int) orphanAdoption {
		return orphanAdoption{corrID: fmt.Sprintf("%s%d", fillerCorrIDPrefix, i), source: "filler", kinds: []string{session.PendingKindPeer}}
	}
	i := 0
	for ; i < orphanAdoptionWorkers; i++ {
		if !a.tryQueueOrphanAdoption(filler(i)) {
			t.Fatal("the orphan queue refused work before its workers were busy")
		}
	}
	if !waitUntilWithin(5*time.Second, func() bool { return store.parkedFillers.Load() == orphanAdoptionWorkers }) {
		t.Fatalf("parked workers = %d, want %d", store.parkedFillers.Load(), orphanAdoptionWorkers)
	}
	for a.tryQueueOrphanAdoption(filler(i)) {
		i++
	}
}

func queuedPeerReply(t *testing.T, subTaskID, text string, recordedAtAck func() bool) *settledReply {
	t.Helper()
	plain := peerReplyMessage(t, text)
	return replyOnRequestQueue(a2a.PeerResponseTopic("test-ns", "test-agent", subTaskID), plain.Payload, plain.UserProperties, recordedAtAck)
}

func (r *settledReply) waitAcked(t *testing.T) bool {
	t.Helper()
	select {
	case recordedAtAck := <-r.acked:
		return recordedAtAck
	case <-r.nacked:
		t.Fatal("the queued reply was nacked, want acked")
	case <-time.After(5 * time.Second):
		t.Fatal("the queued reply was neither acked nor nacked")
	}
	return false
}

func peerCallWithoutHolder(t *testing.T, store session.Store, owner *Agent, taskID, subTaskID string) *TaskExecutionState {
	t.Helper()
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	if err := owner.checkpoints.save(context.Background(), state); err != nil {
		t.Fatalf("owner checkpoint: %v", err)
	}
	loseOwner(t, store, state, 1)
	return state
}

func callStoredWhileAwaitedInMemory(t *testing.T, store session.Store, holder *Agent, taskID, corrID string, kind PendingCallKind, toolName string) {
	t.Helper()
	state := pausedOnPeerCall(t, store, taskID, corrID)
	state.PendingCalls["tc-1"].Kind = kind
	state.PendingCalls["tc-1"].ToolName = toolName
	state.PendingCalls["tc-1"].Timeout = time.Minute
	if err := holder.checkpoints.save(context.Background(), state); err != nil {
		t.Fatalf("holder checkpoint: %v", err)
	}
}

func TestAgentQueuesPeerAndRemoteToolRepliesOnItsRequestQueueOnlyWhenItCheckpoints(t *testing.T) {
	t.Parallel()
	requestQueue := a2a.QueueName("test-ns", "a2a", "test-agent")
	replies := []string{
		a2a.PeerResponseSubscription("test-ns", "test-agent"),
		remotetool.ResponseSubscription("test-ns", "test-agent"),
	}
	for _, tc := range []struct {
		name       string
		durable    bool
		wantQueued bool
	}{
		{name: "checkpointing agent queues replies so one spools while no replica is connected", durable: true, wantQueued: true},
		{name: "agent that does not checkpoint leaves its request queue off the reply topics", durable: false, wantQueued: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := &subscriptionRecordingBroker{mockBroker: newMockBroker()}

			startAgentOnBroker(t, tc.durable, brk)

			for _, sub := range replies {
				if got := brk.subscribedOn(requestQueue, sub); got != tc.wantQueued {
					t.Errorf("request queue subscribed to %q = %v, want %v", sub, got, tc.wantQueued)
				}
			}
		})
	}
}

func TestAPeerReplyQueuedWhileNoReplicaWasUpResumesTheTaskOnTheReplicaThatTakesIt(t *testing.T) {
	t.Parallel()
	store := &answerRecordingStore{Store: session.NewMemoryStore()}
	owner, ownerLLM, _ := replicaOf(t, store, "owner")
	survivor, survivorLLM, survivorBrk := replicaOf(t, store, "survivor")
	peerCallWithoutHolder(t, store, owner, "task-queued-peer", "sub-queued-peer")
	reply := queuedPeerReply(t, "sub-queued-peer", "peer finished while no replica was up", func() bool { return store.recorded.Load() == 1 })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("the queued reply was acked before it was recorded, so a crash right after the ack loses it")
	}
	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-queued-peer", "peer finished while no replica was up")
	if len(ownerLLM.getCalls()) != 0 {
		t.Errorf("the dead owner ran %d LLM calls; the turn must run on the replica that took the queued reply", len(ownerLLM.getCalls()))
	}
}

func TestARemoteToolReplyQueuedWhileNoReplicaWasUpResumesTheTaskOnTheReplicaThatTakesIt(t *testing.T) {
	t.Parallel()
	store := &answerRecordingStore{Store: session.NewMemoryStore()}
	owner, _, _ := replicaOf(t, store, "owner")
	strBrk := strBroker(t)
	survivor, survivorLLM, survivorBrk := replicaOf(t, store, "survivor", func(a *Agent) { registerRemoteTool(t, a, strBrk) })
	corrID := idgen.New()
	pausedOnRemoteCallLostOwner(t, store, owner, "task-queued-remote", corrID)
	reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), remoteToolReplyPayload(t, corrID, "report ready while no replica was up"), nil,
		func() bool { return store.recorded.Load() == 1 })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("the queued reply was acked before it was recorded, so a crash right after the ack loses it")
	}
	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-queued-remote", "report ready while no replica was up")
}

func TestAQueuedReplyThatCannotBeRecordedIsNackedSoTheBrokerDeliversItAgain(t *testing.T) {
	t.Parallel()
	base := session.NewMemoryStore()
	store := &flakyStore{Store: base}
	owner, _, _ := replicaOf(t, store, "owner")
	survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(10*time.Millisecond))
	peerCallWithoutHolder(t, store, owner, "task-unrecorded", "sub-unrecorded")
	store.recordFailures.Store(1 << 20)
	reply := queuedPeerReply(t, "sub-unrecorded", "peer finished", func() bool { return false })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	reply.waitNacked(t, 10*time.Second)
	if recorded := recordedAnswers(t, base, "task-unrecorded"); len(recorded) != 0 {
		t.Errorf("recorded results = %+v, want none while the store fails", recorded)
	}
}

func finishOrphanAdoptionsQueuedSoFar(t *testing.T, a *Agent, store *lookupCountingStore) {
	t.Helper()
	defer close(store.release)
	for i := range orphanAdoptionWorkers {
		barrier := orphanAdoption{corrID: fmt.Sprintf("%s%d", workerBarrierPrefix, i), source: "barrier"}
		if !a.tryQueueOrphanAdoption(barrier) {
			t.Fatalf("barrier %d was not queued", i)
		}
	}
	if !waitUntilWithin(5*time.Second, func() bool { return store.parked.Load() == orphanAdoptionWorkers }) {
		t.Fatalf("workers parked on the barrier = %d, want %d", store.parked.Load(), orphanAdoptionWorkers)
	}
}

func TestAQueuedPeerReplyThisReplicaAwaitsIsAckedForItsDirectCopyToDeliver(t *testing.T) {
	t.Parallel()
	const subTaskID = "sub-1"
	recording := &answerRecordingStore{Store: session.NewMemoryStore()}
	store := &lookupCountingStore{Store: recording, release: make(chan struct{})}
	holder, _, _ := replicaOf(t, store, "holder")
	callStoredWhileAwaitedInMemory(t, store, holder, "task-awaited-here", subTaskID, PendingCallPeer, "peer_agent")
	delivered := holder.peerRouter.Register(subTaskID, "", "task-awaited-here", "test-agent", "peer-1", "tc-1", "", "alice", "", time.Minute)
	reply := queuedPeerReply(t, subTaskID, "peer finished", func() bool { return recording.recorded.Load() == 0 })

	holder.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("the queued copy was recorded against the store although this replica awaits the reply in memory")
	}
	finishOrphanAdoptionsQueuedSoFar(t, holder, store)
	if n := store.lookups.Load(); n != 0 {
		t.Errorf("the awaited call was looked up %d times for adoption; the replica awaiting it in memory must leave it to the direct copy", n)
	}
	direct := peerReplyMessage(t, "peer finished")
	direct.Topic = a2a.PeerResponseTopic("test-ns", "test-agent", subTaskID)
	holder.routeMessageFrom(t.Context(), direct, false)
	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("the direct copy found no waiting call after the queued copy was acked")
	}
	if recorded := recording.recorded.Load(); recorded != 0 {
		t.Errorf("results recorded = %d, want none: the in-memory waiter handles the reply", recorded)
	}
}

func TestAQueuedRemoteToolReplyThisReplicaAwaitsIsAckedForItsDirectCopyToDeliver(t *testing.T) {
	t.Parallel()
	corrID := idgen.New()
	recording := &answerRecordingStore{Store: session.NewMemoryStore()}
	store := &lookupCountingStore{Store: recording, release: make(chan struct{})}
	strBrk := strBroker(t)
	var exe *remote.Executor
	holder, _, _ := replicaOf(t, store, "holder", func(a *Agent) {
		registerRemoteToolOn(t, a, startedExecutor(t, a, strBrk), "a_report_listed_first")
		exe = registerRemoteTool(t, a, strBrk)
	})
	callStoredWhileAwaitedInMemory(t, store, holder, "task-awaited-remote", corrID, PendingCallRemoteTool, remoteReportTool)
	call, err := exe.Begin(t.Context(), corrID, &remote.InvokeRequest{ToolName: remoteReportTool, TimeoutSeconds: 30}, nil)
	if err != nil {
		t.Fatalf("begin remote call: %v", err)
	}
	t.Cleanup(call.Cancel)
	reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), remoteToolReplyPayload(t, corrID, "report ready"), nil,
		func() bool { return recording.recorded.Load() == 0 })

	holder.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("the queued copy was recorded against the store although this replica awaits the reply in memory")
	}
	finishOrphanAdoptionsQueuedSoFar(t, holder, store)
	if n := store.lookups.Load(); n != 0 {
		t.Errorf("the awaited call was looked up %d times for adoption; the replica awaiting it in memory must leave it to the direct copy", n)
	}
	if !exe.AwaitsReply(corrID) {
		t.Error("the queued copy took the in-memory wait, so the direct copy finds nothing to deliver to")
	}
}

func TestAnAgentThatNoLongerCheckpointsAcksRepliesItsRequestQueueStillCarries(t *testing.T) {
	t.Parallel()
	agent := startAgentOnBroker(t, false, newMockBroker())
	reply := queuedPeerReply(t, "sub-left-over", "peer finished", func() bool { return true })

	agent.routeMessageFrom(t.Context(), reply.msg, true)

	reply.waitAcked(t)
}

func TestAReplyOnTheDirectSubscriptionStillGoesThroughThePeerRouter(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	const subTaskID = "sub-1"
	delivered := holder.peerRouter.Register(subTaskID, "", "task-direct", "test-agent", "peer-1", "tc-1", "", "alice", "", time.Minute)
	direct := peerReplyMessage(t, "peer finished")
	direct.Topic = a2a.PeerResponseTopic("test-ns", "test-agent", subTaskID)

	holder.routeMessageFrom(t.Context(), direct, false)

	select {
	case <-delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("a reply on the direct subscription never reached the waiting call")
	}
}

func startedExecutor(t *testing.T, a *Agent, brk *broker.DevBroker) *remote.Executor {
	t.Helper()
	exe := remote.NewExecutor(brk, "test-ns", a.cfg.Name, remote.WithInvokeBuffer(2*time.Second))
	if err := exe.Start(context.Background()); err != nil {
		t.Fatalf("start executor: %v", err)
	}
	t.Cleanup(exe.Stop)
	return exe
}

func TestAQueuedReplyTheOrphanQueueHasNoRoomForIsReturnedToTheBrokerAfterAWait(t *testing.T) {
	t.Parallel()
	store := &parkedLookupStore{Store: session.NewMemoryStore(), gate: make(chan struct{})}
	const wait = 200 * time.Millisecond
	survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(wait))
	t.Cleanup(func() { close(store.gate) })
	fillOrphanQueue(t, survivor, store)
	reply := queuedPeerReply(t, "sub-no-room", "peer finished", func() bool { return false })

	routed := time.Now()
	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	reply.waitNacked(t, 5*time.Second)
	if returnedAfter := time.Since(routed); returnedAfter < wait {
		t.Errorf("the reply was returned to the broker after %v, want at least %v so its redeliveries do not run out in milliseconds", returnedAfter, wait)
	}
}

func TestAQueuedReplyFromABrokerThatDoesNotRedeliverIsReturnedWithoutWaiting(t *testing.T) {
	t.Parallel()
	base := session.NewMemoryStore()
	store := &flakyStore{Store: base}
	owner, _, _ := replicaOf(t, store, "owner")
	survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(time.Hour))
	peerCallWithoutHolder(t, store, owner, "task-no-redelivery", "sub-no-redelivery")
	store.recordFailures.Store(1 << 20)
	plain := peerReplyMessage(t, "peer finished")
	reply := replyDeliveredBy(broker.NewDeliveredMessage, a2a.PeerResponseTopic("test-ns", "test-agent", "sub-no-redelivery"), plain.Payload, plain.UserProperties,
		func() bool { return false })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	reply.waitNacked(t, 10*time.Second)
}

func TestAQueuedRemoteToolReplyForAToolNotRegisteredHereIsRecordedFromTheReplyAlone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		reply        func(t *testing.T, corrID string) []byte
		wantToolText string
	}{
		{"a result", func(t *testing.T, corrID string) []byte { return remoteToolReplyPayload(t, corrID, "report ready") }, "report ready"},
		{"a failure", func(_ *testing.T, corrID string) []byte { return strErrorReply(corrID, remotetool.ErrExecutionError) },
			"remote tool error [EXECUTION_ERROR]: the runtime reported a failure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := &answerRecordingStore{Store: session.NewMemoryStore()}
			owner, _, _ := replicaOf(t, store, "owner")
			survivor, survivorLLM, survivorBrk := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(10*time.Millisecond))
			corrID := idgen.New()
			pausedOnRemoteCallLostOwner(t, store, owner, "task-tool-elsewhere", corrID)
			reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), tt.reply(t, corrID), nil,
				func() bool { return store.recorded.Load() == 1 })

			survivor.routeMessageFrom(t.Context(), reply.msg, true)

			if !reply.waitAcked(t) {
				t.Error("the queued reply was acked before it was recorded, so a crash right after the ack loses it")
			}
			assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-tool-elsewhere", tt.wantToolText)
		})
	}
}

func TestAQueuedFailureTheCallingReplicaMayRetryIsAckedUnrecordedWhenItsToolIsNotRegisteredHere(t *testing.T) {
	t.Parallel()
	for _, code := range []remotetool.ErrorCode{remotetool.ErrToolNotAvailable, remotetool.ErrToolNotFound} {
		t.Run(string(code), func(t *testing.T) {
			t.Parallel()
			store := &answerRecordingStore{Store: session.NewMemoryStore()}
			owner, _, _ := replicaOf(t, store, "owner")
			survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(10*time.Millisecond))
			corrID := idgen.New()
			pausedOnRemoteCallLostOwner(t, store, owner, "task-maybe-retried", corrID)
			reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), strErrorReply(corrID, code), nil,
				func() bool { return store.recorded.Load() == 0 })

			survivor.routeMessageFrom(t.Context(), reply.msg, true)

			if !reply.waitAcked(t) {
				t.Error("a failure the calling replica may retry was recorded as the call's result")
			}
			if recorded := recordedAnswers(t, store, "task-maybe-retried"); len(recorded) != 0 {
				t.Errorf("recorded results = %+v, want none: only the replica that made the call retries it", recorded)
			}
		})
	}
}

func TestAQueuedToolNotFoundFailureForAnOrdinaryToolRegisteredHereIsRecordedAsTheCallsFailure(t *testing.T) {
	t.Parallel()
	store := &answerRecordingStore{Store: session.NewMemoryStore()}
	owner, _, _ := replicaOf(t, store, "owner")
	strBrk := strBroker(t)
	survivor, survivorLLM, survivorBrk := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(10*time.Millisecond), func(a *Agent) { registerRemoteTool(t, a, strBrk) })
	corrID := idgen.New()
	pausedOnRemoteCallLostOwner(t, store, owner, "task-tool-gone", corrID)
	reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), strErrorReply(corrID, remotetool.ErrToolNotFound), nil,
		func() bool { return store.recorded.Load() == 1 })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("the failure was not recorded although this replica knows its tool is not one the calling replica would retry")
	}
	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-tool-gone", "remote tool error [TOOL_NOT_FOUND]: the runtime reported a failure")
}

const (
	orphanLookupFailedLog = "failed to look up pending call for an orphaned reply"
	orphanRecordFailedLog = "failed to record an orphaned result against its checkpoint"
)

func TestAFailedAttemptToRecordAReplyIsLoggedAtWarnUnlessTheBrokerDeliversTheReplyAgain(t *testing.T) {
	t.Parallel()
	stores := []struct {
		name    string
		failing func(base session.Store) session.Store
		log     string
	}{
		{"the lookup fails", func(base session.Store) session.Store {
			store := &readFailingStore{Store: base}
			store.lookupFailures.Store(1 << 20)
			return store
		}, orphanLookupFailedLog},
		{"the record fails", func(base session.Store) session.Store {
			store := &flakyStore{Store: base}
			store.recordFailures.Store(1 << 20)
			return store
		}, orphanRecordFailedLog},
	}
	deliveries := []struct {
		name      string
		deliver   func(t *testing.T, survivor *Agent, subTaskID string)
		wantLevel string
	}{
		{"a queue copy", func(t *testing.T, survivor *Agent, subTaskID string) {
			reply := queuedPeerReply(t, subTaskID, "peer finished", func() bool { return false })
			survivor.routeMessageFrom(t.Context(), reply.msg, true)
			reply.waitNacked(t, 10*time.Second)
		}, "DEBUG"},
		{"a direct copy", func(t *testing.T, survivor *Agent, subTaskID string) {
			survivor.peerRouter.HandleResponse(subTaskID, peerReplyMessage(t, "peer finished"))
		}, "WARN"},
	}
	for _, st := range stores {
		for _, d := range deliveries {
			t.Run(st.name+" for "+d.name, func(t *testing.T) {
				t.Parallel()
				base := session.NewMemoryStore()
				owner, _, _ := replicaOf(t, base, "owner")
				logs := &syncLogBuffer{}
				survivor, _, _ := replicaOf(t, st.failing(base), "survivor", returningQueuedRepliesAfter(10*time.Millisecond), capturingLogs(logs))
				peerCallWithoutHolder(t, base, owner, "task-failed-attempts", "sub-failed-attempts")

				d.deliver(t, survivor, "sub-failed-attempts")

				if !waitUntilWithin(10*time.Second, func() bool { return len(logs.records(st.log)) == orphanAdoptionMaxAttempts }) {
					t.Fatalf("failed attempts logged = %d, want %d", len(logs.records(st.log)), orphanAdoptionMaxAttempts)
				}
				for _, rec := range logs.records(st.log) {
					if rec["level"] != d.wantLevel {
						t.Errorf("failed attempt logged at %v, want %s: %v", rec["level"], d.wantLevel, rec)
					}
				}
			})
		}
	}
}

func TestAQueuedRetryableRemoteToolFailureIsAckedUnrecordedForTheCallingReplicaToRetry(t *testing.T) {
	t.Parallel()
	store := &answerRecordingStore{Store: session.NewMemoryStore()}
	owner, _, _ := replicaOf(t, store, "owner")
	strBrk := strBroker(t)
	survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(10*time.Millisecond), func(a *Agent) { registerRemoteTool(t, a, strBrk) })
	corrID := idgen.New()
	pausedOnRemoteCallLostOwner(t, store, owner, "task-retryable", corrID)
	reply := replyOnRequestQueue(remotetool.ResponseTopic("test-ns", "test-agent", corrID), retryableSTRReply(corrID), nil,
		func() bool { return store.recorded.Load() == 0 })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	if !reply.waitAcked(t) {
		t.Error("a retryable failure was recorded as the call's result")
	}
	if recorded := recordedAnswers(t, store, "task-retryable"); len(recorded) != 0 {
		t.Errorf("recorded results = %+v, want none: only the replica that made the call retries it", recorded)
	}
}

func TestAStoppingAgentReturnsAnUnrecordedQueuedReplyAtOnce(t *testing.T) {
	t.Parallel()
	store := &parkedLookupStore{Store: session.NewMemoryStore(), gate: make(chan struct{})}
	survivor, _, _ := replicaOf(t, store, "survivor", returningQueuedRepliesAfter(time.Hour))
	t.Cleanup(func() { close(store.gate) })
	fillOrphanQueue(t, survivor, store)
	survivor.stopping.Store(true)
	t.Cleanup(func() { survivor.stopping.Store(false) })
	reply := queuedPeerReply(t, "sub-stopping", "peer finished", func() bool { return false })

	survivor.routeMessageFrom(t.Context(), reply.msg, true)

	reply.waitNacked(t, 5*time.Second)
}

func TestANewAgentWaitsAtLeastASecondBeforeReturningAQueuedReply(t *testing.T) {
	t.Parallel()
	if wait := New(AgentConfig{Name: "test-agent"}).queuedReplyReturnWait; wait < time.Second {
		t.Errorf("queuedReplyReturnWait = %v, want at least 1s so a reply's redeliveries outlast a short store outage", wait)
	}
}
