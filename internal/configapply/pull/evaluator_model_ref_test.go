// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package pull

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/reconcile"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
)

type evaluatorModelRefsMock struct {
	evaluators   []wire.EvaluatorResponse
	models       []wire.ModelResponse
	modelsStatus int
}

func (p *evaluatorModelRefsMock) client(t *testing.T) *reconcile.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+platform.APIV2Prefix+"/evaluations/evaluators", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Page(w, p.evaluators)
	})
	mux.HandleFunc("GET "+platform.APIV2Prefix+"/models", func(w http.ResponseWriter, _ *http.Request) {
		if p.modelsStatus != 0 {
			writeV2Error(w, p.modelsStatus, "models cannot be listed")
			return
		}
		writeV2Page(w, p.models)
	})
	return newV2PlatformClient(t, mux)
}

func judgeWithModelPickedInTheUI(name string) wire.EvaluatorResponse {
	return wire.EvaluatorResponse{ID: "evaluator-1", Name: name, EvaluatorType: "llm_judge", Model: new(pickedModelID)}
}

func TestPullEvaluators_KeepsAModelIDItCannotName(t *testing.T) {
	tests := []struct {
		name        string
		platform    evaluatorModelRefsMock
		wantWarning string
	}{
		{
			name:        "models are not readable",
			platform:    evaluatorModelRefsMock{modelsStatus: http.StatusForbidden},
			wantWarning: "evaluators keep their model references as stored, which may be platform IDs: models cannot be listed (",
		},
		{
			name:        "the ID names no model",
			platform:    evaluatorModelRefsMock{models: []wire.ModelResponse{{ID: "01a21827-3409-7a31-aec3-41c74aa50a7b", Alias: "team-a"}}},
			wantWarning: `evaluator "strict-judge" keeps the model ID ` + pickedModelID + `, which names no model on this platform, so it will not apply elsewhere`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.platform.evaluators = []wire.EvaluatorResponse{judgeWithModelPickedInTheUI("strict-judge")}
			res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

			entries, _, err := pullEvaluators(t.Context(), tt.platform.client(t), Options{}, res)
			if err != nil {
				t.Fatalf("pullEvaluators: %v", err)
			}
			if len(entries) != 1 {
				t.Fatalf("pullEvaluators wrote %d evaluator files, want 1", len(entries))
			}
			if got := string(entries[0].content); !strings.Contains(got, "  model: "+pickedModelID+"\n") {
				t.Errorf("pullEvaluators wrote:\n%s\nwant model left as the stored ID %s", got, pickedModelID)
			}
			if len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], tt.wantWarning) {
				t.Errorf("pullEvaluators warned %q, want one warning that starts %q", res.Warnings, tt.wantWarning)
			}
		})
	}
}

func TestPullEvaluators_FailsWhenTheModelListFails(t *testing.T) {
	fake := &evaluatorModelRefsMock{
		evaluators:   []wire.EvaluatorResponse{judgeWithModelPickedInTheUI("strict-judge")},
		modelsStatus: http.StatusInternalServerError,
	}
	res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

	entries, _, err := pullEvaluators(t.Context(), fake.client(t), Options{}, res)
	if httpErr, ok := errors.AsType[*reconcile.HTTPError](err); !ok || httpErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("pullEvaluators with a failing model list returned %v, want the platform's 500", err)
	}
	if len(entries) != 0 {
		t.Errorf("pullEvaluators with a failing model list wrote %d evaluator files, want none", len(entries))
	}
}

func TestPull_DoesNotWarnOfTheModelOfAResourceItDrops(t *testing.T) {
	const unsafeName = ".."
	leftOut := []wire.ModelResponse{{ID: pickedModelID, Alias: "team-b"}}
	tests := []struct {
		name   string
		kind   string
		models []wire.ModelResponse
	}{
		{name: "an agent whose model ID names no model", kind: "agent"},
		{name: "an agent on a model that pull leaves out", kind: "agent", models: leftOut},
		{name: "an evaluator whose model ID names no model", kind: "evaluator"},
		{name: "an evaluator on a model that pull leaves out", kind: "evaluator", models: leftOut},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := &Result{Counts: map[string]int{}, Skipped: map[string]int{}}

			var entries []fileEntry
			var err error
			if tt.kind == "agent" {
				fake := &pullAgentSkillConfigsMock{agents: []wire.AgentResponse{{ID: "agent-1", Name: unsafeName, SystemPrompt: "p", ModelProvider: []string{pickedModelID}}}, models: tt.models}
				entries, _, err = pullAgents(t.Context(), fake.client(t), Options{}, res)
			} else {
				fake := &evaluatorModelRefsMock{evaluators: []wire.EvaluatorResponse{judgeWithModelPickedInTheUI(unsafeName)}, models: tt.models}
				entries, _, err = pullEvaluators(t.Context(), fake.client(t), Options{}, res)
			}
			if err != nil {
				t.Fatalf("pull of the %s %q: %v", tt.kind, unsafeName, err)
			}
			if len(entries) != 0 || len(res.lossy) != 1 {
				t.Fatalf("pull of the %s %q wrote %d files and dropped %q, want no file and one drop", tt.kind, unsafeName, len(entries), res.lossy)
			}
			if len(res.Warnings) != 0 {
				t.Errorf("pull of the %s %q warned %q, want no warning for a resource that is not written", tt.kind, unsafeName, res.Warnings)
			}
		})
	}
}
