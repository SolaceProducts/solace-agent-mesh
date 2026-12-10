// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
)

type syncNotifyPayload struct {
	Reason string `json:"reason"`
	Name   string `json:"name"`
}

func (w *Worker) syncNotifyDispatchLoop(ctx context.Context) {
	for {
		msg, err := w.svc.Broker().Receive(ctx, w.syncNotifyQueue)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.logger.Error("sync notify receive error", "error", err)
			continue
		}
		if msg == nil {
			continue
		}

		category := extractSyncCategory(msg.Topic)
		if category == a2a.SyncCategoryState {
			w.handlePlatformState(msg.Payload)
			msg.Ack()
			continue
		}
		var payload syncNotifyPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			w.logger.Warn("sync notify payload unmarshal failed", "topic", msg.Topic, "error", err)
			msg.Ack()
			continue
		}

		switch category {
		case "tools":
			w.handleToolSyncEvent(ctx, msg.Topic, payload)
		case "skills":
			w.handleSkillSyncEvent(ctx, msg.Topic, payload)
		default:
			w.logger.Warn("sync notify with unknown category", "topic", msg.Topic, "category", category)
			msg.Ack()
			continue
		}
		w.hasSeenSyncEvent.Store(true)
		msg.Ack()
	}
}

func (w *Worker) handleToolSyncEvent(ctx context.Context, topic string, payload syncNotifyPayload) {
	if payload.Name == "" {
		return
	}
	if payload.Reason == "tool.deleted" {
		w.platform.forget(payload.Name, false)
		w.clearPackageFetchPending(payload.Name)
		w.queuePackageRemoval(payload.Name)
	} else if w.platform.isKnown() {
		w.askPlatformState(ctx)
		return
	} else {
		w.requestFetch(payload.Name, false)
	}
	w.askPlatformState(ctx)
	if w.packageProcessor == nil {
		w.logger.Warn("sync rescan requested but packageProcessor is nil; toolsets_dir likely unset",
			"topic", topic, "pkg", payload.Name, "reason", payload.Reason)
	}
	w.signalReconcile(reconcileReasonPush)
	w.logger.Debug("package sync triggered by broker notification", "topic", topic)
}

func (w *Worker) handleSkillSyncEvent(ctx context.Context, topic string, payload syncNotifyPayload) {
	if payload.Name == "" {
		return
	}
	if payload.Reason == "skill.deleted" {
		w.platform.forget(payload.Name, true)
		w.clearSkillFetchPending(payload.Name)
		w.queueSkillRemoval(payload.Name)
	} else if w.platform.isKnown() {
		w.askPlatformState(ctx)
		return
	} else {
		w.requestFetch(payload.Name, true)
	}
	w.askPlatformState(ctx)
	w.signalReconcile(reconcileReasonPush)
	w.logger.Debug("skill sync triggered by broker notification", "topic", topic)
}

func extractSyncCategory(topic string) string {
	if topic == "" {
		return ""
	}
	idx := strings.LastIndex(topic, "/")
	if idx < 0 {
		return ""
	}
	return topic[idx+1:]
}
