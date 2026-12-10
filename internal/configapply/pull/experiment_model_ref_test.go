// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package pull

import (
	"net/http"
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

func TestPullExperiments_NamesTheModelStoredByID(t *testing.T) {
	const keepsUnknownIDWarning = `experiment "nightly" keeps the model ID 01a21827-3409-7a31-aec3-41c74aa50a7b, which names no model on this platform, so it will not apply elsewhere`
	tests := []struct {
		name         string
		stored       apiv2.ExperimentModel
		leftOut      bool
		modelsStatus int
		wantModel    string
		wantWarnings []string
	}{
		{
			name:      "an ID of a model on the platform is written as the model's name",
			stored:    apiv2.ExperimentModel{ModelConfigID: new(pickedModelID)},
			wantModel: "    - modelConfigId: team-b\n",
		},
		{
			name:      "an ID of a model that pull leaves out of the repo is written as the model's name, with a warning",
			stored:    apiv2.ExperimentModel{ModelConfigID: new(pickedModelID)},
			leftOut:   true,
			wantModel: "    - modelConfigId: team-b\n",
			wantWarnings: []string{`the model "team-b" is left out of the repo because it is not configured, and these experiments use it: nightly; ` +
				`set the model up on each installation this repo is applied to`},
		},
		{
			name:      "the fields the UI stored beside the ID are left out, since the name carries them",
			stored:    apiv2.ExperimentModel{ModelConfigID: new(pickedModelID), Model: "gpt-4o", Alias: "team-b"},
			wantModel: "    - modelConfigId: team-b\n",
		},
		{
			name:         "an ID of no model keeps the fields stored beside it",
			stored:       apiv2.ExperimentModel{ModelConfigID: new("01a21827-3409-7a31-aec3-41c74aa50a7b"), Model: "gpt-4o", Alias: "deleted"},
			wantModel:    "    - alias: deleted\n      model: gpt-4o\n      modelConfigId: 01a21827-3409-7a31-aec3-41c74aa50a7b\n",
			wantWarnings: []string{keepsUnknownIDWarning},
		},
		{
			name:         "an ID of no model is kept with a warning",
			stored:       apiv2.ExperimentModel{ModelConfigID: new("01a21827-3409-7a31-aec3-41c74aa50a7b")},
			wantModel:    "    - modelConfigId: 01a21827-3409-7a31-aec3-41c74aa50a7b\n",
			wantWarnings: []string{keepsUnknownIDWarning},
		},
		{
			name:         "a model stored without an ID is written without listing models",
			stored:       apiv2.ExperimentModel{Model: "general", Alias: "general"},
			modelsStatus: http.StatusInternalServerError,
			wantModel:    "    - alias: general\n      model: general\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("GET "+platform.APIV2Prefix+"/evaluations/experiments", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Page(w, []wire.ExperimentResponse{{ID: "x1", Name: "nightly", TargetAgent: "Orchestrator", Models: []apiv2.ExperimentModel{tc.stored}}})
			})
			mux.HandleFunc("GET "+platform.APIV2Prefix+"/models", func(w http.ResponseWriter, _ *http.Request) {
				if tc.modelsStatus != 0 {
					writeV2Error(w, tc.modelsStatus, "boom")
					return
				}
				model := wire.ModelResponse{ID: pickedModelID, Alias: "team-b", Provider: new("openai"), ModelName: new("gpt-4o")}
				if tc.leftOut {
					model.Provider, model.ModelName = nil, nil
				}
				writeV2Page(w, []wire.ModelResponse{model})
			})
			mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Page(w, []struct{}{})
			})
			res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

			entries, _, err := pullExperiments(t.Context(), newV2PlatformClient(t, mux), Options{}, res)
			if err != nil {
				t.Fatalf("pullExperiments: %v", err)
			}
			if len(entries) != 1 {
				t.Fatalf("pullExperiments wrote %d experiment files, want 1", len(entries))
			}
			want := "kind: experiment\nname: nightly\nspec:\n  models:\n" + tc.wantModel + "  targetAgent: Orchestrator\n"
			if got := string(entries[0].content); got != want {
				t.Errorf("pullExperiments wrote:\n%s\nwant:\n%s", got, want)
			}
			if !slices.Equal(res.Warnings, tc.wantWarnings) {
				t.Errorf("pullExperiments warned %q, want %q", res.Warnings, tc.wantWarnings)
			}
		})
	}
}
