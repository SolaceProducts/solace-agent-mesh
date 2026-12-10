// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"encoding/json"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestRegisteredMemoryControlUsesTheAgentsLimits(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Limits = agentmemory.Config{MaxEntries: 7, MaxEntryChars: 33}
	registerMemoryFully(agent)

	call := func(method string, params any) (any, *extensions.Error) {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatalf("Marshal(%s params): %v", method, err)
		}
		return agent.extensions.Dispatch(t.Context(), memorycontrol.URI, method, extensions.RequestInfo{UserID: "alice"}, raw)
	}
	res, extErr := call(memorycontrol.MethodList, struct{}{})
	if extErr != nil {
		t.Fatalf("%s: %+v", memorycontrol.MethodList, extErr)
	}
	if list, ok := res.(memorycontrol.ListResult); !ok || list.MaxEntries != 7 || list.MaxEntryChars != 33 {
		t.Errorf("%s limits = %+v, want MaxEntries 7 and MaxEntryChars 33 from the agent's agent_memory config", memorycontrol.MethodList, res)
	}
	if _, extErr := call(memorycontrol.MethodAdd, memorycontrol.AddParams{Kind: "fact", Content: "A note that is longer than thirty-three characters"}); extErr == nil {
		t.Errorf("%s past the agent's max_entry_chars was accepted", memorycontrol.MethodAdd)
	}
}
