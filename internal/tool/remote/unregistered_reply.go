// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func ReplyOfUnregisteredToolMayBeRetried(payload []byte) bool {
	failure := parseResponse(payload).err
	return failure != nil && (failure.Code.Retryable() || failure.Code == remotetool.ErrToolNotFound)
}

func ResultFromReplyOfTool(toolName string, payload []byte) *tool.Result {
	roe := parseResponse(payload)
	if roe.err != nil {
		return invokeFailureOf(toolName, &InvokeError{
			Code:       roe.err.Code,
			Message:    roe.err.Message,
			StderrTail: roe.err.StderrTail,
			StackTrace: roe.err.StackTrace,
		})
	}
	return resultOfResponse(&InvokeResponse{Result: *roe.result})
}
