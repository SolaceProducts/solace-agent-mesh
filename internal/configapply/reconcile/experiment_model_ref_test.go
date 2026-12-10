// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/resolve"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

func TestExperimentModelIDLookup(t *testing.T) {
	platformModels := modelRefFixture()
	tests := []struct {
		name     string
		ref      string
		listErr  error
		declared map[string]struct{}
		want     string
		wantErr  string
	}{
		{name: "the name of a model on the platform becomes its ID", ref: "team-b", want: teamBModelID},
		{name: "a model ID is kept when models cannot be listed", ref: teamAModelID, listErr: errors.New("models are not readable"), want: teamAModelID},
		{name: "an upper-case model ID becomes the ID as the platform stores it", ref: strings.ToUpper(teamAModelID), want: teamAModelID},
		{name: "an ID of no model is kept", ref: modelIDFromAnotherInstall, want: modelIDFromAnotherInstall},
		{name: "an ID that is also another model's name reads as the name, since the platform reads names first", ref: teamBModelID, want: modelNamedLikeTeamBID},
		{name: "a name shaped like an ID of a model the same apply creates is kept", ref: modelIDFromAnotherInstall, declared: map[string]struct{}{modelIDFromAnotherInstall: {}}, want: modelIDFromAnotherInstall},
		{name: "the name of a model the same apply creates is kept", ref: "new-model", declared: map[string]struct{}{"new-model": {}}, want: "new-model"},
		{name: "a name of no model is refused", ref: "ghost", wantErr: `model "ghost" not found on platform and not declared in the desired manifest`},
		{name: "a name is refused when models cannot be listed", ref: "team-b", listErr: errors.New("models are not readable"), wantErr: `list models to resolve model "team-b": models are not readable`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lookup := experimentModelIDLookup(func() ([]wire.ModelResponse, error) {
				if tc.listErr != nil {
					return nil, tc.listErr
				}
				return platformModels, nil
			}, tc.declared)
			got, err := lookup(tc.ref)
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if got != tc.want || gotErr != tc.wantErr {
				t.Errorf("lookup(%q) = (%q, %q), want (%q, %q)", tc.ref, got, gotErr, tc.want, tc.wantErr)
			}
		})
	}
}

func TestPlanExperiments_ModelNamedInTheRepoAndStoredByID(t *testing.T) {
	hooks := experimentTestHooks()
	hooks.LookupModelID = experimentModelIDLookup(func() ([]wire.ModelResponse, error) {
		return []wire.ModelResponse{{ID: teamAModelID, Alias: "team-a"}, {ID: teamBModelID, Alias: "team-b"}}, nil
	}, nil)
	tests := []struct {
		name      string
		repoRef   string
		wantPatch string
	}{
		{name: "the repo names the stored model", repoRef: "team-b"},
		{name: "the repo holds the stored model's ID", repoRef: teamBModelID},
		{name: "the repo leaves the model's ID empty", repoRef: "", wantPatch: `{"models":[{"modelConfigId":"","model":"","alias":""}]}`},
		{name: "the repo names another model", repoRef: "team-a", wantPatch: `{"models":[{"modelConfigId":"` + teamAModelID + `","model":"","alias":""}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{resolvedExperiment("nightly", experimentFixture(func(m map[string]any) {
				m["models"] = []any{map[string]any{"modelConfigId": tc.repoRef}}
			}))}
			actual := []wire.ExperimentResponse{experimentResponseFixture(func(r *wire.ExperimentResponse) {
				r.Models = []apiv2.ExperimentModel{{ModelConfigID: new(teamBModelID)}}
			})}
			plan, err := planExperiments(desired, actual, hooks)
			if err != nil {
				t.Fatalf("planExperiments: %v", err)
			}
			gotPatch := ""
			if len(plan.Updates) == 1 {
				body, err := json.Marshal(plan.Updates[0].Patch)
				if err != nil {
					t.Fatalf("encode the patch: %v", err)
				}
				gotPatch = string(body)
			}
			if gotPatch != tc.wantPatch || len(plan.Updates)+len(plan.Unchanged) != 1 || len(plan.Creates) != 0 {
				t.Errorf("plan = %+v with patch %q, want patch %q on the one experiment", plan, gotPatch, tc.wantPatch)
			}
		})
	}
}

func TestPlanExperiments_ModelDisplayFieldsFollowTheNamedModel(t *testing.T) {
	modelRefs := newExperimentModelRefs(func() ([]wire.ModelResponse, error) {
		return []wire.ModelResponse{
			{ID: teamAModelID, Alias: "team-a", ModelName: new("claude-sonnet")},
			{ID: teamBModelID, Alias: "team-b", ModelName: new("gpt-4o")},
		}, nil
	}, nil)
	hooks := experimentTestHooks()
	hooks.LookupModelID, hooks.DescribeModel = modelRefs.lookupID, modelRefs.describe
	tests := []struct {
		name      string
		repoModel map[string]any
		stored    apiv2.ExperimentModel
		wantPatch string
	}{
		{
			name:      "the fields the UI stored beside the ID are not a change",
			repoModel: map[string]any{"modelConfigId": "team-b"},
			stored:    apiv2.ExperimentModel{ModelConfigID: new(teamBModelID), Model: "gpt-4o", Alias: "team-b"},
		},
		{
			name:      "fields stored before the model was edited are not a change",
			repoModel: map[string]any{"modelConfigId": "team-b"},
			stored:    apiv2.ExperimentModel{ModelConfigID: new(teamBModelID), Model: "gpt-4", Alias: "team-b-before-rename"},
		},
		{
			name:      "fields the repo copied from another installation are not a change",
			repoModel: map[string]any{"modelConfigId": "team-b", "model": "o3", "alias": "team-b"},
			stored:    apiv2.ExperimentModel{ModelConfigID: new(teamBModelID), Model: "gpt-4o", Alias: "team-b"},
		},
		{
			name:      "another model is sent with that model's own fields",
			repoModel: map[string]any{"modelConfigId": "team-a", "model": "o3", "alias": "copied"},
			stored:    apiv2.ExperimentModel{ModelConfigID: new(teamBModelID), Model: "gpt-4o", Alias: "team-b"},
			wantPatch: `{"models":[{"modelConfigId":"` + teamAModelID + `","model":"claude-sonnet","alias":"team-a"}]}`,
		},
		{
			name:      "an ID of no model keeps the fields the repo wrote",
			repoModel: map[string]any{"modelConfigId": modelIDFromAnotherInstall, "model": "o3", "alias": "elsewhere"},
			stored:    apiv2.ExperimentModel{ModelConfigID: new(teamBModelID), Model: "gpt-4o", Alias: "team-b"},
			wantPatch: `{"models":[{"modelConfigId":"` + modelIDFromAnotherInstall + `","model":"o3","alias":"elsewhere"}]}`,
		},
		{
			name:      "a model named without an ID still compares its fields",
			repoModel: map[string]any{"model": "general", "alias": "general"},
			stored:    apiv2.ExperimentModel{Model: "planning", Alias: "planning"},
			wantPatch: `{"models":[{"modelConfigId":null,"model":"general","alias":"general"}]}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			desired := []resolve.ResolvedResource{resolvedExperiment("nightly", experimentFixture(func(m map[string]any) {
				m["models"] = []any{tc.repoModel}
			}))}
			actual := []wire.ExperimentResponse{experimentResponseFixture(func(r *wire.ExperimentResponse) {
				r.Models = []apiv2.ExperimentModel{tc.stored}
			})}
			plan, err := planExperiments(desired, actual, hooks)
			if err != nil {
				t.Fatalf("planExperiments(repo model %v): %v", tc.repoModel, err)
			}
			gotPatch := ""
			if len(plan.Updates) == 1 {
				body, err := json.Marshal(plan.Updates[0].Patch)
				if err != nil {
					t.Fatalf("encode the patch of repo model %v: %v", tc.repoModel, err)
				}
				gotPatch = string(body)
			}
			if gotPatch != tc.wantPatch || len(plan.Updates)+len(plan.Unchanged) != 1 {
				t.Errorf("planExperiments(repo model %v, stored %+v) = %d updates, %d unchanged with patch %q; want patch %q on the one experiment",
					tc.repoModel, tc.stored, len(plan.Updates), len(plan.Unchanged), gotPatch, tc.wantPatch)
			}
		})
	}
}

func TestResolvePlaceholderExperimentRefs_FillsTheDisplayFieldsOfAModelTheApplyCreated(t *testing.T) {
	c := experimentRefServer(t, []wire.ModelResponse{{ID: teamAModelID, Alias: "new-model", ModelName: new("claude-sonnet")}}, 0)
	request := wire.CreateExperimentRequest{
		DatasetID:    "new-dataset",
		EvaluatorIDs: []string{"new-judge"},
		Models:       []apiv2.ExperimentModel{{ModelConfigID: new("new-model"), Model: "o3", Alias: "copied"}},
	}
	plan := &experimentKindPlan{
		modelsThisApplyCreates: map[string]struct{}{"new-model": {}},
		Creates:                []experimentOp{{Name: "nightly", Create: request}},
	}

	if err := resolvePlaceholderExperimentRefs(t.Context(), c, plan); err != nil {
		t.Fatalf("resolvePlaceholderExperimentRefs: %v", err)
	}
	body, err := json.Marshal(plan.Creates[0].Create.Models)
	if err != nil {
		t.Fatalf("encode the models of the create: %v", err)
	}
	const want = `[{"modelConfigId":"` + teamAModelID + `","model":"claude-sonnet","alias":"new-model"}]`
	if string(body) != want {
		t.Errorf("the create sends models %s, want %s", body, want)
	}
}

func TestPlanExperiments_RefusesAModelNameThatNamesNoModel(t *testing.T) {
	hooks := experimentTestHooks()
	hooks.LookupModelID = experimentModelIDLookup(func() ([]wire.ModelResponse, error) { return nil, nil }, nil)
	desired := []resolve.ResolvedResource{resolvedExperiment("nightly", experimentFixture(func(m map[string]any) {
		m["models"] = []any{map[string]any{"modelConfigId": "ghost"}}
	}))}
	_, err := planExperiments(desired, nil, hooks)
	const want = `experiment "nightly" (experiments/nightly.yaml): model "ghost" not found on platform and not declared in the desired manifest`
	if err == nil || err.Error() != want {
		t.Errorf("planExperiments error = %v, want %s", err, want)
	}
}

func TestExperimentModelRefs_WarnsOfAModelIDInTheRepo(t *testing.T) {
	const pendingNameShapedLikeAnID = "0190f5e9-3c4d-7e5f-8a6b-7c8d9e0f1a2b"
	tests := []struct {
		name        string
		repoRef     string
		wantWarning string
	}{
		{name: "an ID of no model on the platform is warned of", repoRef: modelIDFromAnotherInstall,
			wantWarning: "refers to the model ID " + modelIDFromAnotherInstall + namesNoModelAdvice},
		{name: "the ID of a model on the platform is warned of with its alias", repoRef: teamAModelID,
			wantWarning: `refers to the model "team-a" by its ID ` + teamAModelID + nameItByAliasAdvice},
		{name: "the name of a model the same apply creates is not warned of", repoRef: "new-model"},
		{name: "a name shaped like an ID of a model the same apply creates is not warned of", repoRef: pendingNameShapedLikeAnID},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			modelRefs := newExperimentModelRefs(
				func() ([]wire.ModelResponse, error) { return modelRefFixture(), nil },
				map[string]struct{}{"new-model": {}, pendingNameShapedLikeAnID: {}},
			)
			desired := []resolve.ResolvedResource{resolvedExperiment("nightly", experimentFixture(func(m map[string]any) {
				m["models"] = []any{map[string]any{"modelConfigId": tc.repoRef}}
			}))}

			var want []string
			if tc.wantWarning != "" {
				want = []string{`experiment "nightly" (experiments/nightly.yaml) ` + tc.wantWarning}
			}
			if got := repoModelIDWarnings("experiment", desired, modelRefs.idRef); !slices.Equal(got, want) {
				t.Errorf("repoModelIDWarnings(experiment, model %q) = %q, want %q", tc.repoRef, got, want)
			}
		})
	}
}

func experimentRefServer(t *testing.T, models []wire.ModelResponse, modelsStatus int) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+platform.APIV2Prefix+evalDatasetsResource.path, func(w http.ResponseWriter, _ *http.Request) {
		writeV2Page(w, []wire.DatasetResponse{{ID: "11111111-1111-1111-1111-111111111111", Name: "new-dataset"}})
	})
	mux.HandleFunc("GET "+platform.APIV2Prefix+evalEvaluatorsResource.path, func(w http.ResponseWriter, _ *http.Request) {
		writeV2Page(w, []wire.EvaluatorResponse{{ID: "22222222-2222-2222-2222-222222222222", Name: "new-judge", EvaluatorType: "llm_judge"}})
	})
	mux.HandleFunc("GET "+platform.APIV2Prefix+"/models", func(w http.ResponseWriter, _ *http.Request) {
		if modelsStatus != 0 {
			writeV2Error(w, modelsStatus, "boom", nil)
			return
		}
		writeV2Page(w, models)
	})
	return newClientForTest(t, newV2Platform(t, mux).URL)
}

func TestResolvePlaceholderExperimentRefs_Models(t *testing.T) {
	tests := []struct {
		name         string
		repoRef      string
		modelsStatus int
		want         string
		wantErr      string
	}{
		{name: "the name of a model created earlier in the apply becomes its ID", repoRef: "new-model", want: teamAModelID},
		{name: "a name shaped like an ID of a model created earlier in the apply becomes its ID", repoRef: modelIDFromAnotherInstall, want: modelNamedLikeTeamBID},
		{name: "a name the apply does not create is sent as it is", repoRef: "not-pending", want: "not-pending"},
		{name: "a model ID is sent as it is without listing models", repoRef: teamBModelID, modelsStatus: http.StatusInternalServerError, want: teamBModelID},
		{name: "a name of no model after the model phase is refused", repoRef: "ghost", wantErr: `experiment "nightly" references model "ghost", which this apply was to create, but the model is not present on the platform after the model apply phase; see the failure reported for that model`},
		{name: "a name is refused when models cannot be listed", repoRef: "new-model", modelsStatus: http.StatusInternalServerError, wantErr: "list models for experiment placeholder resolution"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := experimentRefServer(t, []wire.ModelResponse{
				{ID: teamAModelID, Alias: "new-model"}, {ID: modelNamedLikeTeamBID, Alias: modelIDFromAnotherInstall}, {ID: teamBModelID, Alias: "not-pending"},
			}, tc.modelsStatus)
			request := func() wire.CreateExperimentRequest {
				return wire.CreateExperimentRequest{
					DatasetID:    "new-dataset",
					EvaluatorIDs: []string{"new-judge"},
					Models:       []apiv2.ExperimentModel{{ModelConfigID: new(tc.repoRef)}},
				}
			}
			plan := &experimentKindPlan{
				modelsThisApplyCreates: map[string]struct{}{"new-model": {}, "ghost": {}, modelIDFromAnotherInstall: {}},
				Creates:                []experimentOp{{Name: "nightly", Create: request()}},
				Updates: []experimentOp{{Name: "nightly", ID: "exp-1", Create: request(), Patch: wire.UpdateExperimentRequest{
					Models: wire.Patch[[]apiv2.ExperimentModel]{Set: true, Value: request().Models},
				}}},
			}
			err := resolvePlaceholderExperimentRefs(t.Context(), c, plan)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("resolvePlaceholderExperimentRefs error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolvePlaceholderExperimentRefs: %v", err)
			}
			got := []string{
				ptrString(plan.Creates[0].Create.Models[0].ModelConfigID),
				ptrString(plan.Updates[0].Patch.Models.Value[0].ModelConfigID),
			}
			if got[0] != tc.want || got[1] != tc.want {
				t.Errorf("modelConfigId sent on create and on update = %v, want %s on both", got, tc.want)
			}
		})
	}
}

func TestApplyConfigSync_ExperimentNamesAModelWithNoDatasetOrEvaluatorDeclared(t *testing.T) {
	const datasetID, evaluatorID = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	tests := []struct {
		name               string
		models             *kindPlan
		repoRef            string
		wantModelConfigID  string
		wantDatasetsListed bool
	}{
		{
			name:               "a model the apply creates is sent as its ID",
			models:             &kindPlan{Kind: "model", Creates: []modelOp{{Name: "new-model", Create: wire.CreateModelRequest{Alias: "new-model", Provider: "openai", ModelName: "gpt-4o"}}}},
			repoRef:            "new-model",
			wantModelConfigID:  teamAModelID,
			wantDatasetsListed: true,
		},
		{
			name:              "an apply that creates no model sends the planned ID without listing datasets",
			models:            &kindPlan{Kind: "model", Unchanged: []modelOp{{Name: "team-b", ID: teamBModelID}}},
			repoRef:           teamBModelID,
			wantModelConfigID: teamBModelID,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var created []wire.ModelResponse
			var sent wire.CreateExperimentRequest
			datasetsListed := false
			mux := http.NewServeMux()
			mux.HandleFunc("POST "+platform.APIV2Prefix+modelsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				created = append(created, wire.ModelResponse{ID: teamAModelID, Alias: "new-model", ModelName: new("gpt-4o")})
				writeV2Single(w, http.StatusCreated, created[0])
			})
			mux.HandleFunc("GET "+platform.APIV2Prefix+modelsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				writeV2Page(w, created)
			})
			mux.HandleFunc("GET "+platform.APIV2Prefix+evalDatasetsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				datasetsListed = true
				writeV2Page(w, []wire.DatasetResponse{{ID: datasetID, Name: "stored-dataset"}})
			})
			mux.HandleFunc("GET "+platform.APIV2Prefix+evalEvaluatorsResource.path, func(w http.ResponseWriter, _ *http.Request) {
				writeV2Page(w, []wire.EvaluatorResponse{{ID: evaluatorID, Name: "stored-judge", EvaluatorType: "llm_judge"}})
			})
			mux.HandleFunc("POST "+platform.APIV2Prefix+evalExperimentsResource.path, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
					t.Errorf("decode the experiment create: %v", err)
				}
				writeV2Single(w, http.StatusCreated, wire.ExperimentResponse{ID: "exp-1", Name: "nightly"})
			})
			plan := &PlanResult{
				Models: tt.models,
				Experiments: &experimentKindPlan{
					Kind:                   "experiment",
					modelsThisApplyCreates: modelCreateNameSet(tt.models),
					Creates: []experimentOp{{Name: "nightly", Create: wire.CreateExperimentRequest{
						Name: "nightly", DatasetID: datasetID, EvaluatorIDs: []string{evaluatorID},
						Models: []apiv2.ExperimentModel{{ModelConfigID: new(tt.repoRef)}},
					}}},
				},
			}
			out := &ApplyResult{Plan: plan}

			if err := applyConfigSync(t.Context(), newClientForTest(t, newV2Platform(t, mux).URL), plan, ApplyOptions{}, out, &pendingModelDeletes{}); err != nil {
				t.Fatalf("applyConfigSync: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if out.Experiments == nil || len(out.Experiments.Created) != 1 {
				t.Fatalf("applyConfigSync experiment outcome = %+v, want one create", out.Experiments)
			}
			if len(sent.Models) != 1 || ptrString(sent.Models[0].ModelConfigID) != tt.wantModelConfigID {
				t.Errorf("applyConfigSync sent experiment models %+v, want one with modelConfigId %s", sent.Models, tt.wantModelConfigID)
			}
			if datasetsListed != tt.wantDatasetsListed {
				t.Errorf("applyConfigSync listed datasets = %t, want %t", datasetsListed, tt.wantDatasetsListed)
			}
		})
	}
}
