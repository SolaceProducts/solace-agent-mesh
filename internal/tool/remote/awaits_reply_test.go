// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"context"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

func TestAnExecutorAwaitsTheReplyToASchemaRequestOnlyWhileItWaits(t *testing.T) {
	t.Parallel()
	exe, brk := newTestExecutor(t)
	startExecutor(t, exe)
	const toolName = "awaited_schema_tool"
	captureQ, err := brk.CreateQueue("capture-awaited-schema", broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("CreateQueue: %v", err)
	}
	if err = brk.Subscribe(captureQ, remotetool.InitRequestTopic(testNamespace, toolName)); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = exe.RequestToolSchema(ctx, toolName, nil, time.Minute)
	}()
	captureCtx, captureCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer captureCancel()
	msg, err := brk.Receive(captureCtx, captureQ)
	if err != nil {
		t.Fatalf("capture init_request: %v", err)
	}
	msg.Ack()

	if !exe.AwaitsReply(msg.CorrelationID) {
		t.Error("AwaitsReply = false while the schema request waits for its reply")
	}
	cancel()
	<-done
	if exe.AwaitsReply(msg.CorrelationID) {
		t.Error("AwaitsReply = true after the schema request stopped waiting")
	}
}

func TestAnExecutorAwaitsTheReplyToAnInvocationOnlyWhileItWaits(t *testing.T) {
	t.Parallel()
	exe, _ := newTestExecutor(t)
	startExecutor(t, exe)
	const corrID = "corr-awaited-invoke"
	call, err := exe.Begin(context.Background(), corrID, &InvokeRequest{ToolName: "awaited_invoke_tool", TimeoutSeconds: 30}, nil)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}

	if !exe.AwaitsReply(corrID) {
		t.Error("AwaitsReply = false while the invocation waits for its reply")
	}
	call.Cancel()
	if exe.AwaitsReply(corrID) {
		t.Error("AwaitsReply = true after the invocation was cancelled")
	}
}
