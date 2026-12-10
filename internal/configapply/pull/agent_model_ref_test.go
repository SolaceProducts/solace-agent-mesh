// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package pull

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/reconcile"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

const pickedModelID = "01a21821-95c4-705d-af12-b69dc467f225"

func agentWithModelPickedInTheUI() wire.AgentResponse {
	return wire.AgentResponse{ID: "agent-1", Name: "picked-in-ui", SystemPrompt: "p", ModelProvider: []string{pickedModelID, "fallback"}}
}

func TestPullAgents_NamesTheModelStoredByID(t *testing.T) {
	fake := &pullAgentSkillConfigsMock{
		agents: []wire.AgentResponse{agentWithModelPickedInTheUI()},
		models: []wire.ModelResponse{{ID: pickedModelID, Alias: "team-b", Provider: new("openai"), ModelName: new("gpt-4o")}},
	}
	res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

	entries, _, err := pullAgents(t.Context(), fake.client(t), Options{}, res)
	if err != nil {
		t.Fatalf("pullAgents: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("pullAgents wrote %d agent files, want 1", len(entries))
	}
	const want = `kind: agent
name: picked-in-ui
spec:
  modelProvider:
    - team-b
    - fallback
  systemPrompt: p
`
	if got := string(entries[0].content); got != want {
		t.Errorf("pullAgents wrote:\n%s\nwant:\n%s", got, want)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("pullAgents warned %v, want no warnings", res.Warnings)
	}
}

func TestPullAgents_KeepsTheStoredModelRefAndWarnsWhenModelsAreNotReadable(t *testing.T) {
	fake := &pullAgentSkillConfigsMock{
		agents:       []wire.AgentResponse{agentWithModelPickedInTheUI()},
		modelsStatus: http.StatusForbidden,
	}
	res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

	entries, _, err := pullAgents(t.Context(), fake.client(t), Options{}, res)
	if err != nil {
		t.Fatalf("pullAgents: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("pullAgents wrote %d agent files, want 1", len(entries))
	}
	if got := string(entries[0].content); !strings.Contains(got, "    - "+pickedModelID+"\n") {
		t.Errorf("pullAgents wrote:\n%s\nwant modelProvider left as the stored ID %s", got, pickedModelID)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "agents keep their model references as stored") {
		t.Errorf("pullAgents warned %v, want one warning that agents keep their model references as stored", res.Warnings)
	}
}

func TestPullAgents_KeepsAndWarnsOfAModelIDThatNamesNoModel(t *testing.T) {
	fake := &pullAgentSkillConfigsMock{
		agents: []wire.AgentResponse{agentWithModelPickedInTheUI()},
		models: []wire.ModelResponse{{ID: "01a21827-3409-7a31-aec3-41c74aa50a7b", Alias: "team-a"}},
	}
	res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

	entries, _, err := pullAgents(t.Context(), fake.client(t), Options{}, res)
	if err != nil {
		t.Fatalf("pullAgents: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("pullAgents wrote %d agent files, want 1", len(entries))
	}
	if got := string(entries[0].content); !strings.Contains(got, "    - "+pickedModelID+"\n") {
		t.Errorf("pullAgents wrote:\n%s\nwant modelProvider left as the stored ID %s", got, pickedModelID)
	}
	const wantWarning = `agent "picked-in-ui" keeps the model ID ` + pickedModelID + `, which names no model on this platform, so it will not apply elsewhere`
	if len(res.Warnings) != 1 || res.Warnings[0] != wantWarning {
		t.Errorf("pullAgents warned %q, want [%q]", res.Warnings, wantWarning)
	}
}

func TestPullAgents_FailsWhenTheModelListFails(t *testing.T) {
	fake := &pullAgentSkillConfigsMock{
		agents:       []wire.AgentResponse{agentWithModelPickedInTheUI()},
		modelsStatus: http.StatusInternalServerError,
	}
	res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

	entries, _, err := pullAgents(t.Context(), fake.client(t), Options{}, res)
	if httpErr, ok := errors.AsType[*reconcile.HTTPError](err); !ok || httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("pullAgents with a failing model list returned %v, want the platform's 500", err)
	}
	if len(entries) != 0 {
		t.Errorf("pullAgents with a failing model list wrote %d agent files, want none", len(entries))
	}
}

func TestPullAgents_WarnsOnceOfAModelThatPullLeavesOutOfTheRepo(t *testing.T) {
	tests := []struct {
		name    string
		model   wire.ModelResponse
		wantWhy string
	}{
		{
			name:    "a model that is not configured",
			model:   wire.ModelResponse{ID: pickedModelID, Alias: "team-b"},
			wantWhy: "it is not configured",
		},
		{
			name:    "a model signed in from the desktop app",
			model:   wire.ModelResponse{ID: pickedModelID, Alias: "team-b", Provider: new("anthropic"), ModelName: new("claude-sonnet"), AuthType: platform.AuthTypeOAuth2Delegated},
			wantWhy: "it is signed in from the desktop app",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &pullAgentSkillConfigsMock{
				agents: []wire.AgentResponse{
					{ID: "agent-1", Name: "picked-in-ui", SystemPrompt: "p", ModelProvider: []string{pickedModelID, "team-b"}},
					{ID: "agent-2", Name: "named-in-repo", SystemPrompt: "p", ModelProvider: []string{"team-b"}},
				},
				models: []wire.ModelResponse{tt.model},
			}
			res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

			if _, _, err := pullAgents(t.Context(), fake.client(t), Options{}, res); err != nil {
				t.Fatalf("pullAgents: %v", err)
			}
			want := []string{`the model "team-b" is left out of the repo because ` + tt.wantWhy +
				`, and these agents use it: picked-in-ui, named-in-repo; set the model up on each installation this repo is applied to`}
			if !slices.Equal(res.Warnings, want) {
				t.Errorf("pullAgents warned %q, want %q", res.Warnings, want)
			}
		})
	}
}
