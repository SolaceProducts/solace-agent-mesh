// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestResultFromReplyOfToolNeedsOnlyTheToolsName(t *testing.T) {
	t.Parallel()

	t.Run("a result", func(t *testing.T) {
		t.Parallel()
		result := ResultFromReplyOfTool("report", adoptedReplyPayload(t, map[string]any{"message": "report ready"}))

		if result.Status != tool.StatusSuccess || !strings.Contains(result.Message, "report ready") {
			t.Errorf("result = %s %q, want the reply's successful result", result.Status, result.Message)
		}
	})

	t.Run("a failure", func(t *testing.T) {
		t.Parallel()
		result := ResultFromReplyOfTool("report", errorReplyPayload("EXECUTION_ERROR"))

		if result.Status == tool.StatusSuccess || result.FailedDetail == nil || result.FailedDetail.Code != string(remotetool.ErrExecutionError) {
			t.Fatalf("result = %s %q %+v, want the runtime's EXECUTION_ERROR", result.Status, result.Message, result.FailedDetail)
		}
		if !strings.Contains(result.Message, `remote tool "report"`) {
			t.Errorf("failure message = %q, want it to name the tool", result.Message)
		}
	})
}

func TestReplyOfUnregisteredToolMayBeRetriedWhenTheRuntimeWasUnavailableOrDidNotKnowTheTool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{"a successful reply", adoptedReplyPayload(t, map[string]any{"message": "ok"}), false},
		{"the runtime being unavailable", errorReplyPayload("TOOL_NOT_AVAILABLE"), true},
		{"a tool the runtime does not know, which a connector tool's caller retries", errorReplyPayload("TOOL_NOT_FOUND"), true},
		{"a failing tool", errorReplyPayload("EXECUTION_ERROR"), false},
		{"an unparseable reply", []byte("not json"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ReplyOfUnregisteredToolMayBeRetried(tt.payload); got != tt.want {
				t.Errorf("ReplyOfUnregisteredToolMayBeRetried() = %v, want %v", got, tt.want)
			}
		})
	}
}
