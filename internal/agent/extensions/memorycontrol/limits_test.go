// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func callHandler(t *testing.T, handlers map[string]extensions.Handler, method string, params any) (any, *extensions.Error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("Marshal(%s params): %v", method, err)
	}
	return handlers[method](t.Context(), extensions.RequestInfo{UserID: "alice"}, raw)
}

func TestHandlersHoldPeopleToTheAgentsLimits(t *testing.T) {
	t.Parallel()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{MaxEntries: 1, MaxEntryChars: 20}, slog.New(slog.DiscardHandler))

	res, extErr := callHandler(t, handlers, MethodList, struct{}{})
	if extErr != nil {
		t.Fatalf("%s: %+v", MethodList, extErr)
	}
	if list, ok := res.(ListResult); !ok || list.MaxEntries != 1 || list.MaxEntryChars != 20 {
		t.Errorf("%s limits = %+v, want MaxEntries 1 and MaxEntryChars 20 from the agent's config", MethodList, res)
	}

	added, extErr := callHandler(t, handlers, MethodAdd, AddParams{Kind: "fact", Content: "Works in Lisbon"})
	if extErr != nil {
		t.Fatalf("first %s: %+v", MethodAdd, extErr)
	}
	if _, extErr := callHandler(t, handlers, MethodAdd, AddParams{Kind: "fact", Content: "Works in Porto"}); extErr == nil {
		t.Errorf("second %s with MaxEntries 1 was accepted", MethodAdd)
	}
	entry := added.(Entry)
	if _, extErr := callHandler(t, handlers, MethodEdit, EditParams{ID: entry.ID, Version: entry.Version, Content: "Works in the Lisbon office on Tuesdays"}); extErr == nil {
		t.Errorf("%s past MaxEntryChars 20 was accepted", MethodEdit)
	}
}
