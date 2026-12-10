// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestADestructiveSwitchIsNeverInferredFromMissingParams(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{}, slog.New(slog.DiscardHandler))

	alice := svc.ForUser(ctx, "alice", "billing", agentmemory.Config{}, agentmemory.Source{})
	proposed, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing_usage table")
	if err != nil {
		t.Fatalf("AddTo(agent): %v", err)
	}

	for _, raw := range []string{`{}`, `null`, ``} {
		_, extErr := handlers[MethodSetEnabled](ctx, extensions.RequestInfo{UserID: "alice"}, json.RawMessage(raw))
		if extErr == nil || extErr.Code != codeInvalidParams {
			t.Errorf("memory/settings with %q = %+v, want an invalid-params error", raw, extErr)
		}
	}
	if view, viewErr := svc.UserMemory(ctx, "alice", agentmemory.Config{}); viewErr != nil || view.Settings.Disabled {
		t.Fatalf("settings after refused calls = %+v, %v; want memory still on", view.Settings, viewErr)
	}

	review := map[string]any{"agentName": "billing", "id": proposed.ID, "version": proposed.Version}
	params, err := json.Marshal(review)
	if err != nil {
		t.Fatalf("Marshal the review params %v: %v", review, err)
	}
	_, extErr := handlers[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "bob"}, params)
	if extErr == nil || extErr.Code != codeInvalidParams {
		t.Errorf("knowledge/review without approve = %+v, want an invalid-params error", extErr)
	}
	if pending, err := svc.PendingKnowledge(ctx); err != nil || len(pending) != 1 || pending[0].ReviewState != agentmemory.ReviewPending {
		t.Errorf("proposal after a review with no decision = %+v, %v; want it still pending", pending, err)
	}
}

func TestAnExplicitFalseStillDoesWhatItSays(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{}, slog.New(slog.DiscardHandler))

	if _, extErr := handlers[MethodSetEnabled](ctx, extensions.RequestInfo{UserID: "alice"}, json.RawMessage(`{"enabled":false}`)); extErr != nil {
		t.Fatalf("memory/settings enabled=false: %+v", extErr)
	}
	if view, err := svc.UserMemory(ctx, "alice", agentmemory.Config{}); err != nil || !view.Settings.Disabled {
		t.Errorf("settings after enabled=false = %+v, %v; want memory off", view.Settings, err)
	}

	alice := svc.ForUser(ctx, "bob", "billing", agentmemory.Config{}, agentmemory.Source{})
	proposed, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing_usage table")
	if err != nil {
		t.Fatalf("AddTo(agent): %v", err)
	}
	params, err := json.Marshal(map[string]any{"agentName": "billing", "id": proposed.ID, "version": proposed.Version, "approve": false})
	if err != nil {
		t.Fatalf("Marshal the rejection params: %v", err)
	}
	if _, extErr := handlers[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "carol"}, params); extErr != nil {
		t.Fatalf("memory/knowledge/review approve=false: %+v", extErr)
	}
	if pending, err := svc.PendingKnowledge(ctx); err != nil || len(pending) != 0 {
		t.Errorf("proposal after an explicit rejection = %+v, %v; want it gone from the queue", pending, err)
	}
}

func TestTheReviewHandlerHoldsApprovalsToTheAgentsLimits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{MaxEntries: 1}, slog.New(slog.DiscardHandler))
	svc.RegisterLimits("billing", agentmemory.Config{MaxEntries: 1}, "billing-agent")
	var proposals []agentmemory.Entry
	for _, author := range []string{"alice", "bob"} {
		h := svc.ForUser(ctx, author, "billing", agentmemory.Config{}, agentmemory.Source{})
		p, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the "+author+"_usage table")
		if err != nil {
			t.Fatalf("AddTo(agent) as %s: %v", author, err)
		}
		proposals = append(proposals, p)
	}
	review := func(p agentmemory.Entry) *extensions.Error {
		params, err := json.Marshal(map[string]any{"agentName": "billing", "id": p.ID, "version": p.Version, "approve": true})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		_, extErr := handlers[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, params)
		return extErr
	}
	if extErr := review(proposals[0]); extErr != nil {
		t.Fatalf("first approval: %+v", extErr)
	}
	if extErr := review(proposals[1]); extErr == nil || extErr.Code != codeInvalidParams || !strings.Contains(extErr.Message, "memory is full") {
		t.Errorf("approval past the handler's one-note limit = %+v, want a memory-is-full refusal", extErr)
	}
}

func TestTheEraseAndPurgeHandlersReportWhatTheyDeleted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{}, slog.New(slog.DiscardHandler))
	acme := svc.ForUser(ctx, "alice", "billing", agentmemory.Config{}, agentmemory.Source{ProjectID: "acme"})
	for _, text := range []string{"Acme budget is frozen to Q2", "Acme renews in May"} {
		if _, _, err := acme.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, text); err != nil {
			t.Fatalf("AddTo(project): %v", err)
		}
	}

	if _, extErr := handlers[MethodProjectPurge](ctx, extensions.RequestInfo{UserID: "alice"}, json.RawMessage(`{}`)); extErr == nil || extErr.Code != codeInvalidParams {
		t.Errorf("project/purge with no project id = %+v, want an invalid-params error", extErr)
	}
	res, extErr := handlers[MethodProjectPurge](ctx, extensions.RequestInfo{UserID: "alice"}, json.RawMessage(`{"projectId":"acme"}`))
	if extErr != nil || res != (EraseResult{Deleted: 2}) {
		t.Errorf("project/purge = %v, %+v; want 2 deleted", res, extErr)
	}

	for _, text := range []string{"Works in Lisbon", "Prefers tables", "Uses metric units"} {
		if _, err := svc.AddByPerson(ctx, "bob", agentmemory.Config{}, agentmemory.KindFact, text); err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
	}
	res, extErr = handlers[MethodErase](ctx, extensions.RequestInfo{UserID: "bob"}, nil)
	if extErr != nil || res != (EraseResult{Deleted: 3}) {
		t.Errorf("memory/erase = %v, %+v; want 3 deleted", res, extErr)
	}
}

func TestApprovingKnowledgeIsHeldToTheLimitsOfTheAgentThatOwnsIt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	answering := Handlers(svc, agentmemory.Config{MaxEntries: 1}, slog.New(slog.DiscardHandler))
	svc.RegisterLimits("small", agentmemory.Config{MaxEntries: 1}, "small-agent")
	svc.RegisterLimits("big", agentmemory.Config{MaxEntries: 5}, "big-agent")
	var lastProposals []agentmemory.Entry
	approveTwo := func(agentName string) (first, second *extensions.Error) {
		var proposals []agentmemory.Entry
		for _, author := range []string{"alice", "bob"} {
			h := svc.ForUser(ctx, author, agentName, agentmemory.Config{}, agentmemory.Source{})
			p, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the "+author+"_"+agentName+"_usage table")
			if err != nil {
				t.Fatalf("AddTo(agent) as %s: %v", author, err)
			}
			proposals = append(proposals, p)
		}
		review := func(p agentmemory.Entry) *extensions.Error {
			params, err := json.Marshal(map[string]any{"agentName": agentName, "id": p.ID, "version": p.Version, "approve": true})
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			_, extErr := answering[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, params)
			return extErr
		}
		first = review(proposals[0])
		second = review(proposals[1])
		lastProposals = proposals
		return first, second
	}

	if first, second := approveTwo("big"); first != nil || second != nil {
		t.Errorf("approvals for an agent allowed five notes, answered by a card limited to one = %+v, %+v; want both to succeed on the owning agent's limit", first, second)
	}
	if first, second := approveTwo("small"); first != nil || second == nil || !strings.Contains(second.Message, "memory is full") {
		t.Errorf("approvals for an agent limited to one note = %+v, %+v; want the first to succeed and the second to be refused as full", first, second)
	}
	full := lastProposals[1]
	rejectParams, err := json.Marshal(map[string]any{"agentName": "small", "id": full.ID, "version": full.Version, "approve": false})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if _, extErr := answering[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, rejectParams); extErr != nil {
		t.Errorf("rejecting a proposal when the agent's knowledge is full = %+v, want it allowed: a rejection adds nothing", extErr)
	}
	first, second := approveTwo("ghost")
	for _, extErr := range []*extensions.Error{first, second} {
		if extErr == nil || extErr.Code != extensions.CodeConflict {
			t.Errorf("approval for an agent the answering process does not host = %+v, want a conflict: with no known limit nothing may be approved", extErr)
		}
	}
	if pending, err := svc.PendingKnowledge(ctx); err != nil || len(pending) < 2 {
		t.Errorf("proposals pending after the refused approvals = %d, %v; want the unhosted agent's two still waiting", len(pending), err)
	}
	reject := func(p agentmemory.Entry) *extensions.Error {
		params, marshalErr := json.Marshal(map[string]any{"agentName": "ghost", "id": p.ID, "version": p.Version, "approve": false})
		if marshalErr != nil {
			t.Fatalf("Marshal: %v", marshalErr)
		}
		_, extErr := answering[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, params)
		return extErr
	}
	for _, p := range lastProposals {
		if extErr := reject(p); extErr != nil {
			t.Errorf("rejecting a proposal of an agent the process does not host = %+v, want it allowed: a rejection adds nothing", extErr)
		}
	}
}

func TestARefusedApprovalForUnknownLimitsIsLoggedWithTheAgentAndTheEntry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})).With("agentName", "receiver")
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	handlers := Handlers(svc, agentmemory.Config{}, logger)
	proposal, _, err := svc.ForUser(ctx, "alice", "ghost", agentmemory.Config{}, agentmemory.Source{}).AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
	if err != nil {
		t.Fatalf("AddTo: %v", err)
	}
	params, err := json.Marshal(map[string]any{"agentName": "ghost", "id": proposal.ID, "version": proposal.Version, "approve": true})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	_, extErr := handlers[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, params)

	if extErr == nil || extErr.Code != extensions.CodeConflict {
		t.Fatalf("approval = %+v, want a conflict", extErr)
	}
	found, raw := refusalLine(logs.String())
	if found == nil || found["level"] != "WARN" || found["ownerAgentName"] != "ghost" || found["agentName"] != "receiver" || found["entryID"] != proposal.ID {
		t.Errorf("refusal line = %v, want a Warn naming the receiving agent, the owning agent and the entry; logs: %s", found, logs.String())
	}
	if strings.Count(raw, `"agentName"`) != 1 {
		t.Errorf("refusal line %s carries the agentName key more than once", raw)
	}
	if strings.Contains(logs.String(), "billing") {
		t.Error("the log carries note text")
	}
}

func refusalLine(logs string) (map[string]any, string) {
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		rec := map[string]any{}
		if json.Unmarshal([]byte(line), &rec) == nil && strings.HasPrefix(fmt.Sprint(rec["msg"]), "agent memory approval refused") {
			return rec, line
		}
	}
	return nil, ""
}

func TestAnApprovalOfAnUnknownProposalIsNotLoggedAsARefusalForUnknownLimits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	svc.RegisterLimits("ghost", agentmemory.Config{}, "ghost-agent")
	handlers := Handlers(svc, agentmemory.Config{}, logger)
	params, err := json.Marshal(map[string]any{"agentName": "ghost", "id": "no-such-proposal", "version": 1, "approve": true})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	_, extErr := handlers[MethodKnowledgeReview](ctx, extensions.RequestInfo{UserID: "rita"}, params)

	if extErr == nil {
		t.Fatal("approval of a proposal that does not exist = nil, want an error")
	}
	if found, _ := refusalLine(logs.String()); found != nil {
		t.Errorf("an unknown proposal was logged as %v, want no refusal line: the limits were known", found)
	}
}
