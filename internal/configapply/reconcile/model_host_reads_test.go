// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/resolve"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
)

func TestPlanModels_RefusesASettingThatReadsFromTheServer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		field  string
		reason string
		edit   func(m map[string]any)
	}{
		{"a file key in authConfig", "authConfig.api_key_file", "Instead, set authConfig.api_key to a ${VAR} or vault:// reference", func(m map[string]any) {
			m["authConfig"] = map[string]any{"type": "apikey", "api_key_file": "/etc/secrets/openai"}
		}},
		{"a file key in modelParams", "modelParams.auth_credentials_file", "credential in authConfig", func(m map[string]any) {
			m["modelParams"] = map[string]any{"auth_credentials_file": "/etc/secrets/vertex.json"}
		}},
		{"an environment reference in authConfig", "authConfig.aws_session_token", "Write the value as a ${VAR} or vault:// reference", func(m map[string]any) {
			m["authConfig"] = map[string]any{"type": "aws_iam", "aws_session_token": "env.AWS_SESSION_TOKEN"}
		}},
		{"an external account credential", "authConfig.vertex_credentials", "accepts only a service-account key", func(m map[string]any) {
			m["authConfig"] = map[string]any{"type": "gcp_service_account", "vertex_credentials": `{"type":"external_account"}`}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := fixtureSpec(tc.edit)

			_, err := planModels(t.Context(), nil, []resolve.ResolvedResource{resolved("general", spec)}, nil)

			if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("err = %v, want a refusal naming %s and saying %q", err, tc.field, tc.reason)
			}
		})
	}
}

func TestPlanModels_ASavedSettingThatReadsFromTheServerIsNoChange(t *testing.T) {
	t.Parallel()
	apiBase := "https://api.anthropic.com"
	description := "fixture"
	cases := []struct {
		name        string
		edit        func(m map[string]any)
		authConfig  map[string]any
		modelParams map[string]any
	}{
		{"beside settings the file declares", nil,
			map[string]any{"apiKey": "sk-ant", "api_key_file": "/etc/secrets/openai"},
			map[string]any{"temperature": 0.2, "endpoints": map[string]any{"runtime": "env.BEDROCK_RUNTIME"}}},
		{"as the only parameter", func(m map[string]any) { delete(m, "modelParams") },
			map[string]any{"apiKey": "sk-ant"},
			map[string]any{"api_key_file": "/etc/secrets/openai"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			actual := []wire.ModelResponse{{
				ID: "id-1", Alias: "planning", Provider: sp("anthropic"), ModelName: sp("claude-opus-4-7"),
				APIBase: &apiBase, AuthType: "none", Description: &description,
				AuthConfig: tc.authConfig, ModelParams: tc.modelParams,
			}}

			plan, err := planModels(t.Context(), nil, []resolve.ResolvedResource{resolved("planning", fixtureSpec(tc.edit))}, actual)

			if err != nil {
				t.Fatalf("planModels: %v", err)
			}
			if len(plan.Unchanged) != 1 || len(plan.Creates)+len(plan.Updates)+len(plan.Deletes) != 0 {
				t.Errorf("a file pulled without the setting plans a change: creates=%d updates=%+v deletes=%d",
					len(plan.Creates), plan.Updates, len(plan.Deletes))
			}
		})
	}
}
