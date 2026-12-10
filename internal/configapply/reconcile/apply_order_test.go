// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package reconcile

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/target"
	"github.com/SolaceProducts/solace-agent-mesh/internal/configapply/wire"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/apiv2"
)

type requestRecorder struct {
	failGetPath      string
	refuseDeletePath string

	mu    sync.Mutex
	calls []string
}

func (r *requestRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !isV2ProbeOrPreflight(req) {
		r.mu.Lock()
		r.calls = append(r.calls, req.Method+" "+req.URL.Path)
		r.mu.Unlock()
	}
	if req.Method == http.MethodGet && req.URL.Path == r.failGetPath {
		http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
		return
	}
	if req.Method == http.MethodDelete && req.URL.Path == r.refuseDeletePath {
		writeV2Error(w, http.StatusConflict, "The service account is in use by entrypoint \"support\".", nil)
		return
	}
	if req.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(req.URL.Path, "/dependents") {
		_, _ = w.Write([]byte(`{"data":[],"meta":{}}`))
		return
	}
	if strings.HasPrefix(req.URL.Path, platform.APIV2Prefix+"/") {
		_, _ = w.Write([]byte(`{"data":{"id":"wf-1"}}`))
		return
	}
	_, _ = w.Write([]byte(`{"id":"wf-1"}`))
}

func (r *requestRecorder) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func newRecordingClient(t *testing.T, rec *requestRecorder) *Client {
	t.Helper()
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return NewClient(target.Resolved{URL: srv.URL})
}

func renameModelPlan() *PlanResult {
	return &PlanResult{
		Models: &kindPlan{
			Kind:    "model",
			Creates: []modelOp{{Name: "jev-new"}},
			Deletes: []modelOp{{Name: "jev-old", ID: "m-old"}},
		},
		Workflows: &workflowKindPlan{
			Kind:    "workflow",
			Updates: []workflowOp{{Name: "triage", ID: "wf-1"}},
		},
	}
}

func TestApplyPlan_ModelDeleteOrder(t *testing.T) {
	cases := []struct {
		name string
		opts ApplyOptions
		want []string
	}{
		{
			name: "deploys on",
			opts: ApplyOptions{Prune: true},
			want: []string{
				"POST " + platform.APIV2Prefix + modelsResource.path,
				"PUT " + platform.APIV2Prefix + workflowsResource.path + "/wf-1",
				"POST " + platform.APIV2Prefix + workflowDeploymentsResource.path,
				"GET " + platform.APIV2Prefix + modelsResource.path + "/m-old/dependents",
				"DELETE " + platform.APIV2Prefix + modelsResource.path + "/m-old",
			},
		},
		{
			name: "no deploy",
			opts: ApplyOptions{Prune: true, NoDeploy: true},
			want: []string{
				"POST " + platform.APIV2Prefix + modelsResource.path,
				"PUT " + platform.APIV2Prefix + workflowsResource.path + "/wf-1",
				"GET " + platform.APIV2Prefix + modelsResource.path + "/m-old/dependents",
				"DELETE " + platform.APIV2Prefix + modelsResource.path + "/m-old",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &requestRecorder{}
			c := newRecordingClient(t, rec)
			plan := renameModelPlan()
			out := &ApplyResult{Plan: plan}
			if err := applyPlan(t.Context(), c, plan, tc.opts, out); err != nil {
				t.Fatalf("applyPlan: %v", err)
			}
			if got := rec.recorded(); !slices.Equal(got, tc.want) {
				t.Errorf("platform calls = %v, want %v", got, tc.want)
			}
			if len(out.Models.Created) != 1 || len(out.Models.Deleted) != 1 || len(out.Models.Failures) != 0 {
				t.Errorf("model outcome = %+v", out.Models)
			}
		})
	}
}

func TestApplyPlan_ModelDeleteRefusedWhileAWorkflowNamesIt(t *testing.T) {
	var deleted bool
	srv := httptest.NewServer(servedOnV2(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == platform.APIV2Prefix+modelsResource.path+"/m-old/dependents":
			writeV2Page(w, []apiv2.ModelDependent{
				{Type: "modelDependent", Key: "a-1", Name: "helper", DependentType: "agent", DeploymentStatus: "deployed"},
				{Type: "modelDependent", Key: "wf-1", Name: "triage", DependentType: "workflow", DeploymentStatus: "deployed"},
			})
		case req.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			writeV2Error(w, http.StatusNotFound, "unexpected", nil)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(target.Resolved{URL: srv.URL})
	plan := &PlanResult{Models: &kindPlan{
		Kind:    "model",
		Deletes: []modelOp{{Name: "jev-old", ID: "m-old"}},
	}}
	out := &ApplyResult{Plan: plan}

	if err := applyPlan(t.Context(), c, plan, ApplyOptions{Prune: true, NoDeploy: true}, out); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}
	if deleted {
		t.Error("the model was deleted while a workflow still names it")
	}
	if len(out.Models.Failures) != 1 || !strings.Contains(out.Models.Failures[0].Err.Error(), `workflow(s) "triage"`) {
		t.Fatalf("model outcome = %+v, want one failure naming the workflow", out.Models)
	}
	if strings.Contains(out.Models.Failures[0].Err.Error(), "helper") {
		t.Errorf("failure %q names the agent, which the platform undeploys as before", out.Models.Failures[0].Err)
	}
}

func TestApplyPlan_ModelDeletesSkippedWithoutPrune(t *testing.T) {
	rec := &requestRecorder{}
	c := newRecordingClient(t, rec)
	plan := &PlanResult{Models: &kindPlan{
		Kind:    "model",
		Deletes: []modelOp{{Name: "jev-old", ID: "m-old"}},
	}}
	out := &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), c, plan, ApplyOptions{}, out); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}
	if got := rec.recorded(); len(got) != 0 {
		t.Errorf("platform calls = %v, want none", got)
	}
	if len(out.Models.Skipped) != 1 || out.Models.Skipped[0].Err != nil || len(out.Models.Deleted) != 0 {
		t.Errorf("model outcome = %+v", out.Models)
	}
}

func abortingSyncPlan() *PlanResult {
	return &PlanResult{
		Models: &kindPlan{
			Kind:    "model",
			Deletes: []modelOp{{Name: "jev-old", ID: "m-old"}},
		},
		Agents: &agentKindPlan{
			Kind:    "agent",
			Creates: []agentOp{{Name: "helper"}},
		},
	}
}

func TestApplyPlan_AbortWithoutPruneKeepsThePruneSkip(t *testing.T) {
	c := newRecordingClient(t, &requestRecorder{failGetPath: platform.APIV2Prefix + skillsResource.path})
	plan := abortingSyncPlan()
	out := &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), c, plan, ApplyOptions{}, out); err == nil {
		t.Fatal("applyPlan: want the skill placeholder failure")
	}
	if len(out.Models.Skipped) != 1 || out.Models.Skipped[0].Err != nil {
		t.Errorf("model outcome = %+v, want one plain prune skip", out.Models)
	}
}

func TestApplyPlan_AbortRecordsModelDeletesAsSkipped(t *testing.T) {
	for _, noDeploy := range []bool{false, true} {
		rec := &requestRecorder{failGetPath: platform.APIV2Prefix + skillsResource.path}
		c := newRecordingClient(t, rec)
		plan := abortingSyncPlan()
		out := &ApplyResult{Plan: plan}
		err := applyPlan(t.Context(), c, plan, ApplyOptions{Prune: true, NoDeploy: noDeploy}, out)
		if err == nil || !strings.Contains(err.Error(), "resolve skill placeholders") {
			t.Fatalf("noDeploy=%v: applyPlan error = %v, want the skill placeholder failure", noDeploy, err)
		}
		if slices.Contains(rec.recorded(), "DELETE "+platform.APIV2Prefix+modelsResource.path+"/m-old") {
			t.Errorf("noDeploy=%v: the model was deleted after the abort", noDeploy)
		}
		if len(out.Models.Skipped) != 1 || !errors.Is(out.Models.Skipped[0].Err, errModelDeletesNotReached) {
			t.Fatalf("noDeploy=%v: model outcome = %+v, want the delete recorded as not attempted", noDeploy, out.Models)
		}
		var buf bytes.Buffer
		renderApplyKind(&buf, out.Models, "models", FormatOptions{NoColor: true})
		if !strings.Contains(buf.String(), "delete skipped: "+errModelDeletesNotReached.Error()) {
			t.Errorf("noDeploy=%v: rendered outcome = %q, want the not-attempted reason", noDeploy, buf.String())
		}
	}
}

func TestApplyPlan_AbortRecordsSystemUserDeletesAsSkipped(t *testing.T) {
	pruned := &systemUserPlan{Kind: "systemUser", Deletes: []systemUserOp{{Header: "nightly-evals", Name: "nightly-evals", ID: "su-1"}}}
	beforeRBACPhase := abortingSyncPlan()
	beforeRBACPhase.SystemUsers = pruned
	cases := []struct {
		name        string
		failGetPath string
		plan        *PlanResult
		wantErr     string
	}{
		{"before the RBAC phase", platform.APIV2Prefix + skillsResource.path, beforeRBACPhase, "resolve skill placeholders"},
		{"at the experiments", platform.APIV2Prefix + evalDatasetsResource.path, &PlanResult{
			Datasets:    &datasetKindPlan{Kind: "dataset"},
			SystemUsers: pruned,
			Experiments: &experimentKindPlan{Kind: "experiment", Creates: []experimentOp{{Name: "nightly"}}},
		}, "resolve experiment placeholders"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &requestRecorder{failGetPath: tc.failGetPath}
			out := &ApplyResult{Plan: tc.plan}
			err := applyPlan(t.Context(), newRecordingClient(t, rec), tc.plan, ApplyOptions{Prune: true}, out)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("applyPlan error = %v, want %q", err, tc.wantErr)
			}
			if slices.Contains(rec.recorded(), "DELETE "+platform.APIV2Prefix+serviceAccountsResource.path+"/su-1") {
				t.Error("the system user was deleted after the abort")
			}
			var buf bytes.Buffer
			renderSystemUserApply(&buf, out.SystemUsers, FormatOptions{NoColor: true})
			if !strings.Contains(buf.String(), "skipped (apply stopped before deleting it)") {
				t.Errorf("rendered outcome = %q, want the delete reported as not attempted", buf.String())
			}
			want := ApplyOpResult{Kind: "systemUser", Name: "nightly-evals", Status: "skipped", Action: "delete", Error: "apply stopped before service account deletes ran"}
			if !slices.Contains(out.Results(), want) {
				t.Errorf("results = %+v, want %+v", out.Results(), want)
			}
		})
	}
}

func TestApplyPlan_NoDeployStillAttemptsSystemUserDeletesAndReportsARefusal(t *testing.T) {
	deletePath := platform.APIV2Prefix + serviceAccountsResource.path + "/su-1"
	rec := &requestRecorder{refuseDeletePath: deletePath}
	plan := &PlanResult{
		Workflows:   &workflowKindPlan{Kind: "workflow", Updates: []workflowOp{{Name: "triage", ID: "wf-1"}}},
		SystemUsers: &systemUserPlan{Kind: "systemUser", Deletes: []systemUserOp{{Header: "nightly-evals", Name: "nightly-evals", ID: "su-1"}}},
	}
	out := &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), newRecordingClient(t, rec), plan, ApplyOptions{Prune: true, NoDeploy: true}, out); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}
	want := []string{
		"PUT " + platform.APIV2Prefix + workflowsResource.path + "/wf-1",
		"DELETE " + deletePath,
	}
	if got := rec.recorded(); !slices.Equal(got, want) {
		t.Errorf("platform calls = %v, want %v", got, want)
	}
	var refused *ApplyOpResult
	for _, r := range out.Results() {
		if r.Kind == "systemUser" && r.Name == "nightly-evals" {
			refused = &r
		}
	}
	if refused == nil || refused.Status != "failed" || refused.Action != "delete" || !strings.Contains(refused.Error, "The service account is in use by entrypoint") {
		t.Errorf("service account result = %+v, want a failed delete carrying the platform's refusal", refused)
	}
	var buf bytes.Buffer
	renderSystemUserApply(&buf, out.SystemUsers, FormatOptions{NoColor: true})
	if !strings.Contains(buf.String(), "delete failed") {
		t.Errorf("rendered outcome = %q, want the refusal reported as a failed delete", buf.String())
	}
}

func isV2ProbeOrPreflight(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	return r.URL.Path == versionEndpoint || r.URL.Path == APIV2ProbePath && "?"+r.URL.RawQuery == APIV2ProbeQuery ||
		r.URL.Path == platform.APIV2Prefix+serviceAccountsResource.path && r.URL.RawQuery == "pageSize=1"
}

func TestApplyPlan_SystemUserDeletedAfterExperimentsAndDeployments(t *testing.T) {
	rec := &requestRecorder{}
	c := newRecordingClient(t, rec)
	plan := &PlanResult{
		Workflows:   &workflowKindPlan{Kind: "workflow", Updates: []workflowOp{{Name: "triage", ID: "wf-1"}}},
		SystemUsers: &systemUserPlan{Kind: "systemUser", Deletes: []systemUserOp{{Header: "nightly-evals", Name: "nightly-evals", ID: "su-1"}}},
		Experiments: &experimentKindPlan{Kind: "experiment", Deletes: []experimentOp{{Name: "nightly", ID: "exp-1"}}},
	}
	out := &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), c, plan, ApplyOptions{Prune: true}, out); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}
	want := []string{
		"PUT " + platform.APIV2Prefix + workflowsResource.path + "/wf-1",
		"DELETE " + platform.APIV2Prefix + evalExperimentsResource.path + "/exp-1",
		"POST " + platform.APIV2Prefix + workflowDeploymentsResource.path,
		"DELETE " + platform.APIV2Prefix + serviceAccountsResource.path + "/su-1",
	}
	if got := rec.recorded(); !slices.Equal(got, want) {
		t.Errorf("platform calls = %v, want %v", got, want)
	}
	if len(out.SystemUsers.Deleted) != 1 || len(out.SystemUsers.Failures) != 0 {
		t.Errorf("system user outcome = %+v", out.SystemUsers)
	}

	miniIDP := &requestRecorder{}
	plan.RBACWritesBlocked = true
	out = &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), newRecordingClient(t, miniIDP), plan, ApplyOptions{Prune: true}, out); err != nil {
		t.Fatalf("applyPlan against a mini IDP: %v", err)
	}
	if slices.Contains(miniIDP.recorded(), want[3]) {
		t.Errorf("platform calls against a mini IDP = %v, want no system user delete", miniIDP.recorded())
	}
	if skipped := out.SystemUsers.Skipped; len(skipped) != 1 || skipped[0].Reason != skipReasonMiniIDP {
		t.Errorf("system user outcome against a mini IDP = %+v, want one skipped as mini IDP", out.SystemUsers)
	}
}

func TestApplyPlan_ServiceAccountCreatedBeforeTheEntrypointThatRunsAsIt(t *testing.T) {
	rec := &requestRecorder{}
	c := newRecordingClient(t, rec)
	plan := &PlanResult{
		SystemUsers: &systemUserPlan{Kind: "serviceAccount", Creates: []systemUserOp{{
			Header: "support-bot", Name: "support-bot",
			Create: wire.CreateSystemUserRequest{Name: "support-bot", RoleIDs: []string{"role-1"}},
		}}},
		Gateways: &gatewayKindPlan{Kind: "entrypoint", Creates: []gatewayOp{{
			Name:   "support",
			Create: wire.CreateEntrypointRequest{Name: "support", EntrypointType: "webhook", Values: map[string]any{"runAs": "support-bot"}},
		}}},
	}
	out := &ApplyResult{Plan: plan}
	if err := applyPlan(t.Context(), c, plan, ApplyOptions{NoDeploy: true}, out); err != nil {
		t.Fatalf("applyPlan: %v", err)
	}
	want := []string{
		"POST " + platform.APIV2Prefix + serviceAccountsResource.path,
		"POST " + platform.APIV2Prefix + entrypointsResource.path,
	}
	if got := rec.recorded(); !slices.Equal(got, want) {
		t.Errorf("platform calls = %v, want %v", got, want)
	}
}
