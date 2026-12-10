// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/oidcauth"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	entrypointBillingBotRefusal = `You cannot set this entrypoint to run as the service account "billing-bot": it holds scopes you do not hold (agent:billing:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`
	entrypointPayrollBotRefusal = `You cannot set this entrypoint to run as the service account "payroll-bot": it holds scopes you do not hold (agent:payroll:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, change it with sam config apply.`
	entrypointDefaultRefusal    = `You cannot run this entrypoint as the built-in service account "default", which an entrypoint runs as when no service account is set. That service account holds scopes you do not hold (agent:*:invoke, workflow:*:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this entrypoint, set it with sam config apply.`
	experimentBillingBotRefusal = `You cannot set this experiment to run as the service account "billing-bot": it holds scopes you do not hold (agent:billing:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this experiment, change it with sam config apply.`
	experimentPayrollBotRefusal = `You cannot set this experiment to run as the service account "payroll-bot": it holds scopes you do not hold (agent:payroll:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this experiment, change it with sam config apply.`
	experimentEvalRefusal       = `You cannot run this experiment as the built-in service account "eval", which an experiment runs as when no service account is set. That service account holds scopes you do not hold (agent:*:invoke, tool:*:*, workflow:*:invoke). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this experiment, set it with sam config apply.`
	experimentEvalToolRefusal   = `You cannot run this experiment as the built-in service account "eval", which an experiment runs as when no service account is set. That service account holds scopes you do not hold (tool:*:*). Specify a service account whose scopes you hold, or ask an administrator to make this change. If the Agent Mesh UI has no Run as service account setting for this experiment, set it with sam config apply.`
	ghostBotUnknown             = `Run As names the service account "ghost-bot", which does not exist. Create it first, or specify an existing service account.`
)

func (a *apiClient) seedServiceAccount(sub string) {
	a.t.Helper()
	seedSystemUser(a.t, store.NewUsersRepo(a.core.DB()), sub)
}

func newRunAsAPI(t *testing.T) *entrypointAPI {
	t.Helper()
	state, err := entplatform.BuildRBACYAMLState(oidcauth.AuthorizationServiceConfig{}, nil)
	if err != nil {
		t.Fatalf("BuildRBACYAMLState: %v", err)
	}
	return newRBACAPI(t, withRBACYAML(state))
}

func newRunAsExperimentFixture(t *testing.T) experimentFixture {
	t.Helper()
	api := newRunAsAPI(t)
	return experimentFixture{api: api, datasetID: createDataset(api, "run-as-fixture"), evaluators: builtinEvaluatorIDs(api)}
}

func (a *entrypointAPI) createInvokerAccount(name, scope string) {
	a.t.Helper()
	rec := a.call(http.MethodPost, "/rbac/roles", map[string]any{
		"name": name + " invoker", "description": "Role the run-as test grants its service account.",
		"scopes": []string{scope}, "inherits": []string{},
	})
	expectStatus(a.t, rec, http.StatusCreated)
	a.createSystemUser(name, decodeData[Role](a.t, rec).ID)
}

type runAsOutcome struct {
	Status  int
	Message string
	Details map[string][]string
	Stored  string
}

func runAsResponse(t *testing.T, rec *httptest.ResponseRecorder) runAsOutcome {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return runAsOutcome{Status: rec.Code, Message: body.Message, Details: body.ValidationDetails}
}

func slackValues(runAs string) map[string]any {
	return map[string]any{"bot_token": slackBotToken, "app_token": "xapp-app-token", "run_as": runAs}
}

func storedSlackRunAs(t *testing.T, api *entrypointAPI, name string) string {
	t.Helper()
	for _, e := range decodeList[Entrypoint](t, api.call(http.MethodGet, "/entrypoints", nil)).Data {
		if e.Name == name {
			runAs, _ := e.Values["run_as"].(string)
			return "stored as " + runAs
		}
	}
	return "not stored"
}

func storedExperimentRunAs(t *testing.T, api *entrypointAPI, id string) string {
	t.Helper()
	return experimentRunAs(decodeData[Experiment](t, api.call(http.MethodGet, experimentsPath+"/"+id, nil)))
}

func storedExperimentRunAsByName(t *testing.T, api *entrypointAPI, name string) string {
	t.Helper()
	for _, e := range decodeList[Experiment](t, api.call(http.MethodGet, experimentsPath, nil)).Data {
		if e.Name == name {
			return experimentRunAs(e)
		}
	}
	return "not stored"
}

func experimentRunAs(e Experiment) string {
	if e.RunAs == nil {
		return "stored as unset"
	}
	return "stored as " + *e.RunAs
}

func TestRunAs_EntrypointCreate(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		values map[string]any
		want   runAsOutcome
	}{
		{
			name:   "an account holding a scope the caller lacks is refused",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:orders:invoke"},
			values: slackValues("billing-bot"),
			want:   runAsOutcome{Status: http.StatusForbidden, Message: entrypointBillingBotRefusal, Stored: "not stored"},
		},
		{
			name:   "an account whose scopes the caller holds is saved",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:billing:invoke"},
			values: slackValues("billing-bot"),
			want:   runAsOutcome{Status: http.StatusCreated, Stored: "stored as billing-bot"},
		},
		{
			name:   "an empty run as is refused without the default account's scopes",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:billing:invoke"},
			values: slackValues(""),
			want:   runAsOutcome{Status: http.StatusForbidden, Message: entrypointDefaultRefusal, Stored: "not stored"},
		},
		{
			name:   "an empty run as is saved with the default account's scopes",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:*:invoke", "workflow:*:invoke"},
			values: slackValues(""),
			want:   runAsOutcome{Status: http.StatusCreated, Stored: "stored as "},
		},
		{
			name:   "a Slack entrypoint saved without settings is refused without the default account's scopes",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:billing:invoke"},
			want:   runAsOutcome{Status: http.StatusForbidden, Message: entrypointDefaultRefusal, Stored: "not stored"},
		},
		{
			name:   "an account that does not exist is refused as invalid",
			scopes: []string{rbac.ScopeEntrypointCreate, "agent:*:invoke"},
			values: slackValues("ghost-bot"),
			want: runAsOutcome{
				Status: http.StatusUnprocessableEntity, Message: "Unable to create entrypoint",
				Details: map[string][]string{"values.run_as": {ghostBotUnknown}}, Stored: "not stored",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newRunAsAPI(t)
			api.createInvokerAccount("billing-bot", "agent:billing:invoke")

			body := map[string]any{
				"name": "support-slack", "description": "Slack entrypoint the run-as test creates.",
				"entrypointType": "slack",
			}
			if tc.values != nil {
				body["values"] = tc.values
			}
			rec := api.as(tc.scopes...).call(http.MethodPost, "/entrypoints", body)
			got := runAsResponse(t, rec)
			got.Stored = storedSlackRunAs(t, api, "support-slack")
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("POST /entrypoints values %v as %v mismatch (-want +got):\n%s", tc.values, tc.scopes, diff)
			}
		})
	}
}

func TestRunAs_EntrypointUpdate(t *testing.T) {
	keepsRealUser := slackValues("billing-bot")
	keepsRealUser["use_user_identity_in_channels"] = true
	cases := []struct {
		name  string
		seed  map[string]any
		patch map[string]any
		want  runAsOutcome
	}{
		{
			name:  "an edit that leaves run as unchanged is saved",
			patch: map[string]any{"description": "Edited by someone without the account's scopes."},
			want:  runAsOutcome{Status: http.StatusOK, Stored: "stored as billing-bot"},
		},
		{
			name:  "an edit that re-sends the stored settings with run as unchanged is saved",
			patch: map[string]any{"description": "Edited in the form by someone without the account's scopes.", "values": slackValues("billing-bot")},
			want:  runAsOutcome{Status: http.StatusOK, Stored: "stored as billing-bot"},
		},
		{
			name:  "switching to an account holding a scope the caller lacks is refused",
			patch: map[string]any{"values": map[string]any{"run_as": "payroll-bot"}},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: entrypointPayrollBotRefusal, Stored: "stored as billing-bot"},
		},
		{
			name:  "turning off the real user in channels is refused when the caller lacks the run as account's scopes",
			seed:  keepsRealUser,
			patch: map[string]any{"values": map[string]any{"use_user_identity_in_channels": false}},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: entrypointBillingBotRefusal, Stored: "stored as billing-bot"},
		},
		{
			name:  "naming an account the caller lacks is refused even while channels keep the real user",
			seed:  keepsRealUser,
			patch: map[string]any{"values": map[string]any{"run_as": "payroll-bot"}},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: entrypointPayrollBotRefusal, Stored: "stored as billing-bot"},
		},
		{
			name:  "clearing run as is refused without the default account's scopes",
			patch: map[string]any{"values": map[string]any{"run_as": ""}},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: entrypointDefaultRefusal, Stored: "stored as billing-bot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newRunAsAPI(t)
			api.createInvokerAccount("billing-bot", "agent:billing:invoke")
			api.createInvokerAccount("payroll-bot", "agent:payroll:invoke")
			seed := tc.seed
			if seed == nil {
				seed = slackValues("billing-bot")
			}
			created := expectCreated[Entrypoint](t, api.call(http.MethodPost, "/entrypoints", map[string]any{
				"name": "support-slack", "description": "Slack entrypoint the run-as test edits.",
				"entrypointType": "slack", "values": seed,
			}), "entrypoints")

			rec := api.as(rbac.ScopeEntrypointUpdate).call(http.MethodPatch, "/entrypoints/"+created.ID, tc.patch)
			got := runAsResponse(t, rec)
			got.Stored = storedSlackRunAs(t, api, "support-slack")
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("PATCH /entrypoints/{id} %v mismatch (-want +got):\n%s", tc.patch, diff)
			}
		})
	}
}

func TestRunAs_ExperimentCreate(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		runAs  string
		want   runAsOutcome
	}{
		{
			name:   "an unset run as is refused without the eval account's scopes",
			scopes: []string{rbac.ScopeEvaluationCreate, "agent:*:invoke", "workflow:*:invoke"},
			want:   runAsOutcome{Status: http.StatusForbidden, Message: experimentEvalToolRefusal, Stored: "not stored"},
		},
		{
			name:   "an account holding a scope the caller lacks is refused",
			scopes: []string{rbac.ScopeEvaluationCreate, "agent:orders:invoke"},
			runAs:  "billing-bot",
			want:   runAsOutcome{Status: http.StatusForbidden, Message: experimentBillingBotRefusal, Stored: "not stored"},
		},
		{
			name:   "an account whose scopes the caller holds is saved",
			scopes: []string{rbac.ScopeEvaluationCreate, "agent:billing:invoke"},
			runAs:  "billing-bot",
			want:   runAsOutcome{Status: http.StatusCreated, Stored: "stored as system:billing-bot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunAsExperimentFixture(t)
			f.api.createInvokerAccount("billing-bot", "agent:billing:invoke")
			body := f.body("run-as-experiment", "support_agent")
			body["runAs"] = tc.runAs

			got := runAsResponse(t, f.api.as(tc.scopes...).call(http.MethodPost, experimentsPath, body))
			got.Stored = storedExperimentRunAsByName(t, f.api, "run-as-experiment")
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("POST %s runAs %q as %v mismatch (-want +got):\n%s", experimentsPath, tc.runAs, tc.scopes, diff)
			}
		})
	}
}

func TestRunAs_ExperimentUpdate(t *testing.T) {
	cases := []struct {
		name  string
		patch map[string]any
		want  runAsOutcome
	}{
		{
			name:  "an edit that leaves run as unchanged is saved",
			patch: map[string]any{"name": "renamed-run-as-experiment"},
			want:  runAsOutcome{Status: http.StatusOK, Stored: "stored as system:billing-bot"},
		},
		{
			name:  "an edit that re-sends the stored run as by its bare name is saved",
			patch: map[string]any{"name": "renamed-run-as-experiment", "runAs": "billing-bot"},
			want:  runAsOutcome{Status: http.StatusOK, Stored: "stored as system:billing-bot"},
		},
		{
			name:  "switching to an account holding a scope the caller lacks is refused",
			patch: map[string]any{"runAs": "payroll-bot"},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: experimentPayrollBotRefusal, Stored: "stored as system:billing-bot"},
		},
		{
			name:  "clearing run as is refused without the eval account's scopes",
			patch: map[string]any{"runAs": nil},
			want:  runAsOutcome{Status: http.StatusForbidden, Message: experimentEvalRefusal, Stored: "stored as system:billing-bot"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunAsExperimentFixture(t)
			f.api.createInvokerAccount("billing-bot", "agent:billing:invoke")
			f.api.createInvokerAccount("payroll-bot", "agent:payroll:invoke")
			body := f.body("run-as-experiment", "support_agent")
			body["runAs"] = "billing-bot"
			created := expectCreated[Experiment](t, f.api.call(http.MethodPost, experimentsPath, body), "evaluations/experiments")

			got := runAsResponse(t, f.api.as(rbac.ScopeEvaluationUpdate).call(http.MethodPatch, experimentsPath+"/"+created.ID, tc.patch))
			got.Stored = storedExperimentRunAs(t, f.api, created.ID)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("PATCH %s/{id} %v mismatch (-want +got):\n%s", experimentsPath, tc.patch, diff)
			}
		})
	}
}
