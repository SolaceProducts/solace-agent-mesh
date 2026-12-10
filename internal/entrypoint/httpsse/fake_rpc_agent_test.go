// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"path"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/a2arpc"
)

var observedRequestTTLs sync.Map

var observedRequestAgents sync.Map

func observedAgents(core *entrypoint.GatewayCore) []string {
	perCore, ok := observedRequestAgents.Load(core)
	if !ok {
		return nil
	}
	log := perCore.(*requestAgentLog)
	log.mu.Lock()
	defer log.mu.Unlock()
	return append([]string(nil), log.agents...)
}

type requestAgentLog struct {
	mu     sync.Mutex
	agents []string
}

func observedRequestTTL(core *entrypoint.GatewayCore, method string) (time.Duration, bool) {
	perCore, ok := observedRequestTTLs.Load(core)
	if !ok {
		return 0, false
	}
	ttl, ok := perCore.(*sync.Map).Load(method)
	if !ok {
		return 0, false
	}
	return ttl.(time.Duration), true
}

type fakeRPCAgentReply func(req *a2a.Request, props a2a.UserProperties) *a2a.Response

func startFakeRPCAgent(t *testing.T, core *entrypoint.GatewayCore, agentName string, reply fakeRPCAgentReply) {
	t.Helper()
	startFakeRPCAgentNamed(t, core, []string{agentName}, reply)
}

func startFakeRPCAgentNamed(t *testing.T, core *entrypoint.GatewayCore, agentNames []string, reply fakeRPCAgentReply) {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("dev broker connect: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })

	const ns = "test-ns"
	const gw = "test-gw"

	agentQ, qErr := brk.CreateQueue("agent-req", broker.QueueOptions{Named: true})
	if qErr != nil {
		t.Fatalf("create agent queue: %v", qErr)
	}
	for _, agentName := range agentNames {
		if subErr := brk.Subscribe(agentQ, a2a.AgentRequestTopic(ns, agentName)); subErr != nil {
			t.Fatalf("subscribe agent topic: %v", subErr)
		}
	}
	client := a2arpc.New(a2arpc.Config{Broker: brk, Namespace: ns, GatewayID: gw, Timeout: 2 * time.Second})
	core.SetRPCClient(client)
	perCore := &sync.Map{}
	observedRequestTTLs.Store(core, perCore)
	agentLog := &requestAgentLog{}
	observedRequestAgents.Store(core, agentLog)
	t.Cleanup(func() { observedRequestAgents.Delete(core) })
	t.Cleanup(func() { observedRequestTTLs.Delete(core) })

	loopCtx, cancelLoops := context.WithCancel(t.Context())

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			msg, err := brk.Receive(loopCtx, agentQ)
			if err != nil {
				return
			}
			if msg == nil {
				continue
			}
			var req a2a.Request
			if jErr := json.Unmarshal(msg.Payload, &req); jErr != nil {
				msg.Ack()
				continue
			}
			perCore.Store(req.Method, msg.TTL)
			agentLog.mu.Lock()
			agentLog.agents = append(agentLog.agents, path.Base(msg.Topic))
			agentLog.mu.Unlock()
			props := a2a.DecodeUserProperties(msg.UserProperties)
			resp := reply(&req, props)
			resp.JSONRPC = "2.0"
			resp.ID = req.ID
			payload, _ := json.Marshal(resp)
			_ = brk.Publish(loopCtx, props.ReplyTo, &broker.Message{Payload: payload})
			msg.Ack()
		}
	}()
	t.Cleanup(wg.Wait)
	t.Cleanup(cancelLoops)
}
