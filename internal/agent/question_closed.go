// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const (
	questionTimedOut  = "timed_out"
	questionCancelled = "cancelled"
)

func questionClosedSignal(requestID, status string) map[string]any {
	return map[string]any{
		"type":       string(a2a.SignalUserInputResponse),
		"request_id": requestID,
		"status":     status,
	}
}

func (a *Agent) publishQuestionClosed(sp *StatusPublisher, requestID, status string) {
	if sp == nil || requestID == "" {
		return
	}
	ctx, cancel := detach(context.Background())
	defer cancel()
	sp.PublishGenericSignal(ctx, questionClosedSignal(requestID, status), string(a2a.SignalUserInputResponse))
}

func questionTimedOutResponse(requestID string) *a2a.UserInputResponseData {
	return &a2a.UserInputResponseData{RequestID: requestID, Status: questionTimedOut}
}

func (a *Agent) announceQuestionClosed(state *TaskExecutionState, pc *PendingToolCall, resp *a2a.UserInputResponseData) {
	a.announceQuestionClosedVia(a.statusPublisherFor, state, pc, resp)
}

func (a *Agent) announceQuestionClosedForATaskHeldElsewhere(state *TaskExecutionState, pc *PendingToolCall, resp *a2a.UserInputResponseData) {
	a.announceQuestionClosedVia(a.unsequencedStatusPublisherFor, state, pc, resp)
}

func (a *Agent) announceQuestionClosedVia(publisherFor func(*TaskExecutionState) *StatusPublisher, state *TaskExecutionState, pc *PendingToolCall, resp *a2a.UserInputResponseData) {
	if state == nil || pc == nil || pc.Kind.answeredOnlyByApprovers() {
		return
	}
	a.publishQuestionClosed(publisherFor(state), resp.RequestID, resp.Status)
	a.closeQuestionInInbox(resp, state.UserProps.UserID)
}

func (a *Agent) closeQuestionInInbox(resp *a2a.UserInputResponseData, recipientUserID string) {
	if recipientUserID == "" || resp.Status == questionTimedOut || !a.notifyHILEnabled() {
		return
	}
	closed := a2a.UserInputResponseData{Type: string(a2a.SignalUserInputResponse), RequestID: resp.RequestID, Status: resp.Status}
	if approved, ok := resp.Data["approved"].(bool); ok {
		closed.Data = map[string]any{"approved": approved}
	}
	payload, err := json.Marshal(closed)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), withdrawApprovalTimeout)
	defer cancel()
	msg := &broker.Message{Payload: payload, UserProperties: map[string]string{
		a2a.PropReplyTo: a2a.NotifyResponseTopic(a.cfg.Namespace, a.cfg.Name, resp.RequestID),
	}}
	if err := a.svc.Broker().PublishGuaranteed(ctx, a2a.NotifyReplyTopic(a.cfg.Namespace, resp.RequestID), msg); err != nil {
		a.logger.Warn("notify: could not close the inbox item of a question answered elsewhere; it stays open until it expires",
			"requestID", resp.RequestID, "error", err)
	}
}
