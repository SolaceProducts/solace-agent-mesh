// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func TestStepReplyCopy_AnUnrecordedCopyWarnsWhetherTheBrokerDeliversItAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		newMessage func(id, topic string, payload []byte, ack, nack func()) *broker.Message
		want       string
		notWant    string
	}{
		{"a broker that redelivers", broker.NewRedeliverableMessage, "asking the event broker to deliver it again", "does not deliver it again"},
		{"a broker that does not redeliver", broker.NewDeliveredMessage, "does not deliver it again", "asking the event broker to deliver it again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logged strings.Builder
			var logMu sync.Mutex
			awe := startCheckpointAWEWith(t, fourStepWorkflow(), sharedStoreURL(t),
				&stubServices{brk: &capturingBroker{}, features: flagsOn(features.KeyWorkflowCheckpointResume),
					logger: slog.New(slog.NewTextHandler(&lockedWriter{w: &logged, mu: &logMu}, &slog.HandlerOptions{Level: slog.LevelWarn}))})
			awe.w.stepReplyWriter = &failingStepReplyWriter{next: awe.w.runRepo(), failures: 100}
			awe.w.stepReplyRecordRetries = nil

			var settled settleCounter
			subTaskID := "sub-unrecorded-" + strings.ReplaceAll(tc.name, " ", "-")
			awe.w.recordStepReply(t.Context(), tc.newMessage("copy-"+subTaskID,
				a2a.PeerResponseTopic(awe.w.cfg.Namespace, awe.w.cfg.Name, subTaskID),
				stepReplyPayload(t, subTaskID, "text"),
				func() { settled.acks.n.Add(1) },
				func() { settled.nacks.n.Add(1) }))

			if settled.nacks.acks() != 1 || settled.acks.acks() != 0 {
				t.Errorf("acks %d, nacks %d; want the copy returned", settled.acks.acks(), settled.nacks.acks())
			}
			logMu.Lock()
			defer logMu.Unlock()
			if !strings.Contains(logged.String(), tc.want) || strings.Contains(logged.String(), tc.notWant) {
				t.Errorf("log = %s\nwant %q and not %q", logged.String(), tc.want, tc.notWant)
			}
		})
	}
}
