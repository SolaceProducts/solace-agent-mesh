// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/remote"
)

func (a *Agent) replySubscriptions() []string {
	return []string{
		a2a.PeerResponseSubscription(a.cfg.Namespace, a.cfg.Name),
		remotetool.ResponseSubscription(a.cfg.Namespace, a.cfg.Name),
	}
}

func (a *Agent) queueRepliesOnRequestQueue(brk broker.Broker, requestQueue broker.Queue) error {
	for _, sub := range a.replySubscriptions() {
		if err := brk.Subscribe(requestQueue, sub); err != nil {
			return fmt.Errorf("subscribe %s on the request queue: %w", sub, err)
		}
	}
	return nil
}

type queuedReply struct {
	work        orphanAdoption
	awaitedHere func() bool
}

func (a *Agent) queuedReplyOf(msg *broker.Message) (queuedReply, bool) {
	if subTaskID, ok := strings.CutPrefix(msg.Topic, a2a.PeerResponseTopic(a.cfg.Namespace, a.cfg.Name, "")); ok && subTaskID != "" {
		return queuedReply{
			work:        peerAdoption(subTaskID, msg),
			awaitedHere: func() bool { return a.peerRouter != nil && a.peerRouter.Awaits(subTaskID) },
		}, true
	}
	if corrID, ok := strings.CutPrefix(msg.Topic, remotetool.ResponseTopic(a.cfg.Namespace, a.cfg.Name, "")); ok && corrID != "" {
		return queuedReply{
			work:        a.queuedRemoteToolReplyAdoption(corrID, msg.Payload),
			awaitedHere: func() bool { return a.remoteReplyAwaitedHere(corrID) },
		}, true
	}
	return queuedReply{}, false
}

func (a *Agent) remoteReplyAwaitedHere(corrID string) bool {
	asked := make(map[*remote.Executor]bool)
	for _, t := range a.tools.ListTools() {
		rt, ok := t.(*remote.Tool)
		if !ok || rt.Executor() == nil || asked[rt.Executor()] {
			continue
		}
		asked[rt.Executor()] = true
		if rt.Executor().AwaitsReply(corrID) {
			return true
		}
	}
	return false
}

func (a *Agent) routeQueuedReply(msg *broker.Message) bool {
	reply, ok := a.queuedReplyOf(msg)
	if !ok {
		return false
	}
	if a.checkpoints == nil || reply.awaitedHere() {
		msg.Ack()
		return true
	}
	reply.work.returnsToBroker = true
	reply.work.onSettled = func(recorded bool) {
		if recorded {
			msg.Ack()
			return
		}
		a.returnQueuedReply(msg, reply.work)
	}
	if !a.queueOrphanAdoption(reply.work) {
		a.returnQueuedReply(msg, reply.work)
	}
	return true
}

const defaultQueuedReplyReturnWait = 2 * time.Second

func (a *Agent) returnQueuedReply(msg *broker.Message, work orphanAdoption) {
	logger := a.logger.With("traceID", a2a.DecodeUserProperties(msg.UserProperties).TraceID, "corrID", work.corrID, "source", work.source)
	if !msg.NackRedelivers() {
		logger.Warn("could not record a reply taken from the request queue; this broker does not deliver it again, so the copy is lost")
		msg.Nack()
		return
	}
	if a.stopping.Load() {
		logger.Debug("returning an unrecorded reply to the request queue at once because the agent is stopping")
		msg.Nack()
		return
	}
	logger.Debug("returning an unrecorded reply to the request queue after a wait",
		"redelivered", msg.Redelivered, "returnAfter", a.queuedReplyReturnWait)
	if warn, returned := a.queuedReplyReturns.note(time.Now()); warn {
		a.logger.Warn("replies taken from the request queue could not be recorded and were returned for the event broker to deliver again; each is lost once the queue's redelivery limit is reached, and returned until it is recorded when that limit is 0",
			"returned", returned, "latestSource", work.source, "returnAfter", a.queuedReplyReturnWait)
	}
	time.AfterFunc(a.queuedReplyReturnWait, msg.Nack)
}
