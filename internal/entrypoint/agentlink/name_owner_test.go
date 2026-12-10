// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentlink

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/health"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const nativeInstance = "claims-assistant-7f9c"

func nativeCard() []byte {
	body, _ := json.Marshal(a2a.AgentCard{Name: agentName, URL: "solace:native"})
	return body
}

func (r *rig) publishersOfTheName() []string {
	return r.core.AgentRegistry().InstanceIDs(agentName)
}

func (r *rig) aNativeAgentPublishesTheName() {
	r.t.Helper()
	if err := r.brk.Publish(r.t.Context(), a2a.DiscoveryAgentCardsTopic(testNS),
		&broker.Message{Payload: nativeCard(), UserProperties: map[string]string{"instance_id": nativeInstance}}); err != nil {
		r.t.Fatal(err)
	}
	waitFor(r.t, func() bool { return slices.Contains(r.publishersOfTheName(), nativeInstance) })
}

func (r *rig) theNativeAgentLeaves() {
	r.t.Helper()
	if err := r.brk.Publish(r.t.Context(), a2a.DiscoveryAgentCardsTopic(testNS),
		&broker.Message{Payload: nativeCard(), UserProperties: map[string]string{"instance_id": nativeInstance, "removed": "true"}}); err != nil {
		r.t.Fatal(err)
	}
	waitFor(r.t, func() bool { return !slices.Contains(r.publishersOfTheName(), nativeInstance) })
}

func (r *rig) theNativeAgentsQueue() broker.Queue {
	r.t.Helper()
	q, err := r.brk.CreateQueue(a2a.LinkAgentRequestQueueName(testNS, agentName), broker.QueueOptions{Named: true})
	if err != nil {
		r.t.Fatal(err)
	}
	return q
}

func (r *rig) takenByTheNativeAgent(q broker.Queue) string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), arrivalWait)
	defer cancel()
	m, err := r.brk.DevBroker.Receive(ctx, q)
	if err != nil || m == nil {
		r.t.Fatalf("the native agent received nothing: %v", err)
	}
	m.Ack()
	var req jsonrpcEnvelope
	if err := json.Unmarshal(m.Payload, &req); err != nil {
		r.t.Fatal(err)
	}
	return req.ID
}

func withANativeAgentAlreadyPublishing(_ *Adapter, core *entrypoint.GatewayCore) {
	core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, nativeInstance)
}

func cardsPublishedFor(t *testing.T, cards <-chan *broker.Message, wantRemoved bool) *broker.Message {
	t.Helper()
	deadline := time.After(arrivalWait)
	for {
		select {
		case m := <-cards:
			var card a2a.AgentCard
			if json.Unmarshal(m.Payload, &card) != nil || card.Name != agentName || m.UserProperties["instance_id"] != a2a.LinkAgentInstanceID(agentName) {
				continue
			}
			if (m.UserProperties["removed"] == "true") == wantRemoved {
				return m
			}
		case <-deadline:
			t.Fatalf("no card of the link agent with removed=%v", wantRemoved)
		}
	}
}

func (r *rig) nameInUseProblems() []health.Problem {
	return r.adapter.HealthProblems()
}

func TestALinkAgentIsDeliveredNothingWhileAnotherAgentAlreadyPublishesItsName(t *testing.T) {
	logs := captureLogs(t)
	audit := &authEvents{}
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: withANativeAgentAlreadyPublishing, opts: []runtime.Option{runtime.WithAuditLogger(audit)}})
	cards := r.listen(a2a.DiscoveryAgentCardsTopic(testNS))
	native := r.theNativeAgentsQueue()

	c := r.connect()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	c.send(map[string]any{"type": typeDescribe, "agent": map[string]any{"description": "claims"}})
	c.send(map[string]any{"type": typeConsume})
	waitFor(t, func() bool { return r.adapter.agent(agentName).hasConsumer() })

	r.submit("T1", "tok:alice:T1", nil)
	if got := r.takenByTheNativeAgent(native); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
	c.quiet()
	if taken := r.brk.taken.Load(); taken != 0 {
		t.Fatalf("the agent link took %d requests from the queue it shares with the native agent", taken)
	}
	select {
	case m := <-cards:
		if m.UserProperties["removed"] != "true" && m.UserProperties["instance_id"] == a2a.LinkAgentInstanceID(agentName) {
			t.Fatalf("the link agent's card was published while another agent holds its name: %s", m.Payload)
		}
	default:
	}
	if n := logs.count(yieldedItsName); n != 1 {
		t.Fatalf("the name conflict was logged %d times, want once", n)
	}
	if n := audit.failures(auditNameInUse); n != 1 {
		t.Fatalf("the name conflict was audited %d times, want once", n)
	}
	problems := r.nameInUseProblems()
	if len(problems) != 1 || problems[0].ID != nameInUseProblemPrefix+agentName || problems[0].Severity != health.Degraded {
		t.Fatalf("health problems %+v", problems)
	}
}

func TestALinkAgentYieldsWhenAnotherAgentTakesItsNameAndServesAgainOnceItIsGone(t *testing.T) {
	logs := captureLogs(t)
	r, c := connectedRig(t, nil)
	r.brk.requeuesGiveBacks.Store(true)
	cards := r.listen(a2a.DiscoveryAgentCardsTopic(testNS))
	c.send(map[string]any{"type": typeDescribe, "agent": map[string]any{"description": "claims"}})
	cardsPublishedFor(t, cards, false)
	r.taskOn(c, "T1", nil)

	r.aNativeAgentPublishesTheName()
	native := r.theNativeAgentsQueue()
	r.submit("T2", "tok:alice:T2", nil)
	if got := r.takenByTheNativeAgent(native); got != "T2" {
		t.Fatalf("the native agent took %q, want T2", got)
	}
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	cardsPublishedFor(t, cards, true)
	if len(r.nameInUseProblems()) != 1 {
		t.Fatalf("health problems %+v", r.nameInUseProblems())
	}
	r.submit("T3", "tok:alice:T3", nil)
	if got := r.takenByTheNativeAgent(native); got != "T3" {
		t.Fatalf("the native agent took %q, want T3", got)
	}
	c.quiet()

	r.theNativeAgentLeaves()
	cardsPublishedFor(t, cards, false)
	r.submit("T4", "tok:alice:T4", nil)
	if task := c.next(typeTask); task.TaskID != "T4" {
		t.Fatalf("task %q, want T4", task.TaskID)
	}
	if len(r.nameInUseProblems()) != 0 {
		t.Fatalf("health problems after the name was freed: %+v", r.nameInUseProblems())
	}
	if n := logs.count(yieldedItsName); n != 1 {
		t.Fatalf("the name conflict was logged %d times, want once", n)
	}
}

func TestTheNameWatchTakesTheCardDownWithoutWaitingForATask(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond }})
	c := r.connect()
	r.consume(c)
	cards := r.listen(a2a.DiscoveryAgentCardsTopic(testNS))
	c.send(map[string]any{"type": typeDescribe, "agent": map[string]any{"description": "claims"}})
	cardsPublishedFor(t, cards, false)

	r.aNativeAgentPublishesTheName()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	cardsPublishedFor(t, cards, true)
}

func TestARequestDrivenAgentIsNotWokenWhileAnotherAgentPublishesItsName(t *testing.T) {
	t.Parallel()
	var wakes atomic.Int32
	runtimeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		wakes.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(runtimeSrv.Close)
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{}, prepare: withANativeAgentAlreadyPublishing,
		agents: []any{claimsAgent(map[string]any{"wake": map[string]any{"url": runtimeSrv.URL, "on_start": false}})}})
	r.awaitWakeWatch()
	native := r.theNativeAgentsQueue()
	r.submit("T1", "tok:alice:T1", nil)
	if got := r.takenByTheNativeAgent(native); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
	waitFor(t, func() bool { return r.brk.watched.Load() == 1 })
	wokenTimes(t, &wakes, 0)
}

func withAnHourToWaitForTheFirstCards(a *Adapter, _ *entrypoint.GatewayCore) {
	a.firstCardsWait, a.nameOwnerCheck = time.Hour, time.Hour
}

func (r *rig) describesAndConsumesWhileTheFirstCardsAreAwaited(c *client) {
	r.t.Helper()
	c.send(map[string]any{"type": typeDescribe, "agent": map[string]any{"description": "claims"}})
	c.send(map[string]any{"type": typeConsume})
	waitFor(r.t, func() bool { return r.adapter.agent(agentName).hasConsumer() })
}

func TestAnEntrypointWithNamedAgentsDeliversNothingUntilTheWaitForTheFirstCardsEnds(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: withAnHourToWaitForTheFirstCards})
	c := r.connect()
	r.describesAndConsumesWhileTheFirstCardsAreAwaited(c)
	r.submit("T1", "tok:alice:T1", nil)
	c.quiet()
	if taken := r.brk.taken.Load(); taken != 0 {
		t.Fatalf("the agent link took %d requests before the wait for the first cards ended", taken)
	}

	r.adapter.endTheWaitForTheFirstCards()
	if task := c.next(typeTask); task.TaskID != "T1" {
		t.Fatalf("task %q after the wait ended, want T1", task.TaskID)
	}
}

func TestTheWaitForTheFirstCardsEndsByItselfAndHoldsDeliveryThatLong(t *testing.T) {
	t.Parallel()
	const wait = 250 * time.Millisecond
	before := time.Now()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.firstCardsWait = wait }})
	c := r.connect()
	r.describesAndConsumesWhileTheFirstCardsAreAwaited(c)
	r.submit("T1", "tok:alice:T1", nil)
	if task := c.next(typeTask); task.TaskID != "T1" {
		t.Fatalf("task %q, want T1", task.TaskID)
	}
	if held := time.Since(before); held < wait {
		t.Fatalf("T1 was delivered %s after the entrypoint started, inside the %s wait for the first cards", held, wait)
	}
}

func TestALinkAgentStaysQuietWhenAnotherAgentsCardArrivesDuringTheWaitForTheFirstCards(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: withAnHourToWaitForTheFirstCards})
	c := r.connect()
	r.describesAndConsumesWhileTheFirstCardsAreAwaited(c)
	waitFor(t, func() bool { return slices.Contains(r.publishersOfTheName(), a2a.LinkAgentInstanceID(agentName)) })
	r.core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, nativeInstance)
	r.submit("T1", "tok:alice:T1", nil)

	r.adapter.endTheWaitForTheFirstCards()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	c.quiet()
	if taken := r.brk.taken.Load(); taken != 0 {
		t.Fatalf("the agent link took %d requests although another agent's card arrived during its wait", taken)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
}

const platformInstanceName = "agent_0199b2c4_7d1e_7a3b_9f60_2c4d6e8a0b1c"

func TestAnAgentUnderAPlatformInstanceNameIsServedWithoutWaitingForTheFirstCards(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{}, prepare: withAnHourToWaitForTheFirstCards,
		limits: map[string]any{"platform_managed": true},
		agents: []any{map[string]any{"name": platformInstanceName, "token_sha256": digest(token)}}})
	c := r.connectAs(platformInstanceName, token)
	r.consumeAs(c, platformInstanceName)
	r.submitTo(platformInstanceName, "T1", "tok:alice:T1", nil)
	if task := c.next(typeTask); task.TaskID != "T1" {
		t.Fatalf("task %q, want T1", task.TaskID)
	}
}

func TestOnlyANameThePlatformGeneratesSkipsTheWaitForTheFirstCards(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		platformInstanceName:                            true,
		"workflow_0199b2c4_7d1e_7a3b_9f60_2c4d6e8a0b1c": true,
		agentName:        false,
		"agent_claims":   false,
		"agent_0199b2c4": false,
	} {
		s := &agentState{cfg: &AgentConfig{Name: name}}
		if got := s.hasAPlatformInstanceName(); got != want {
			t.Errorf("hasAPlatformInstanceName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestTheWaitForTheFirstCardsEndsWhenTheEntrypointStops(t *testing.T) {
	t.Parallel()
	stopped, stop := context.WithCancel(t.Context())
	stop()
	waiting := &Adapter{firstCardsWaited: make(chan struct{})}
	if waiting.awaitFirstCards(stopped) {
		t.Fatal("a stopped entrypoint went on to serve after its wait for the first cards")
	}
	named := &agentState{a: waiting, cfg: &AgentConfig{Name: platformInstanceName}}
	if named.awaitOtherAgentsCards(stopped) {
		t.Fatal("a stopped entrypoint went on to serve an agent under a Platform instance name")
	}
}

func TestTheEndOfTheWaitForTheFirstCardsSaysWhenNoOtherAgentsCardWasKnown(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*rig)
		want    int
	}{
		"no card of another agent": {prepare: func(r *rig) { r.offTheMesh() }, want: 1},
		"cards of other agents":    {prepare: func(*rig) {}, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureAllLogs(t)
			r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
				prepare: withAnHourToWaitForTheFirstCards})
			tc.prepare(r)
			r.adapter.endTheWaitForTheFirstCards()
			r.adapter.endTheWaitForTheFirstCards()
			if n := countLines(logs.all(), "INFO", noOtherCardsAtFirst); n != tc.want {
				t.Fatalf("the end of the wait was logged %d times, want %d", n, tc.want)
			}
		})
	}
}

func TestAYieldWithARequestInFlightKeepsTheQueueUntilTheAgentSettlesIt(t *testing.T) {
	t.Parallel()
	var releasing *releasingBroker
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond },
		wrap: func(b *trackingBroker) broker.Broker {
			releasing = &releasingBroker{trackingBroker: b}
			return releasing
		}})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	r.consume(c)
	r.submit("T1", "tok:alice:T1", nil)
	handed := c.next(typeTask)
	if handed.TaskID != "T1" {
		t.Fatalf("task %q, want T1", handed.TaskID)
	}
	released := releasing.releases.Load()

	r.aNativeAgentPublishesTheName()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	r.submit("T2", "tok:alice:T2", nil)
	c.quiet()
	if n := releasing.releases.Load(); n != released {
		t.Fatalf("the request queue was released %d times while T1 was handed to the agent and not settled", n-released)
	}
	returned := r.brk.acks.Load()
	if returned > 1 {
		t.Fatalf("the agent link took and gave back %d requests while it waited for T1 to be settled, want at most the one it was receiving", returned)
	}
	c.quiet()
	if again := r.brk.acks.Load(); again != returned {
		t.Fatalf("the agent link went on taking and giving back requests while it yields: %d, then %d", returned, again)
	}
	if n := releasing.releases.Load(); n != released {
		t.Fatalf("the request queue was released %d times while T1 was handed to the agent and not settled", n-released)
	}

	c.send(map[string]any{"type": typeAck, "delivery": handed.Delivery})
	waitFor(t, func() bool { return r.brk.acks.Load() == returned+1 })
	waitFor(t, func() bool { return releasing.releases.Load() > released })
}

func TestANameConflictThatComesAndGoesIsLoggedAndAuditedOnceUntilItsPublisherChanges(t *testing.T) {
	logs := captureLogs(t)
	audit := &authEvents{}
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		opts:    []runtime.Option{runtime.WithAuditLogger(audit)},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond }})
	c := r.connect()
	r.consume(c)
	yielding := r.adapter.agent(agentName).yieldingItsName

	for range 2 {
		r.aNativeAgentPublishesTheName()
		waitFor(t, yielding)
		r.theNativeAgentLeaves()
		waitFor(t, func() bool { return !yielding() })
	}
	if n, audited := logs.count(yieldedItsName), audit.failures(auditNameInUse); n != 1 || audited != 1 {
		t.Fatalf("a conflict with one publisher that came twice was logged %d times and audited %d times, want once each", n, audited)
	}

	r.core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, "claims-assistant-2b1d")
	waitFor(t, yielding)
	if n, audited := logs.count(yieldedItsName), audit.failures(auditNameInUse); n != 2 || audited != 2 {
		t.Fatalf("a conflict with another publisher was logged %d times and audited %d times in all, want twice each", n, audited)
	}
}

func (r *rig) awaitStopStateOf(name string) {
	r.t.Helper()
	select {
	case <-r.adapter.agent(name).stateReady:
	case <-time.After(arrivalWait):
		r.t.Fatal("the agent's stop state was never read")
	}
}

func TestAnAgentWokenAtStartIsNotWokenUntilTheWaitForTheFirstCardsEnds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		duringTheWait func(*rig)
		wokenAfter    int32
	}{
		"no card of another agent arrives": {duringTheWait: func(*rig) {}, wokenAfter: 1},
		"another agent's card for the name arrives": {duringTheWait: func(r *rig) {
			r.core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, nativeInstance)
		}, wokenAfter: 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url, wakes := countingRuntime(t)
			r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{}, prepare: withAnHourToWaitForTheFirstCards,
				agents: []any{claimsAgent(map[string]any{"wake": map[string]any{"url": url}})}})
			r.awaitWakeWatch()
			r.awaitStopStateOf(agentName)
			wokenTimes(t, wakes, 0)

			tc.duringTheWait(r)
			r.adapter.endTheWaitForTheFirstCards()
			wokenTimes(t, wakes, tc.wokenAfter)
		})
	}
}

func TestACardThatArrivesAfterTheWaitForAnswersToTheCardRequestTakesTheNameAtTheNextDelivery(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) {
			a.firstCardsWait, a.nameOwnerCheck = 50*time.Millisecond, time.Hour
		}})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	r.consume(c)
	if task := r.taskOn(c, "T1", nil); task.TaskID != "T1" {
		t.Fatalf("task %q after the wait ended with no other card, want T1", task.TaskID)
	}

	r.aNativeAgentPublishesTheName()
	r.submit("T2", "tok:alice:T2", nil)
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T2" {
		t.Fatalf("the native agent took %q, want T2", got)
	}
	c.quiet()
}

func TestOnABrokerThatDoesNotRequeueARequestTakenWhileAnotherAgentHoldsTheNameIsNackedAndReachesThatAgent(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = time.Hour },
		wrap: func(b *trackingBroker) broker.Broker {
			return &flowBroker{replicaBroker: &replicaBroker{trackingBroker: b}, unsettled: map[*broker.Message]flowDelivery{}}
		}})
	if r.brk.requeuesGiveBacks.Load() {
		t.Fatal("the broker requeues, so the give back would not take the path a broker without requeue takes")
	}
	c := r.connect()
	r.consume(c)
	waitFor(t, func() bool { return r.brk.receiving.Load() == 1 })

	r.aNativeAgentPublishesTheName()
	r.submit("T1", "tok:alice:T1", nil)
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
	c.quiet()
	if acks, nacks := r.brk.acks.Load(), r.brk.nacks.Load(); acks != 0 || nacks != 1 {
		t.Fatalf("the request left to the name's owner was acknowledged %d times and negatively acknowledged %d times, want 0 and 1", acks, nacks)
	}
}

func TestAConflictWithTheSamePublisherIsReportedAgainOnceTheReportIntervalHasPassed(t *testing.T) {
	logs := captureLogs(t)
	audit := &authEvents{}
	clock := newSteppedClock()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		opts: []runtime.Option{runtime.WithAuditLogger(audit)},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) {
			a.nameOwnerCheck = 20 * time.Millisecond
			clock.runs(a)
		}})
	c := r.connect()
	r.consume(c)
	yielding := r.adapter.agent(agentName).yieldingItsName
	conflictComesAndGoes := func() {
		r.aNativeAgentPublishesTheName()
		waitFor(t, yielding)
		r.theNativeAgentLeaves()
		waitFor(t, func() bool { return !yielding() })
	}

	conflictComesAndGoes()
	clock.advance(nameYieldReportInterval - time.Second)
	conflictComesAndGoes()
	if n, audited := logs.count(yieldedItsName), audit.failures(auditNameInUse); n != 1 || audited != 1 {
		t.Fatalf("two conflicts with one publisher inside the report interval were logged %d times and audited %d times, want once each", n, audited)
	}

	clock.advance(time.Second)
	conflictComesAndGoes()
	if n, audited := logs.count(yieldedItsName), audit.failures(auditNameInUse); n != 2 || audited != 2 {
		t.Fatalf("a conflict with the same publisher after the report interval was logged %d times and audited %d times in all, want twice each", n, audited)
	}
}

func (r *rig) leavesTheConnectionUnableToTakeTasks(c *client) {
	r.t.Helper()
	c.send(map[string]any{"type": typeDescribe, "agent": "not an object"})
	c.refused(errCodeBadMessage, "")
}

func TestARequestHeldForAConnectionThatCannotTakeItGoesToTheNamesOwnerWhenTheAgentYields(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond }})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	r.consume(c)
	r.submit("T1", "tok:alice:T1", nil)
	if handed := c.next(typeTask); handed.TaskID != "T1" {
		t.Fatalf("task %q, want T1", handed.TaskID)
	}
	r.leavesTheConnectionUnableToTakeTasks(c)
	r.submit("T2", "tok:alice:T2", nil)
	waitFor(t, func() bool { return r.brk.taken.Load() == 2 })
	c.quiet()

	r.aNativeAgentPublishesTheName()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T2" {
		t.Fatalf("the native agent took %q, want T2, the request the link agent held while it yielded", got)
	}
	c.quiet()
}

type authorizingWhile struct {
	auth.NoopAgentAuthorizer
	theScopesAreChecked func()
}

func (a authorizingWhile) AuthorizeAgentScopes(context.Context, *auth.Identity, []string) error {
	a.theScopesAreChecked()
	return nil
}

func TestATaskIsNotSentWhenTheAgentYieldsItsNameWhileTheTaskIsAuthorized(t *testing.T) {
	t.Parallel()
	var r *rig
	var once sync.Once
	anotherAgentTakesTheName := func() {
		once.Do(func() {
			r.core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, nativeInstance)
			r.adapter.agent(agentName).yieldsItsName()
		})
	}
	r = startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		authz:   authorizingWhile{theScopesAreChecked: anotherAgentTakesTheName},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = time.Hour }})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	c.send(map[string]any{"type": typeDescribe, "agent": map[string]any{"requiredScopes": []any{"agent:claims:use"}}})
	r.startConsuming(c, agentName)

	r.submit("T1", "tok:alice:T1", nil)
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
	c.quiet()
}

func TestARequestLeftToTheNamesOwnerDoesNotWakeTheAgentForItLater(t *testing.T) {
	t.Parallel()
	url, wakes := countingRuntime(t)
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond },
		agents:  []any{claimsAgent(map[string]any{"wake": map[string]any{"url": url, "on_start": false}})}})
	r.brk.requeuesGiveBacks.Store(true)
	r.awaitWakeWatch()
	c := r.connect()
	r.consume(c)
	r.leavesTheConnectionUnableToTakeTasks(c)
	r.submit("T1", "tok:alice:T1", nil)
	waitFor(t, func() bool { return r.brk.taken.Load() == 1 && r.brk.watched.Load() == 1 })

	r.aNativeAgentPublishesTheName()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	if got := r.takenByTheNativeAgent(r.theNativeAgentsQueue()); got != "T1" {
		t.Fatalf("the native agent took %q, want T1", got)
	}
	r.theNativeAgentLeaves()
	waitFor(t, func() bool { return !r.adapter.agent(agentName).yieldingItsName() })

	_ = c.ws.Close()
	waitFor(t, func() bool { return len(r.adapter.agent(agentName).connections()) == 0 })
	wokenTimes(t, wakes, 0)
}

func TestAYieldThatKeepsItsQueueForARequestInHandSaysSo(t *testing.T) {
	logs := captureAllLogs(t)
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = 20 * time.Millisecond }})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	r.consume(c)
	yielding := r.adapter.agent(agentName).yieldingItsName

	r.aNativeAgentPublishesTheName()
	c.next(typeError)
	if n := countLines(logs.all(), "WARN", yieldKeepsTheQueueForRequestsInHand); n != 0 {
		t.Fatalf("a yield with no request in hand said %d times that it keeps its queue", n)
	}
	r.theNativeAgentLeaves()
	waitFor(t, func() bool { return !yielding() })

	r.submit("T1", "tok:alice:T1", nil)
	if handed := c.next(typeTask); handed.TaskID != "T1" {
		t.Fatalf("task %q, want T1", handed.TaskID)
	}
	r.core.AgentRegistry().AddOrUpdateInstance(a2a.AgentCard{Name: agentName, URL: "solace:native"}, "claims-assistant-2b1d")
	c.next(typeError)
	logged := logs.all()
	if n := countLines(logged, "WARN", yieldKeepsTheQueueForRequestsInHand); n != 1 || !strings.Contains(logged, "inFlight=1") {
		t.Fatalf("a yield with T1 in hand said %d times that it keeps its queue, want once with inFlight=1:\n%s", n, logged)
	}
}

func TestAnAgentWokenAtStartThatYieldedItsNameIsWokenOnceTheNameIsFree(t *testing.T) {
	t.Parallel()
	url, wakes := countingRuntime(t)
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), authn: fakeAuth{},
		prepare: func(a *Adapter, core *entrypoint.GatewayCore) {
			withANativeAgentAlreadyPublishing(a, core)
			a.firstCardsWait, a.nameOwnerCheck = 50*time.Millisecond, 20*time.Millisecond
		},
		agents: []any{claimsAgent(map[string]any{"wake": map[string]any{"url": url}})}})
	r.awaitWakeWatch()
	wokenTimes(t, wakes, 0)

	r.core.AgentRegistry().RemoveInstance(agentName, nativeInstance)
	wokenTimes(t, wakes, 1)
}

func (s *agentState) dispatchReturned(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	returned := s.dispatchDone
	s.mu.Unlock()
	select {
	case <-returned:
	case <-time.After(arrivalWait):
		t.Fatal("the dispatch did not return")
	}
}

func TestADispatchThatFindsTheNameTakenWithARequestInHandServesAgainOnceTheNameIsFree(t *testing.T) {
	t.Parallel()
	r := startRig(t, rigPlan{dev: connectedDevBroker(t), agents: []any{claimsAgent(nil)}, authn: fakeAuth{},
		prepare: func(a *Adapter, _ *entrypoint.GatewayCore) { a.nameOwnerCheck = time.Hour }})
	r.brk.requeuesGiveBacks.Store(true)
	c := r.connect()
	r.consume(c)
	r.submit("T1", "tok:alice:T1", nil)
	if handed := c.next(typeTask); handed.TaskID != "T1" {
		t.Fatalf("task %q, want T1", handed.TaskID)
	}
	s := r.adapter.agent(agentName)
	<-s.stopDispatching()

	withANativeAgentAlreadyPublishing(r.adapter, r.core)
	s.ensureDispatch()
	if refused := c.next(typeError); refused.Code != errCodeForbidden || refused.Message != msgNameInUse {
		t.Fatalf("the agent was not told its name is in use: %s", refused.Raw)
	}
	s.dispatchReturned(t)

	r.core.AgentRegistry().RemoveInstance(agentName, nativeInstance)
	if s.yieldsItsName() {
		t.Fatal("the agent still yields its name after the other agent left")
	}
	r.submit("T2", "tok:alice:T2", nil)
	for handed := c.next(typeTask); handed.TaskID != "T2"; handed = c.next(typeTask) {
		if handed.TaskID != "T1" {
			t.Fatalf("task %q, want T2 or T1 again", handed.TaskID)
		}
	}
}
