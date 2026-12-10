// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package googlechat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

type spoolTake struct {
	replica int
	message string
}

func (s spoolTake) String() string { return fmt.Sprintf("replica %d took %s", s.replica, s.message) }

type claimLog struct {
	taken    chan spoolTake
	hold     func(message string)
	inFlight string
}

func newClaimLog() *claimLog { return &claimLog{taken: make(chan spoolTake, 256)} }

type replicaClaims struct {
	replica int
	log     *claimLog
}

func (c replicaClaims) Claim(ctx context.Context, _, eventKey string, _ time.Duration) (store.DedupClaim, error) {
	if c.log.hold != nil {
		c.log.hold(eventKey)
	}
	select {
	case c.log.taken <- spoolTake{replica: c.replica, message: eventKey}:
	case <-ctx.Done():
		return store.DedupClaim{}, ctx.Err()
	}
	if eventKey == c.log.inFlight {
		return store.DedupClaim{Outcome: store.ClaimInFlight}, nil
	}
	return store.DedupClaim{Outcome: store.ClaimDuplicate}, nil
}

func (replicaClaims) MarkDone(context.Context, string, string, int64) (bool, error) { return true, nil }

func (replicaClaims) ReleaseForRetry(context.Context, string, string, int64, string) (bool, error) {
	return true, nil
}

func (l *claimLog) await(t *testing.T, n int) []spoolTake {
	t.Helper()
	got := make([]spoolTake, 0, n)
	deadline := time.After(5 * time.Second)
	for len(got) < n {
		select {
		case take := <-l.taken:
			got = append(got, take)
		case <-deadline:
			t.Fatalf("claimed %d of %d events: %v", len(got), n, got)
		}
	}
	return got
}

func newIngressReplica(t *testing.T, brk broker.Broker, replica int, log *claimLog) *Adapter {
	t.Helper()
	a := newHTTPSAdapterOn(t, brk)
	a.cfg = &Config{Delivery: DeliveryHTTPS}
	a.claims = replicaClaims{replica: replica, log: log}
	a.spool.moveIdle = 50 * time.Millisecond
	return a
}

func startIngress(t *testing.T, a *Adapter) {
	t.Helper()
	if err := a.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		a.cancel()
		a.ingressWG.Wait()
		a.spool.waitDelayed()
	})
}

func newDevBrokerClients(t *testing.T, n int) (*broker.DevBroker, []*broker.DevBrokerClient) {
	t.Helper()
	dev := broker.NewDevBroker()
	if err := dev.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Disconnect(context.Background()) })
	clients := make([]*broker.DevBrokerClient, n)
	for i := range clients {
		clients[i] = dev.NewClient()
		if err := clients[i].Connect(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return dev, clients
}

const strayTopic = "ns/stray"

func spoolOnPreviousQueue(t *testing.T, dev *broker.DevBroker, events ...int) {
	t.Helper()
	if err := createPreviousQueue(t.Context(), dev, ingressTopic("ns", "gw-https"), events...); err != nil {
		t.Fatalf("create the previous release's queue with events %v: %v", events, err)
	}
}

func createPreviousQueue(ctx context.Context, dev *broker.DevBroker, topic string, events ...int) error {
	name := a2a.GoogleChatIngressQueueName("ns", "gw-https")
	old, err := dev.CreateQueue(name, broker.QueueOptions{Named: true})
	if err != nil {
		return fmt.Errorf("CreateQueue(%q): %w", name, err)
	}
	for _, sub := range []string{ingressTopic("ns", "gw-https"), strayTopic} {
		if err := dev.Subscribe(old, sub); err != nil {
			return fmt.Errorf("Subscribe(%q, %q): %w", name, sub, err)
		}
	}
	for _, n := range events {
		if err := dev.PublishGuaranteed(ctx, topic, &broker.Message{Topic: topic, Payload: []byte(dmMessageEvent(n))}); err != nil {
			return fmt.Errorf("PublishGuaranteed(%q, event %d): %w", topic, n, err)
		}
	}
	return nil
}

func awaitIngressReachesOnlyTheNewQueue(t *testing.T, dev *broker.DevBroker) {
	t.Helper()
	want := []string{a2a.GoogleChatIngressQueueNameV2("ns", "gw-https")}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for !slices.Equal(dev.MatchingQueues(ingressTopic("ns", "gw-https")), want) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("the ingress topic reaches %v, want %v", dev.MatchingQueues(ingressTopic("ns", "gw-https")), want)
		}
	}
}

func (l *claimLog) awaitNone(t *testing.T) {
	t.Helper()
	select {
	case take := <-l.taken:
		t.Fatalf("%v, want no further take", take)
	case <-time.After(100 * time.Millisecond):
	}
}

var (
	errBindTimedOut   = errors.New("bind timed out")
	errPublishRefused = errors.New("publish refused")
)

type moveBroker struct {
	*broker.DevBrokerClient
	bindFailures    atomic.Int32
	publishFailures atomic.Int32
	publishBlocks   bool
	unsubscribeErr  error
	steps           chan string
	afterDelete     func()
}

func newMoveBroker(client *broker.DevBrokerClient) *moveBroker {
	return &moveBroker{DevBrokerClient: client, steps: make(chan string, 16)}
}

func (b *moveBroker) awaitSteps(t *testing.T, want ...string) {
	t.Helper()
	got := make([]string, 0, len(want))
	deadline := time.After(5 * time.Second)
	for len(got) < len(want) {
		select {
		case step := <-b.steps:
			got = append(got, step)
		case <-deadline:
			t.Fatalf("move steps = %v, want %v", got, want)
		}
	}
	select {
	case step := <-b.steps:
		got = append(got, step)
	case <-time.After(300 * time.Millisecond):
	}
	if !slices.Equal(got, want) {
		t.Fatalf("move steps = %v, want %v", got, want)
	}
}

func (b *moveBroker) BindExisting(name string) (broker.BoundQueue, error) {
	if b.bindFailures.Add(-1) >= 0 {
		return nil, errBindTimedOut
	}
	q, err := b.DevBrokerClient.BindExisting(name)
	if err != nil {
		return nil, err
	}
	return stepRecordingQueue{BoundQueue: q, steps: b.steps, unsubscribeErr: b.unsubscribeErr}, nil
}

func (b *moveBroker) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	if b.publishBlocks {
		<-ctx.Done()
		return ctx.Err()
	}
	if b.publishFailures.Add(-1) >= 0 {
		return errPublishRefused
	}
	return b.DevBrokerClient.PublishGuaranteed(ctx, topic, msg)
}

func (b *moveBroker) DeprovisionQueue(name string) error {
	err := b.DevBrokerClient.DeprovisionQueue(name)
	recordStep(b.steps, "delete")
	if after := b.afterDelete; after != nil {
		b.afterDelete = nil
		after()
	}
	return err
}

func recordStep(steps chan string, step string) {
	select {
	case steps <- step:
	default:
	}
}

type stepRecordingQueue struct {
	broker.BoundQueue
	steps          chan string
	unsubscribeErr error
}

func (q stepRecordingQueue) RemoveSubscription(topic string) error {
	if q.unsubscribeErr != nil {
		return q.unsubscribeErr
	}
	return q.BoundQueue.RemoveSubscription(topic)
}

func (q stepRecordingQueue) Receive(ctx context.Context) (*broker.Message, error) {
	msg, err := q.BoundQueue.Receive(ctx)
	if err != nil {
		return nil, err
	}
	recorded := broker.NewDeliveredMessage(msg.ID, msg.Topic, msg.Payload,
		func() { msg.Ack(); recordStep(q.steps, "ack") },
		func() { msg.Nack(); recordStep(q.steps, "nack") })
	recorded.UserProperties = msg.UserProperties
	return recorded, nil
}

func awaitQueueGone(t *testing.T, dev *broker.DevBroker, name string) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for dev.HasQueue(name) {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("queue %q still exists", name)
		}
	}
}

func wantTakes(t *testing.T, got []spoolTake, replica int, events ...int) {
	t.Helper()
	want := make([]spoolTake, len(events))
	for i, n := range events {
		want[i] = spoolTake{replica: replica, message: dmMessageName(n)}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("takes = %v, want %v", got, want)
	}
}

func dmMessageName(n int) string { return fmt.Sprintf("spaces/D/messages/M%d", n) }

func dmMessageEvent(n int) string {
	return fmt.Sprintf(`{"type":"MESSAGE","space":{"name":"spaces/D","type":"DM"},"user":{"name":"users/1","email":"ada@example.com","type":"HUMAN"},"message":{"name":%q,"text":"message %d"}}`, dmMessageName(n), n)
}

func postDM(t *testing.T, a *Adapter, n int) {
	t.Helper()
	if code := postEvent(t, a, "good-token", dmMessageEvent(n)); code != http.StatusOK {
		t.Fatalf("event %d = %d, want 200", n, code)
	}
}

func TestHTTPSSpool_OneReplicaTakesASendersEventsInOrder(t *testing.T) {
	log := newClaimLog()
	_, clients := newDevBrokerClients(t, 2)
	replicas := []*Adapter{newIngressReplica(t, clients[0], 0, log), newIngressReplica(t, clients[1], 1, log)}
	for _, a := range replicas {
		startIngress(t, a)
	}

	const events = 32
	for n := range events {
		postDM(t, replicas[n%2], n)
	}

	got := log.await(t, events)
	for n, take := range got {
		if take.replica != got[0].replica {
			t.Fatalf("takes = %v, want every event taken by one replica", got)
		}
		if take.message != dmMessageName(n) {
			t.Fatalf("takes = %v, want the events in the order they were sent", got)
		}
	}
}

func TestHTTPSSpool_StandbyTakesWhatIsWaitingWhenTheActiveReplicaStops(t *testing.T) {
	log := newClaimLog()
	_, clients := newDevBrokerClients(t, 2)
	active := newIngressReplica(t, clients[0], 0, log)
	standby := newIngressReplica(t, clients[1], 1, log)
	startIngress(t, standby)

	const waiting = 4
	for n := range waiting {
		postDM(t, []*Adapter{active, standby}[n%2], n)
	}
	select {
	case take := <-log.taken:
		t.Fatalf("%v while the active replica held the bind", take)
	case <-time.After(100 * time.Millisecond):
	}

	if err := active.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	got := log.await(t, waiting)
	for n, take := range got {
		if take.replica != 1 || take.message != dmMessageName(n) {
			t.Fatalf("takes = %v, want the standby to take events 0 to %d in order", got, waiting-1)
		}
	}
}

func TestIngress_ASendersEventsWaitBehindTheirSlowFirstEvent(t *testing.T) {
	log := newClaimLog()
	log.hold = func(message string) {
		if message == dmMessageName(0) {
			time.Sleep(300 * time.Millisecond)
		}
	}
	_, clients := newDevBrokerClients(t, 1)
	a := newIngressReplica(t, clients[0], 0, log)
	startIngress(t, a)

	const events = 6
	for n := range events {
		postDM(t, a, n)
	}

	got := log.await(t, events)
	for n, take := range got {
		if take.message != dmMessageName(n) {
			t.Fatalf("takes = %v, want the events in the order they were sent", got)
		}
	}
}

func TestHTTPSSpool_ThePreviousReleasesEventsAreMovedBehindTheNewQueue(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 2)
	spoolOnPreviousQueue(t, dev, 0, 1, 2, 3)
	replicas := []*Adapter{newIngressReplica(t, clients[0], 0, log), newIngressReplica(t, clients[1], 1, log)}
	postDM(t, replicas[1], 4)
	for _, a := range replicas {
		startIngress(t, a)
	}

	wantTakes(t, log.await(t, 6), 0, 4, 0, 1, 2, 3, 4)
	log.awaitNone(t)
	awaitQueueGone(t, dev, a2a.GoogleChatIngressQueueName("ns", "gw-https"))
	awaitIngressReachesOnlyTheNewQueue(t, dev)
}

func TestHTTPSSpool_ThePreviousReleasesQueueIsMovedAgainWhenRecreated(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev)
	brk := newMoveBroker(clients[0])
	brk.afterDelete = func() {
		if err := createPreviousQueue(context.Background(), dev, strayTopic, 7); err != nil {
			t.Errorf("recreate the previous queue: %v", err)
		}
	}
	a := newIngressReplica(t, brk, 0, log)
	a.spool.moveRecheck = 10 * time.Millisecond
	startIngress(t, a)

	wantTakes(t, log.await(t, 1), 0, 7)
	brk.awaitSteps(t, "delete", "ack", "delete")
}

func TestHTTPSSpool_AMoveWhoseBindFailsIsTriedAgain(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev, 0)
	brk := newMoveBroker(clients[0])
	brk.bindFailures.Store(1)
	a := newIngressReplica(t, brk, 0, log)
	a.spool.moveRecheck = 10 * time.Millisecond
	startIngress(t, a)

	wantTakes(t, log.await(t, 1), 0, 0)
}

func TestHTTPSSpool_AnEventWhoseRepublishFailsIsLeftOnThePreviousQueue(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev, 0)
	brk := newMoveBroker(clients[0])
	brk.publishFailures.Store(1)
	a := newIngressReplica(t, brk, 0, log)
	startIngress(t, a)

	brk.awaitSteps(t, "nack")
	if old := a2a.GoogleChatIngressQueueName("ns", "gw-https"); !dev.HasQueue(old) {
		t.Errorf("the pass whose republish failed deleted %q", old)
	}
}

func TestHTTPSSpool_AMovePassEndsAtItsBudget(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev, 0)
	brk := newMoveBroker(clients[0])
	brk.publishBlocks = true
	a := newIngressReplica(t, brk, 0, log)
	a.spool.moveBudget = 50 * time.Millisecond
	startIngress(t, a)

	select {
	case step := <-brk.steps:
		if step != "nack" {
			t.Fatalf("the event whose republish outlasted the pass was settled with %s, want nack", step)
		}
	case <-time.After(spoolBudget / 5):
		t.Fatalf("the pass did not end within %v of its %v budget", spoolBudget/5, a.spool.moveBudget)
	}
}

func TestHTTPSSpool_AnOldQueueThatKeepsItsSubscriptionIsNotMoved(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev, 0)
	brk := newMoveBroker(clients[0])
	brk.unsubscribeErr = broker.ErrPermissionDenied
	a := newIngressReplica(t, brk, 0, log)
	startIngress(t, a)

	log.awaitNone(t)
	brk.awaitSteps(t)
	if old := a2a.GoogleChatIngressQueueName("ns", "gw-https"); !dev.HasQueue(old) {
		t.Errorf("the move deleted %q, whose subscription it could not remove", old)
	}
}

func TestHTTPSSpool_ARetriedEventFromThePreviousQueueDoesNotHoldTheIngress(t *testing.T) {
	log := newClaimLog()
	log.inFlight = dmMessageName(0)
	dev, clients := newDevBrokerClients(t, 1)
	spoolOnPreviousQueue(t, dev, 0)
	a := newIngressReplica(t, clients[0], 0, log)
	startIngress(t, a)
	wantTakes(t, log.await(t, 1), 0, 0)

	postDM(t, a, 1)

	select {
	case take := <-log.taken:
		wantTakes(t, []spoolTake{take}, 0, 1)
	case <-time.After(retryPace(1) / 2):
		t.Fatalf("event 1 not taken within %v; the ingress waited for event 0's retry", retryPace(1)/2)
	}
}

func TestHTTPSSpool_OnlyAPromotedStandbyMovesThePreviousReleasesEvents(t *testing.T) {
	log := newClaimLog()
	dev, clients := newDevBrokerClients(t, 2)
	spoolOnPreviousQueue(t, dev, 0, 1)
	active := newIngressReplica(t, clients[0], 0, log)
	standby := newIngressReplica(t, clients[1], 1, log)
	startIngress(t, standby)
	postDM(t, active, 2)
	log.awaitNone(t)

	if err := active.Stop(t.Context()); err != nil {
		t.Fatalf("Stop of the active replica: %v", err)
	}

	wantTakes(t, log.await(t, 4), 1, 2, 0, 1, 2)
}
