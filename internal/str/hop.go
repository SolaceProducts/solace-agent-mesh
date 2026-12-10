// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const hopLifetimeWithoutDeadline = DefaultRemoteToolTimeoutSeconds * time.Second

func (w *Worker) hopCall(ctx context.Context, msg *broker.Message, log *slog.Logger, answerAtLimit func()) {
	hops := remotetool.HopCount(msg.UserProperties)
	if hops >= remotetool.MaxHops {
		log.Warn("no STR on this queue could serve the call within the hop limit", "hops", hops)
		answerAtLimit()
		return
	}
	now := time.Now()
	deadline, ok := remotetool.Deadline(msg.UserProperties)
	if !ok {
		deadline = now.Add(hopLifetimeWithoutDeadline)
	}
	remaining := deadline.Sub(now)
	if remaining <= 0 {
		log.Debug("call is past its deadline; dropping instead of passing it on", "hops", hops)
		msg.Ack()
		return
	}
	hopped := &broker.Message{
		Payload:        msg.Payload,
		UserProperties: remotetool.HopProperties(msg.UserProperties, w.queue.Name(), deadline),
		ReplyTo:        msg.ReplyTo,
		CorrelationID:  msg.CorrelationID,
		TTL:            remaining,
	}
	for attempt := 1; ; attempt++ {
		if w.leavingCalls.Load() {
			return
		}
		err := w.svc.Broker().PublishGuaranteed(ctx, msg.Topic, hopped)
		if err == nil {
			log.Debug("passed the call on to another STR", "hops", hops+1)
			msg.Ack()
			return
		}
		if ctx.Err() != nil {
			return
		}
		if attempt == answerPublishAttempts {
			log.Warn("could not pass the call on; leaving it for redelivery", "hops", hops, "error", err)
			msg.Nack()
			return
		}
		time.Sleep(answerPublishRetryDelay)
	}
}

func (w *Worker) answerCallNoSTRServes(msg *broker.Message, log *slog.Logger, toolName string) {
	w.answerCall(msg, log, func() error {
		return w.publishError(msg, remotetool.ErrToolNotAvailable, fmt.Sprintf("tool %q is not currently available on any worker", toolName))
	})
}
