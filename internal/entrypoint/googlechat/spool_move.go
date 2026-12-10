// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package googlechat

import (
	"context"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker/migration"
)

const (
	spoolMoveBudget  = 2 * time.Minute
	spoolMoveRecheck = 3 * time.Minute
)

func (s *brokerSpool) onBindState(state broker.BindState) {
	active := state == broker.BindActive
	s.active.Store(active)
	s.logger.Info("google chat ingress queue bind state changed", "queue", s.queueName, "state", state.String())
	if !active {
		s.endMove()
		return
	}
	select {
	case s.activated <- struct{}{}:
	default:
	}
}

func (s *brokerSpool) runMoves(ctx context.Context) {
	for s.awaitActive(ctx) && s.moveOldQueue(ctx) {
		if !sleepCtx(ctx, s.moveRecheck) {
			return
		}
	}
}

func (s *brokerSpool) awaitActive(ctx context.Context) bool {
	for !s.active.Load() {
		select {
		case <-s.activated:
		case <-ctx.Done():
			return false
		}
	}
	return ctx.Err() == nil
}

func (s *brokerSpool) moveOldQueue(ctx context.Context) (again bool) {
	passCtx, cancel := context.WithTimeout(ctx, s.moveBudget)
	defer cancel()
	s.setMoveCancel(cancel)
	defer s.setMoveCancel(nil)
	if !s.active.Load() {
		return true
	}
	var republishErr error
	again, err := migration.MoveQueue(passCtx, s.brk, migration.MovedQueue{
		Queue:              s.oldQueue,
		Topics:             []string{s.topic},
		Idle:               s.moveIdle,
		RequireUnsubscribe: true,
	}, func(ctx context.Context, msg *broker.Message) {
		if republishErr = s.republish(ctx, msg); republishErr != nil {
			msg.Nack()
			cancel()
			return
		}
		msg.Ack()
	}, s.logger)
	if republishErr != nil {
		err = republishErr
	}
	if err != nil && ctx.Err() == nil && s.active.Load() {
		s.logger.Warn("google chat previous ingress queue move cut short; the rest waits for the re-check", "queue", s.oldQueue, "error", err)
	}
	return again || err != nil
}

func (s *brokerSpool) republish(ctx context.Context, msg *broker.Message) error {
	publishCtx, cancel := context.WithTimeout(ctx, spoolBudget)
	defer cancel()
	return s.brk.PublishGuaranteed(publishCtx, s.topic, &broker.Message{
		Topic:          s.topic,
		Payload:        msg.Payload,
		UserProperties: msg.UserProperties,
	})
}

func (s *brokerSpool) setMoveCancel(cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelMove = cancel
}

func (s *brokerSpool) endMove() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelMove != nil {
		s.cancelMove()
	}
}
