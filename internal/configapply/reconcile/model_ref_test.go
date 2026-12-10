// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/manifest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/resolve"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/translate"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

const (
	teamAModelID = "01a21821-95c4-705d-af12-b69dc467f225"
	teamBModelID = "01a21827-3409-7a31-aec3-41c74aa50a7b"

	modelNamedLikeTeamBID = "0190f5e7-7a8b-7c9d-8e0f-1a2b3c4d5e6f"
)

func modelRefFixture() []wire.ModelResponse {
	return []wire.ModelResponse{
		{ID: teamAModelID, Alias: "team-a"},
		{ID: teamBModelID, Alias: "team-b"},
		{ID: modelNamedLikeTeamBID, Alias: teamBModelID},
	}
}

func TestModelRefNamer_Name(t *testing.T) {
	tests := []struct {
		name string
		ref  string
		want string
	}{
		{name: "a model ID becomes that model's alias", ref: teamAModelID, want: "team-a"},
		{name: "an upper-case model ID becomes that model's alias", ref: "01A21821-95C4-705D-AF12-B69DC467F225", want: "team-a"},
		{name: "an alias stays as written", ref: "team-a", want: "team-a"},
		{name: "an ID that is also another model's alias stays, since the platform reads aliases first", ref: teamBModelID, want: teamBModelID},
		{name: "an ID of no listed model stays", ref: "0190f5e8-1b2c-7d3e-9f4a-5b6c7d8e9f0a", want: "0190f5e8-1b2c-7d3e-9f4a-5b6c7d8e9f0a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NewModelRefNamer(modelRefFixture()).Name(tt.ref); got != tt.want {
				t.Errorf("Name(%q) = %q, want %q", tt.ref, got, tt.want)
			}
		})
	}
}

func TestPlanAgents_ModelNamedInTheRepoAndStoredByID(t *testing.T) {
	tests := []struct {
		name          string
		repoModel     string
		storedModel   string
		wantUpdates   int
		wantUnchanged int
	}{
		{name: "the repo names the model the platform stores by ID, so nothing changes", repoModel: "team-a", storedModel: teamAModelID, wantUnchanged: 1},
		{name: "a repo pulled with the ID still matches the stored ID, so nothing changes", repoModel: teamAModelID, storedModel: teamAModelID, wantUnchanged: 1},
		{name: "the repo names a different model than the stored ID, so the agent updates", repoModel: "team-b", storedModel: teamAModelID, wantUpdates: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{{
				Name: "picked-in-ui", Description: "d", SourceFile: "agents/picked-in-ui.yaml",
				Spec: map[string]any{"systemPrompt": "p", "modelProvider": []any{tt.repoModel}},
			}}
			actual := []wire.AgentResponse{{
				ID: "agent-1", Name: "picked-in-ui", Description: "d", SystemPrompt: "p",
				ModelProvider: []string{tt.storedModel},
			}}
			hooks := translate.AgentHooks{NameModelRefs: NewModelRefNamer(modelRefFixture()).NameAll}

			plan, err := planAgents(t.Context(), nil, desired, actual, hooks)
			if err != nil {
				t.Fatalf("planAgents(repo model %q, stored model %q): %v", tt.repoModel, tt.storedModel, err)
			}
			if len(plan.Updates) != tt.wantUpdates || len(plan.Unchanged) != tt.wantUnchanged {
				t.Errorf("planAgents(repo model %q, stored model %q) = %d updates, %d unchanged; want %d updates, %d unchanged",
					tt.repoModel, tt.storedModel, len(plan.Updates), len(plan.Unchanged), tt.wantUpdates, tt.wantUnchanged)
			}
		})
	}
}

func TestPlanEvaluators_ModelNamedInTheRepoAndStoredByID(t *testing.T) {
	tests := []struct {
		name          string
		repoModel     string
		storedModel   string
		wantUpdates   int
		wantUnchanged int
	}{
		{name: "the repo names the model the platform stores by ID, so nothing changes", repoModel: "team-a", storedModel: teamAModelID, wantUnchanged: 1},
		{name: "a repo pulled with the ID still matches the stored ID, so nothing changes", repoModel: teamAModelID, storedModel: teamAModelID, wantUnchanged: 1},
		{name: "the repo names a different model than the stored ID, so the evaluator updates", repoModel: "team-b", storedModel: teamAModelID, wantUpdates: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{resolvedEvaluator("strict-judge", map[string]any{
				"type":           "llm_judge",
				"model":          tt.repoModel,
				"promptTemplate": "Score: {{ Response }}",
				"choiceScores":   map[string]any{"yes": 1.0, "no": 0.0},
			})}
			storedModel := tt.storedModel
			description, promptTemplate := "fixture", "Score: {{ Response }}"
			actual := []wire.EvaluatorResponse{{
				ID: "evaluator-1", Name: "strict-judge", Description: &description, EvaluatorType: "llm_judge",
				Model: &storedModel, PromptTemplate: &promptTemplate,
				ChoiceScores: map[string]float64{"yes": 1.0, "no": 0.0},
			}}

			plan, err := planEvaluators(desired, actual, NewModelRefNamer(modelRefFixture()))
			if err != nil {
				t.Fatalf("planEvaluators(repo model %q, stored model %q): %v", tt.repoModel, tt.storedModel, err)
			}
			if len(plan.Updates) != tt.wantUpdates || len(plan.Unchanged) != tt.wantUnchanged {
				t.Errorf("planEvaluators(repo model %q, stored model %q) = %d updates, %d unchanged; want %d updates, %d unchanged",
					tt.repoModel, tt.storedModel, len(plan.Updates), len(plan.Unchanged), tt.wantUpdates, tt.wantUnchanged)
			}
		})
	}
}

func TestPlanAgents_UpdateReportsTheModelRefAsStored(t *testing.T) {
	desired := []resolve.ResolvedResource{{
		Name: "picked-in-ui", Description: "a new description", SourceFile: "agents/picked-in-ui.yaml",
		Spec: map[string]any{"systemPrompt": "p", "modelProvider": []any{teamAModelID}},
	}}
	actual := []wire.AgentResponse{{
		ID: "agent-1", Name: "picked-in-ui", Description: "d", SystemPrompt: "p",
		ModelProvider: []string{teamAModelID},
	}}
	hooks := translate.AgentHooks{NameModelRefs: NewModelRefNamer(modelRefFixture()).NameAll}

	plan, err := planAgents(t.Context(), nil, desired, actual, hooks)
	if err != nil {
		t.Fatalf("planAgents: %v", err)
	}
	if len(plan.Updates) != 1 {
		t.Fatalf("planAgents planned %d updates, want 1", len(plan.Updates))
	}
	if got := plan.Updates[0].Actual.ModelProvider; !slices.Equal(got, []string{teamAModelID}) {
		t.Errorf("the update's stored modelProvider = %v, want the ID the platform stores, %s", got, teamAModelID)
	}
}

func TestPlanAgents_UpdateSendsTheStoredFormOfTheSameModel(t *testing.T) {
	tests := []struct {
		name      string
		repoModel string
		wantSent  string
	}{
		{name: "the repo names the model stored by ID, so the ID is sent", repoModel: "team-a", wantSent: teamAModelID},
		{name: "the repo names another model, so the repo's name is sent", repoModel: "team-b", wantSent: "team-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{{
				Name: "picked-in-ui", Description: "a new description", SourceFile: "agents/picked-in-ui.yaml",
				Spec: map[string]any{"systemPrompt": "p", "modelProvider": []any{tt.repoModel}},
			}}
			actual := []wire.AgentResponse{{
				ID: "agent-1", Name: "picked-in-ui", Description: "d", SystemPrompt: "p",
				ModelProvider: []string{teamAModelID},
			}}
			hooks := translate.AgentHooks{NameModelRefs: NewModelRefNamer(modelRefFixture()).NameAll}

			plan, err := planAgents(t.Context(), nil, desired, actual, hooks)
			if err != nil {
				t.Fatalf("planAgents(repo model %q): %v", tt.repoModel, err)
			}
			if len(plan.Updates) != 1 {
				t.Fatalf("planAgents(repo model %q) planned %d updates, want 1", tt.repoModel, len(plan.Updates))
			}
			if got := plan.Updates[0].Update.ModelProvider; !slices.Equal(got, []string{tt.wantSent}) {
				t.Errorf("planAgents(repo model %q) sends modelProvider %v on the update, want [%s]", tt.repoModel, got, tt.wantSent)
			}
		})
	}
}

func TestPlanEvaluators_UpdateLeavesTheStoredFormOfTheSameModel(t *testing.T) {
	tests := []struct {
		name      string
		repoModel string
		wantPatch wire.Patch[string]
	}{
		{name: "the repo names the model stored by ID, so the model is not sent", repoModel: "team-a"},
		{name: "the repo names another model, so the repo's name is sent", repoModel: "team-b", wantPatch: wire.Patch[string]{Set: true, Value: "team-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{resolvedEvaluator("strict-judge", map[string]any{
				"type":           "llm_judge",
				"model":          tt.repoModel,
				"promptTemplate": "Score again: {{ Response }}",
				"choiceScores":   map[string]any{"yes": 1.0, "no": 0.0},
			})}
			storedModel, description, promptTemplate := teamAModelID, "fixture", "Score: {{ Response }}"
			actual := []wire.EvaluatorResponse{{
				ID: "evaluator-1", Name: "strict-judge", Description: &description, EvaluatorType: "llm_judge",
				Model: &storedModel, PromptTemplate: &promptTemplate,
				ChoiceScores: map[string]float64{"yes": 1.0, "no": 0.0},
			}}

			plan, err := planEvaluators(desired, actual, NewModelRefNamer(modelRefFixture()))
			if err != nil {
				t.Fatalf("planEvaluators(repo model %q): %v", tt.repoModel, err)
			}
			if len(plan.Updates) != 1 {
				t.Fatalf("planEvaluators(repo model %q) planned %d updates, want 1", tt.repoModel, len(plan.Updates))
			}
			if got := plan.Updates[0].Patch.Model; got != tt.wantPatch {
				t.Errorf("planEvaluators(repo model %q) patches model with %+v, want %+v", tt.repoModel, got, tt.wantPatch)
			}
		})
	}
}

func TestPlanAllAgents_WarnsAndPlansWhenModelsAreNotReadable(t *testing.T) {
	fake := &agentPlatform{
		agents:       []wire.AgentResponse{{ID: "agent-1", Name: "picked-in-ui", Description: "d", SystemPrompt: "p", ModelProvider: []string{teamAModelID}}},
		modelsStatus: http.StatusForbidden,
	}
	root := t.TempDir()
	const agentYAML = `kind: agent
name: picked-in-ui
description: d
spec:
  systemPrompt: p
  modelProvider: [team-a]
`
	if err := os.MkdirAll(filepath.Join(root, "agents"), 0o755); err != nil {
		t.Fatalf("create the agents directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "agents", "picked-in-ui.yaml"), []byte(agentYAML), 0o600); err != nil {
		t.Fatalf("write the agent file: %v", err)
	}
	m := &manifest.Manifest{Resources: map[string][]manifest.ResourceEntry{"agents": {{Name: "picked-in-ui"}}}}
	out := &PlanResult{}

	if err := planAllAgents(t.Context(), fake.client(t), m, resolve.New(root, m, resolve.Options{}), out); err != nil {
		t.Fatalf("planAllAgents: %v", err)
	}
	if out.Agents == nil || len(out.Agents.Updates) != 1 {
		t.Errorf("planAllAgents = %+v, want the agent planned as an update, since its stored model ID cannot be named", out.Agents)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "agents that the platform stores with a model ID may plan as changed") {
		t.Errorf("planAllAgents warned %v, want one warning that agents stored with a model ID may plan as changed", out.Warnings)
	}
}

func TestPlanAllAgents_FailsWhenTheModelListFails(t *testing.T) {
	fake := &agentPlatform{modelsStatus: http.StatusInternalServerError}
	root := t.TempDir()
	const agentYAML = `kind: agent
name: picked-in-ui
description: d
spec:
  systemPrompt: p
  modelProvider: [team-a]
`
	if err := os.MkdirAll(filepath.Join(root, "agents"), 0o755); err != nil {
		t.Fatalf("create the agents directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "agents", "picked-in-ui.yaml"), []byte(agentYAML), 0o600); err != nil {
		t.Fatalf("write the agent file: %v", err)
	}
	m := &manifest.Manifest{Resources: map[string][]manifest.ResourceEntry{"agents": {{Name: "picked-in-ui"}}}}

	err := planAllAgents(t.Context(), fake.client(t), m, resolve.New(root, m, resolve.Options{}), &PlanResult{})
	if httpErr, ok := errors.AsType[*HTTPError](err); !ok || httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("planAllAgents with a failing model list returned %v, want the platform's 500", err)
	}
}

const (
	modelIDFromAnotherInstall = "0190f5e8-1b2c-7d3e-9f4a-5b6c7d8e9f0a"
	modelIDAdvice             = "; a model ID belongs to the installation it came from, so name the model by its alias"
	namesNoModelAdvice        = ", which names no model on this platform" + modelIDAdvice
	nameItByAliasAdvice       = modelIDAdvice + " to let the repo apply elsewhere"
)

func TestPlanAllAgents_WarnsOfAModelIDInTheRepo(t *testing.T) {
	tests := []struct {
		name          string
		repoModel     string
		stored        []wire.AgentResponse
		wantUnchanged int
		wantWarning   string
	}{
		{name: "an ID of no model on the platform is warned of", repoModel: modelIDFromAnotherInstall,
			wantWarning: "refers to the model ID " + modelIDFromAnotherInstall + namesNoModelAdvice},
		{name: "an ID of no model is warned of when the platform stores the same ID and the agent is unchanged", repoModel: modelIDFromAnotherInstall,
			stored:        []wire.AgentResponse{{ID: "agent-1", Name: "picked-in-ui", Description: "d", SystemPrompt: "p", ModelProvider: []string{modelIDFromAnotherInstall}}},
			wantUnchanged: 1,
			wantWarning:   "refers to the model ID " + modelIDFromAnotherInstall + namesNoModelAdvice},
		{name: "the ID of a model on the platform is warned of with its alias", repoModel: teamBModelID,
			wantWarning: `refers to the model "team-b" by its ID ` + teamBModelID + nameItByAliasAdvice},
		{name: "a model name is not warned of", repoModel: "not-created-yet"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &agentPlatform{agents: tt.stored, models: []wire.ModelResponse{{ID: teamAModelID, Alias: "team-a"}, {ID: teamBModelID, Alias: "team-b"}}}
			root := t.TempDir()
			agentYAML := "kind: agent\nname: picked-in-ui\ndescription: d\nspec:\n  systemPrompt: p\n  modelProvider: [" + tt.repoModel + "]\n"
			if err := os.MkdirAll(filepath.Join(root, "agents"), 0o755); err != nil {
				t.Fatalf("create the agents directory: %v", err)
			}
			if err := os.WriteFile(filepath.Join(root, "agents", "picked-in-ui.yaml"), []byte(agentYAML), 0o600); err != nil {
				t.Fatalf("write the agent file: %v", err)
			}
			m := &manifest.Manifest{Resources: map[string][]manifest.ResourceEntry{"agents": {{Name: "picked-in-ui"}}}}
			out := &PlanResult{}

			if err := planAllAgents(t.Context(), fake.client(t), m, resolve.New(root, m, resolve.Options{}), out); err != nil {
				t.Fatalf("planAllAgents(repo model %q): %v", tt.repoModel, err)
			}
			if got := len(out.Agents.Unchanged); got != tt.wantUnchanged {
				t.Errorf("planAllAgents(repo model %q) planned %d agents as unchanged, want %d", tt.repoModel, got, tt.wantUnchanged)
			}
			var want []string
			if tt.wantWarning != "" {
				want = []string{`agent "picked-in-ui" (` + filepath.Join(root, "agents", "picked-in-ui.yaml") + `) ` + tt.wantWarning}
			}
			if !slices.Equal(out.Warnings, want) {
				t.Errorf("planAllAgents(repo model %q) warned %q, want %q", tt.repoModel, out.Warnings, want)
			}
		})
	}
}

func TestPlanAllEval_ModelListThatCannotBeRead(t *testing.T) {
	tests := []struct {
		name          string
		modelsStatus  int
		wantUpdates   int
		wantWarning   string
		wantErrStatus int
	}{
		{
			name:         "a 403 warns and plans the stored model ID as a change",
			modelsStatus: http.StatusForbidden,
			wantUpdates:  1,
			wantWarning:  "evaluators that the platform stores with a model ID may plan as changed against a repo that names the model: models cannot be listed (",
		},
		{
			name:          "any other failure fails the plan",
			modelsStatus:  http.StatusInternalServerError,
			wantErrStatus: http.StatusInternalServerError,
		},
	}
	const evaluatorYAML = `kind: evaluator
name: strict-judge
description: d
spec:
  type: llm_judge
  model: team-a
  promptTemplate: "Score: {{ Response }}"
  choiceScores:
    "yes": 1
    "no": 0
`
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET "+platform.APIV2Prefix+evalEvaluatorsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				writeV2Page(w, []wire.EvaluatorResponse{{ID: "evaluator-1", Name: "strict-judge", EvaluatorType: "llm_judge", Model: new(teamAModelID)}})
			})
			mux.HandleFunc("GET "+platform.APIV2Prefix+modelsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, tt.modelsStatus, "models cannot be listed", nil)
			})
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "evaluators"), 0o755); err != nil {
				t.Fatalf("create the evaluators directory: %v", err)
			}
			if err := os.WriteFile(filepath.Join(root, "evaluators", "strict-judge.yaml"), []byte(evaluatorYAML), 0o600); err != nil {
				t.Fatalf("write the evaluator file: %v", err)
			}
			m := &manifest.Manifest{Resources: map[string][]manifest.ResourceEntry{"evaluators": {{Name: "strict-judge"}}}}
			out := &PlanResult{}

			err := planAllEval(t.Context(), newV2PlatformClient(t, mux), m, resolve.New(root, m, resolve.Options{}), out)
			if tt.wantErrStatus != 0 {
				if httpErr, ok := errors.AsType[*HTTPError](err); !ok || httpErr.StatusCode != tt.wantErrStatus {
					t.Errorf("planAllEval with a model list that answers %d returned %v, want the platform's %d", tt.modelsStatus, err, tt.wantErrStatus)
				}
				return
			}
			if err != nil {
				t.Fatalf("planAllEval with a model list that answers %d: %v", tt.modelsStatus, err)
			}
			if out.Evaluators == nil || len(out.Evaluators.Updates) != tt.wantUpdates {
				t.Errorf("planAllEval with a model list that answers %d = %+v, want %d update, since the stored model ID cannot be named", tt.modelsStatus, out.Evaluators, tt.wantUpdates)
			}
			if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], tt.wantWarning) {
				t.Errorf("planAllEval with a model list that answers %d warned %q, want one warning that starts %q", tt.modelsStatus, out.Warnings, tt.wantWarning)
			}
		})
	}
}

func TestRepoModelIDWarnings(t *testing.T) {
	upperTeamAModelID := strings.ToUpper(teamAModelID)
	tests := []struct {
		name string
		kind string
		spec map[string]any
		want []string
	}{
		{
			name: "an agent that holds the ID of a model beside a name",
			kind: "agent",
			spec: map[string]any{"modelProvider": []any{teamAModelID, "team-b"}},
			want: []string{`agent "r" (agents/r.yaml) refers to the model "team-a" by its ID ` + teamAModelID + nameItByAliasAdvice},
		},
		{
			name: "an agent that names a model whose alias is shaped like an ID",
			kind: "agent",
			spec: map[string]any{"modelProvider": []any{teamBModelID}},
		},
		{
			name: "an agent that holds an ID of no model",
			kind: "agent",
			spec: map[string]any{"modelProvider": []any{modelIDFromAnotherInstall}},
			want: []string{`agent "r" (agents/r.yaml) refers to the model ID ` + modelIDFromAnotherInstall + namesNoModelAdvice},
		},
		{
			name: "an evaluator that holds an ID of no model",
			kind: "evaluator",
			spec: map[string]any{"model": modelIDFromAnotherInstall},
			want: []string{`evaluator "r" (evaluators/r.yaml) refers to the model ID ` + modelIDFromAnotherInstall + namesNoModelAdvice},
		},
		{
			name: "an evaluator whose model is not created yet",
			kind: "evaluator",
			spec: map[string]any{"model": "not-created-yet"},
		},
		{
			name: "an evaluator that holds the ID of a model in upper case",
			kind: "evaluator",
			spec: map[string]any{"model": upperTeamAModelID},
			want: []string{`evaluator "r" (evaluators/r.yaml) refers to the model "team-a" by its ID ` + upperTeamAModelID + nameItByAliasAdvice},
		},
		{
			name: "an evaluator that names its model",
			kind: "evaluator",
			spec: map[string]any{"model": "team-a"},
		},
		{
			name: "an experiment that holds the ID of a model beside an entry with no modelConfigId",
			kind: "experiment",
			spec: map[string]any{"models": []any{
				map[string]any{"modelConfigId": teamAModelID},
				map[string]any{"model": "general", "alias": "general"},
				map[string]any{"modelConfigId": "team-b"},
			}},
			want: []string{`experiment "r" (experiments/r.yaml) refers to the model "team-a" by its ID ` + teamAModelID + nameItByAliasAdvice},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{{Kind: tt.kind, Name: "r", SourceFile: tt.kind + "s/r.yaml", Spec: tt.spec}}

			got := repoModelIDWarnings(tt.kind, desired, NewModelRefNamer(modelRefFixture()).IDRef)
			if !slices.Equal(got, tt.want) {
				t.Errorf("repoModelIDWarnings(%s, %v) = %q, want %q", tt.kind, tt.spec, got, tt.want)
			}
		})
	}
}
