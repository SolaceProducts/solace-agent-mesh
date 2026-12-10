// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const cancelStoreTimeout = 10 * time.Second

func (p *ProxyInstance) forwardTopic() string {
	return a2a.AgentForwardTopic(p.cfg.Namespace, p.cfg.Name)
}

func (p *ProxyInstance) subscribeForwarded() (broker.Queue, error) {
	brk := p.svc.Broker()
	fq, err := brk.CreateDirectSubscription()
	if err != nil {
		return nil, fmt.Errorf("create forward subscription: %w", err)
	}
	if err := brk.Subscribe(fq, p.forwardTopic()); err != nil {
		_ = brk.DeleteQueue(fq.Name())
		return nil, fmt.Errorf("subscribe forward: %w", err)
	}
	return fq, nil
}

func (p *ProxyInstance) receiveForwardedLoop(ctx context.Context, q broker.Queue) {
	broker.RunReceiveLoop(ctx, p.svc.Broker(), q, p.logger, broker.ReceiveLoopOptions{}, func(msg *broker.Message) {
		msg.Ack()
		go p.handleForwarded(ctx, msg)
	})
}

func (p *ProxyInstance) handleForwarded(ctx context.Context, msg *broker.Message) {
	var req a2a.Request
	if err := json.Unmarshal(msg.Payload, &req); err != nil {
		p.logger.Warn("dropping a passed-on message that is not a valid request", "error", err)
		return
	}
	if req.Method == "tasks/cancel" {
		p.cancelHere(ctx, req.ID)
		return
	}
	authResp := p.extractAuthResponse(&req)
	if authResp == nil {
		return
	}
	tc := p.tasks.Get(authResp.TargetAgentTaskID)
	if tc == nil {
		p.logger.Debug("passed-on sign-in answer for a task this AWE does not hold", "taskID", authResp.TargetAgentTaskID)
		return
	}
	p.applySignIn(ctx, tc, a2a.DecodeUserProperties(msg.UserProperties).UserID, authResp)
}

func (p *ProxyInstance) storeCancel(taskID string) bool {
	if p.svc == nil || p.svc.Sessions() == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), cancelStoreTimeout)
	defer cancel()
	err := p.svc.Sessions().RecordTaskCancel(ctx, session.TaskCancel{TaskID: taskID, AppName: p.cfg.Name, RequestedAt: time.Now()})
	if err != nil {
		p.logger.Warn("could not store a cancel for the AWE running the task; asking the broker to deliver it again",
			"taskID", taskID, "error", err)
		return false
	}
	return true
}

func (p *ProxyInstance) passOn(ctx context.Context, payload []byte, userProps map[string]string, taskID string) {
	if err := p.svc.Broker().Publish(ctx, p.forwardTopic(), &broker.Message{
		Payload:        payload,
		UserProperties: userProps,
	}); err != nil {
		p.logger.Warn("could not pass a message on to the AWE running its task",
			"taskID", taskID, "error", err)
	}
}

func (p *ProxyInstance) HolderSweep(_ context.Context, cancelledTaskIDs []string) {
	runCtx := p.runCtx.Load()
	if runCtx == nil || (*runCtx).Err() != nil {
		return
	}
	for _, taskID := range cancelledTaskIDs {
		p.cancelHere(*runCtx, taskID)
	}
}
