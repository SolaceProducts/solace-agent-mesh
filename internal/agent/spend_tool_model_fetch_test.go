// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/awe/bindings"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/samapp"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type platformModels struct {
	registry *bindings.BindingsRegistry
	clients  map[string]*mockLLM
	ids      map[string]string

	mu          sync.Mutex
	asked       map[string]int
	unreachable map[string]bool
}

type modelCatalog struct {
	chat        map[string]string
	decision    []string
	unreachable []string
}

func serveModels(t *testing.T, f *spendFixture, catalog modelCatalog) *platformModels {
	t.Helper()
	p := &platformModels{clients: map[string]*mockLLM{}, ids: map[string]string{}, asked: map[string]int{}, unreachable: map[string]bool{}}
	for key := range catalog.chat {
		p.ids[key] = idgen.New()
	}
	for _, key := range catalog.unreachable {
		p.unreachable[key] = true
	}
	fetch := func(_ context.Context, key string) (map[string]any, error) {
		p.mu.Lock()
		p.asked[key]++
		down := p.unreachable[key]
		p.mu.Unlock()
		if down {
			return nil, errors.New("platform unreachable")
		}
		if slices.Contains(catalog.decision, key) {
			return map[string]any{samapp.ModelTypeKey: samapp.DecisionModelType, "model": "decision-model"}, nil
		}
		model, ok := catalog.chat[key]
		if !ok {
			return nil, nil
		}
		return map[string]any{"model": model, samapp.ModelConfigIDKey: p.ids[key]}, nil
	}
	p.registry = bindings.New(bindings.WithFetcher(fetch), bindings.WithClientBuilder(func(_ context.Context, raw map[string]any, _ *slog.Logger) (llm.Client, error) {
		model, _ := raw["model"].(string)
		client := newMockLLM()
		for range 4 {
			client.responses = append(client.responses, &llm.ChatResponse{Content: model, Usage: spendTestUsage})
		}
		p.clients[model] = client
		return client, nil
	}))
	t.Cleanup(p.registry.Close)
	if err := p.registry.UpsertModel(t.Context(), "agent-alias", map[string]any{"model": "agent-model"}); err != nil {
		t.Fatalf("bind agent-alias: %v", err)
	}
	f.agent.svc.(*mockServices).bindings = p.registry
	return p
}

func (p *platformModels) reachable(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.unreachable, key)
}

func (p *platformModels) timesAsked(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked[key]
}

func deepResearchSpend() *llm.SpendAttribution {
	return &llm.SpendAttribution{UserSub: "user-1", Surface: string(spend.SurfaceTool), ToolName: "deep_research", TaskID: "task-1"}
}

func TestAToolNamedKeyTheAgentHasNotLoadedIsFetchedAndKeyedToItsBinding(t *testing.T) {
	f := newSpendFixture(t, true)
	platform := serveModels(t, f, modelCatalog{chat: map[string]string{"phase-alias": "phase-provider-model"}})

	if _, err := f.agent.internalLLMCall(t.Context(), internalCallSinks{attribution: deepResearchSpend()}, "phase-alias", "sys", "user", 0.1); err != nil {
		t.Fatalf("internal call: %v", err)
	}

	phase := platform.clients["phase-provider-model"]
	if phase == nil || len(phase.calls) != 1 || phase.calls[0].Model != "" {
		t.Fatalf("phase binding did not serve the call with its own model; clients = %v", platform.clients)
	}
	if served := f.agent.svc.LLM("").(*mockLLM).calls; len(served) != 0 {
		t.Errorf("Services.LLM served %d calls, want none once the key is fetched", len(served))
	}
	events := f.recordedCount(t, 1)
	if len(events) != 1 || events[0].ModelKey != "phase-alias" || events[0].ModelConfigID != platform.ids["phase-alias"] {
		t.Errorf("events = %+v, want one keyed to phase-alias and its configuration %s", events, platform.ids["phase-alias"])
	}
}

func callDeepResearch(t *testing.T, f *spendFixture, model string) {
	t.Helper()
	if _, err := f.agent.internalLLMCall(t.Context(), internalCallSinks{attribution: deepResearchSpend()}, model, "sys", "user", 0.1); err != nil {
		t.Fatalf("internal call on %s: %v", model, err)
	}
}

func TestAToolNamedModelWithNoChatConfigurationIsAskedAboutOnceAndRunsUnpriced(t *testing.T) {
	for name, catalog := range map[string]modelCatalog{
		"no configuration":       {},
		"a decision model's key": {decision: []string{"named-model"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSpendFixture(t, true)
			platform := serveModels(t, f, catalog)

			callDeepResearch(t, f, "named-model")
			callDeepResearch(t, f, "named-model")

			if asked := platform.timesAsked("named-model"); asked != 1 {
				t.Errorf("platform asked about named-model %d times, want once", asked)
			}
			if served := f.agent.svc.LLM("").(*mockLLM).calls; len(served) != 2 || served[0].Model != "named-model" {
				t.Errorf("Services.LLM served %+v, want both calls on named-model", served)
			}
			for _, e := range f.recordedCount(t, 2) {
				if e.ModelKey != "" || e.ModelConfigID != "" {
					t.Errorf("event keyed %s/%s, want no key for a model with no chat configuration", e.ModelKey, e.ModelConfigID)
				}
			}
		})
	}
}

func TestAToolNamedKeyCreatedAfterItWasRememberedAsUnboundIsPriced(t *testing.T) {
	f := newSpendFixture(t, true)
	platform := serveModels(t, f, modelCatalog{})
	callDeepResearch(t, f, "late-alias")

	lateID := idgen.New()
	if err := platform.registry.UpsertModel(t.Context(), "late-alias", map[string]any{"model": "late-provider-model", samapp.ModelConfigIDKey: lateID}); err != nil {
		t.Fatalf("bind late-alias: %v", err)
	}
	callDeepResearch(t, f, "late-alias")

	if asked := platform.timesAsked("late-alias"); asked != 1 {
		t.Errorf("platform asked about late-alias %d times, want only the first call to ask", asked)
	}
	if late := platform.clients["late-provider-model"]; late == nil || len(late.calls) != 1 {
		t.Errorf("late-alias's binding did not serve the second call; clients = %v", platform.clients)
	}
	assertKeyedEvents(t, f.recordedCount(t, 2), "late-alias", lateID)
}

func TestAToolNamedModelThePlatformDidNotAnswerForIsAskedAboutAgainAndPricedOnceItAnswers(t *testing.T) {
	f := newSpendFixture(t, true)
	platform := serveModels(t, f, modelCatalog{chat: map[string]string{"phase-alias": "phase-provider-model"}, unreachable: []string{"phase-alias"}})
	logs := captureAgentLogs(f.agent)

	callDeepResearch(t, f, "phase-alias")
	callDeepResearch(t, f, "phase-alias")
	platform.reachable("phase-alias")
	callDeepResearch(t, f, "phase-alias")

	if asked := platform.timesAsked("phase-alias"); asked != 3 {
		t.Errorf("platform asked about phase-alias %d times, want each call to ask until it answers", asked)
	}
	warnings := logs.records("tool-named model could not be resolved; the call's spend is filed unpriced")
	if len(warnings) != 2 || warnings[0]["level"] != "WARN" || warnings[0]["alias"] != "phase-alias" {
		t.Errorf("warnings = %+v, want a WARN naming phase-alias for each unanswered call:\n%s", warnings, logs)
	}
	assertKeyedEvents(t, f.recordedCount(t, 3), "phase-alias", platform.ids["phase-alias"])
}

func assertKeyedEvents(t *testing.T, events []spend.Event, key, configID string) {
	t.Helper()
	keyed := 0
	for _, e := range events {
		switch e.ModelKey {
		case "":
		case key:
			keyed++
			if e.ModelConfigID != configID {
				t.Errorf("event on %s carries configuration %q, want %q", key, e.ModelConfigID, configID)
			}
		default:
			t.Errorf("event keyed to %q, want %q or none", e.ModelKey, key)
		}
	}
	if len(events) == 0 || keyed != 1 {
		t.Errorf("events = %+v, want exactly one keyed to %s", events, key)
	}
}

func TestAMediaCallFallsBackToTheToolsOwnKeyOnlyWhenTheNameIsNoModelConfiguration(t *testing.T) {
	tests := []struct {
		name              string
		catalog           modelCatalog
		wantErr           bool
		wantNoModelConfig bool
	}{
		{name: "a chat configuration resolves", catalog: modelCatalog{chat: map[string]string{"media-alias": "media-provider-model"}}},
		{name: "no configuration by that name means no model configuration", catalog: modelCatalog{}, wantErr: true, wantNoModelConfig: true},
		{name: "a decision model's key means no model configuration", catalog: modelCatalog{decision: []string{"media-alias"}}, wantErr: true, wantNoModelConfig: true},
		{name: "a platform that did not answer is reported, not treated as no configuration",
			catalog: modelCatalog{chat: map[string]string{"media-alias": "media-provider-model"}, unreachable: []string{"media-alias"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpendFixture(t, true)
			serveModels(t, f, tc.catalog)

			_, _, err := f.agent.toolMedia(nil, internalCallSinks{attribution: deepResearchSpend()}).client(t.Context(), "media-alias")

			if (err != nil) != tc.wantErr || errors.Is(err, tool.ErrNoModelConfiguration) != tc.wantNoModelConfig {
				t.Errorf("toolMedia.client(media-alias) error = %v, want error %t and ErrNoModelConfiguration %t", err, tc.wantErr, tc.wantNoModelConfig)
			}
		})
	}
}
