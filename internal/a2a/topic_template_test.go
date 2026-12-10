// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
)

const (
	taskID      = "3f2b8c1e-5a47-4d0e-9b61-7c2e4a9d1f08"
	subTaskID   = "9a7d6c55-1e2b-4f3a-8c90-0b1d2e3f4a5b"
	requestID   = "c4e1a2b3-6d7f-48a9-b0c1-d2e3f4a5b6c7"
	executionID = "5e6f7a8b-9c0d-4e1f-a2b3-c4d5e6f7a8b9"
	corrID      = "0d1e2f3a-4b5c-4d6e-8f70-a1b2c3d4e5f6"
	gatewayID   = "web-gateway-7"
	agentName   = "OrchestratorAgent"
	userID      = "alice@example.com"
)

var topicNamespaces = []string{"", "acme", "acme/prod/"}

type topicCase struct {
	name  string
	build func(namespace string) string
	want  a2a.TopicTemplate
}

func plain(template string) a2a.TopicTemplate {
	return a2a.TopicTemplate{Template: template}
}

func statusUpdate(template string) a2a.TopicTemplate {
	return a2a.TopicTemplate{Template: template, StatusUpdate: true}
}

func userData(template string) a2a.TopicTemplate {
	return a2a.TopicTemplate{Template: template, CarriesUserData: true}
}

func topicCases() []topicCase {
	return []topicCase{
		{"DiscoveryAgentCardsTopic", a2a.DiscoveryAgentCardsTopic, plain("{namespace}/a2a/v1/discovery/agentcards")},
		{"DiscoveryGatewayCardsTopic", a2a.DiscoveryGatewayCardsTopic, plain("{namespace}/a2a/v1/discovery/gatewaycards")},
		{"AWEAgentsRequestTopic", a2a.AWEAgentsRequestTopic, plain("{namespace}/sam/v1/awe/agents/request")},
		{"AWEAgentsReplyTopic", func(ns string) string { return a2a.AWEAgentsReplyTopic(ns, requestID) }, plain("{namespace}/sam/v1/awe/agents/request/reply/{request_id}")},
		{"AWEAgentsChangedTopic", a2a.AWEAgentsChangedTopic, plain("{namespace}/sam/v1/awe/agents/changed")},
		{"AWEStatusTopic", a2a.AWEStatusTopic, plain("{namespace}/sam/v1/awe/status")},
		{"GatewayRPCReplyTopic", func(ns string) string { return a2a.GatewayRPCReplyTopic(ns, requestID) }, plain("{namespace}/sam/v1/gateway/rpc/reply/{rpc_id}")},
		{"EntrypointApplyTopic", a2a.EntrypointApplyTopic, plain("{namespace}/sam/v1/gateway/entrypoints/apply")},
		{"GWEStatusTopic", a2a.GWEStatusTopic, plain("{namespace}/sam/v1/gwe/status")},
		{"AgentCardRequestTopic", a2a.AgentCardRequestTopic, plain("{namespace}/sam/v1/discovery/agentcards/request")},
		{"AgentRequestTopic", func(ns string) string { return a2a.AgentRequestTopic(ns, agentName) }, plain("{namespace}/a2a/v1/agent/request/{agent_name}")},
		{"GatewayStatusTopic", func(ns string) string { return a2a.GatewayStatusTopic(ns, gatewayID, taskID) }, statusUpdate("{namespace}/a2a/v1/gateway/status/{gateway_id}/{task_id}")},
		{"GatewayResponseTopic", func(ns string) string { return a2a.GatewayResponseTopic(ns, gatewayID, taskID) }, plain("{namespace}/a2a/v1/gateway/response/{gateway_id}/{task_id}")},
		{"GatewayLogTopic", func(ns string) string { return a2a.GatewayLogTopic(ns, gatewayID, taskID) }, statusUpdate("{namespace}/sam/v1/gateway/log/{gateway_id}/{task_id}")},
		{"GatewayStreamTaskTopic", func(ns string) string { return a2a.GatewayStreamTaskTopic(ns, gatewayID, taskID) }, statusUpdate("{namespace}/sam/v1/gateway/stream/task/{gateway_id}/{task_id}")},
		{"PeerStatusTopic", func(ns string) string { return a2a.PeerStatusTopic(ns, agentName, subTaskID) }, statusUpdate("{namespace}/a2a/v1/agent/status/{agent_name}/{task_id}")},
		{"PeerResponseTopic", func(ns string) string { return a2a.PeerResponseTopic(ns, agentName, subTaskID) }, plain("{namespace}/a2a/v1/agent/response/{agent_name}/{task_id}")},
		{"TrustCardTopic", func(ns string) string { return a2a.TrustCardTopic(ns, "agent", agentName) }, plain("{namespace}/a2a/v1/trust/{component_type}/{component_id}")},
		{"ModelConfigBootstrapRequestTopic", func(ns string) string { return a2a.ModelConfigBootstrapRequestTopic(ns, "gpt-4o") }, plain("{namespace}/configuration/model/bootstrap/{model_id}")},
		{"ModelConfigBootstrapResponseTopic", func(ns string) string { return a2a.ModelConfigBootstrapResponseTopic(ns, "gpt-4o", agentName) }, plain("{namespace}/configuration/model/response/{model_id}/{component_id}")},
		{"ModelConfigUpdateTopic", func(ns string) string { return a2a.ModelConfigUpdateTopic(ns, "gpt-4o") }, plain("{namespace}/configuration/model/{model_id_or_alias}")},
		{"ControlAppsTopic", func(ns string) string { return a2a.ControlAppsTopic(ns, "get") }, plain("{namespace}/sam/v1/control/{method}/apps")},
		{"ControlAppTopic", func(ns string) string { return a2a.ControlAppTopic(ns, agentName, "patch") }, plain("{namespace}/sam/v1/control/{method}/apps/{app_name}")},
		{"ControlAppCustomTopic", func(ns string) string { return a2a.ControlAppCustomTopic(ns, agentName, "patch", "instances") }, plain("{namespace}/sam/v1/control/{method}/apps/{app_name}/{custom_path}")},
		{"ControlAppCustomTopicMultiLevel", func(ns string) string {
			return a2a.ControlAppCustomTopic(ns, agentName, "patch", "instances/"+agentName+"@agent-link")
		}, plain("{namespace}/sam/v1/control/{method}/apps/{app_name}/{custom_path}")},
		{"LifecycleTopic", func(ns string) string { return a2a.LifecycleTopic(ns, "gateway", "started") }, plain("{namespace}/sam/v1/lifecycle/{component}/{event}")},
		{"STRStateRequestTopic", a2a.STRStateRequestTopic, plain("{namespace}/sam/v1/lifecycle/str/state_request")},
		{"FeedbackTopic", a2a.FeedbackTopic, plain("{namespace}/sam/v1/feedback")},
		{"ProductAnalyticsIngestTopic", a2a.ProductAnalyticsIngestTopic, plain("{namespace}/sam/v1/analytics/ingest/server")},
		{"ProductAnalyticsCLIIngestTopic", a2a.ProductAnalyticsCLIIngestTopic, plain("{namespace}/sam/v1/analytics/ingest/cli")},
		{"SyncNotifyTopic", func(ns string) string { return a2a.SyncNotifyTopic(ns, a2a.SyncCategoryState) }, plain("{namespace}/sam/v1/sync/{category}")},
		{"SamEventsTopic", func(ns string) string { return a2a.SamEventsTopic(ns, "deep_research", "plan_response") }, plain("{namespace}/sam/events/{category}/{action}")},
		{"AuthzLookupTopic", func(ns string) string { return a2a.AuthzLookupTopic(ns, gatewayID) }, plain("{namespace}/sam/v1/authz/lookup/{gateway_id}")},
		{"AuthzResponseTopic", func(ns string) string { return a2a.AuthzResponseTopic(ns, gatewayID) }, plain("{namespace}/sam/v1/authz/response/{gateway_id}")},
		{"AuthzRolesChangedTopic", a2a.AuthzRolesChangedTopic, plain("{namespace}/sam/v1/authz/roles/changed")},
		{"AuthzUsersChangedTopic", a2a.AuthzUsersChangedTopic, plain("{namespace}/sam/v1/authz/users/changed")},
		{"WebuiSettingsUpdateTopic", a2a.WebuiSettingsUpdateTopic, plain("{namespace}/sam/v1/webuiSettings/update")},
		{"UserUpsertTopic", func(ns string) string { return a2a.UserUpsertTopic(ns, gatewayID) }, plain("{namespace}/sam/v1/identity/upsert/{gateway_id}")},
		{"UserUpsertResponseTopic", func(ns string) string { return a2a.UserUpsertResponseTopic(ns, gatewayID) }, plain("{namespace}/sam/v1/identity/response/{gateway_id}")},
		{"ToolDeployedTopic", a2a.ToolDeployedTopic, plain("{namespace}/sam/v1/tool/deployed")},
		{"NotifyRequestTopic", func(ns string) string { return a2a.NotifyRequestTopic(ns, userID) }, userData("{namespace}/sam/v1/notify/request/{user_id}")},
		{"ScheduleRequestTopic", a2a.ScheduleRequestTopic, plain("{namespace}/sam/v1/schedule/request")},
		{"ScheduleReplyTopic", func(ns string) string { return a2a.ScheduleReplyTopic(ns, requestID) }, plain("{namespace}/sam/v1/schedule/reply/{request_id}")},
		{"ToolAuthRegisterTopic", a2a.ToolAuthRegisterTopic, plain("{namespace}/sam/v1/toolauth/register")},
		{"NotifyDeliverTopic", func(ns string) string { return a2a.NotifyDeliverTopic(ns, "slack", requestID) }, plain("{namespace}/sam/v1/notify/deliver/{gateway_type}/{request_id}")},
		{"NotifyResolveTopic", func(ns string) string { return a2a.NotifyResolveTopic(ns, "slack") }, plain("{namespace}/sam/v1/notify/resolve/{gateway_type}")},
		{"NotifyResolveReplyTopic", func(ns string) string { return a2a.NotifyResolveReplyTopic(ns, requestID) }, plain("{namespace}/sam/v1/notify/resolve-reply/{request_id}")},
		{"NotifyInboxCreatedTopic", a2a.NotifyInboxCreatedTopic, plain("{namespace}/sam/v1/notify/inboxCreated")},
		{"UserEventTopic", a2a.UserEventTopic, plain("{namespace}/sam/v1/gateway/userEvent")},
		{"NotifyPresenceTopic", func(ns string) string { return a2a.NotifyPresenceTopic(ns, userID) }, userData("{namespace}/sam/v1/notify/presence/{user_id}")},
		{"NotifyReplyTopic", func(ns string) string { return a2a.NotifyReplyTopic(ns, requestID) }, plain("{namespace}/sam/v1/notify/reply/{request_id}")},
		{"NotifyResponseTopic", func(ns string) string { return a2a.NotifyResponseTopic(ns, agentName, requestID) }, plain("{namespace}/sam/v1/notify/response/{requester_id}/{request_id}")},
		{"AgentForwardTopic", func(ns string) string { return a2a.AgentForwardTopic(ns, agentName) }, plain("{namespace}/sam/v1/agent/forward/{agent_name}")},
		{"WorkflowForwardTopic", func(ns string) string { return a2a.WorkflowForwardTopic(ns, "nightly-report") }, plain("{namespace}/sam/v1/workflow/forward/{workflow_name}")},
		{"WorkflowDeadlineTopic", func(ns string) string { return a2a.WorkflowDeadlineTopic(ns, "nightly-report", executionID) }, plain("{namespace}/sam/v1/workflow/deadline/{workflow_name}/{execution_id}")},
		{"WorkflowWakeTopic", func(ns string) string { return a2a.WorkflowWakeTopic(ns, "nightly-report", executionID) }, plain("{namespace}/sam/v1/workflow/wake/{workflow_name}/{execution_id}")},
		{"SpendEventTopic", a2a.SpendEventTopic, plain("{namespace}/sam/v1/governance/spend")},
		{"BudgetStateTopic", a2a.BudgetStateTopic, plain("{namespace}/sam/v1/governance/budgetState")},
		{"SpendFiledTopic", a2a.SpendFiledTopic, plain("{namespace}/sam/v1/governance/spendFiled")},
		{"BudgetsChangedTopic", a2a.BudgetsChangedTopic, plain("{namespace}/sam/v1/governance/budgetsChanged")},
		{"WhatsAppDoorbellTopic", func(ns string) string { return a2a.WhatsAppDoorbellTopic(ns, gatewayID) }, plain("{namespace}/sam/v1/gdk/whatsapp/doorbell/{gateway_id}")},
		{"remotetool.InvokeTopic", func(ns string) string { return remotetool.InvokeTopic(ns, "send_email") }, plain("{namespace}/a2a/v1/sam_remote_tool/invoke/{tool_name}")},
		{"remotetool.ResponseTopic", func(ns string) string { return remotetool.ResponseTopic(ns, agentName, corrID) }, plain("{namespace}/a2a/v1/sam_remote_tool/response/{agent_name}/{correlation_id}")},
		{"remotetool.StatusTopic", func(ns string) string { return remotetool.StatusTopic(ns, agentName, corrID) }, statusUpdate("{namespace}/a2a/v1/sam_remote_tool/status/{agent_name}/{correlation_id}")},
		{"remotetool.InitTopic", func(ns string) string { return remotetool.InitTopic(ns, "send_email") }, plain("{namespace}/a2a/v1/sam_remote_tool/init/{tool_name}")},
		{"remotetool.InitRequestTopic", func(ns string) string { return remotetool.InitRequestTopic(ns, "send_email") }, plain("{namespace}/a2a/v1/sam_remote_tool/init_request/{tool_name}")},
		{"remotetool.RemovedTopic", func(ns string) string { return remotetool.RemovedTopic(ns, "send_email") }, plain("{namespace}/a2a/v1/sam_remote_tool/removed/{tool_name}")},
		{"remotetool.FailedDiscoveryTopic", func(ns string) string { return remotetool.FailedDiscoveryTopic(ns, "send_email") }, plain("{namespace}/a2a/v1/sam_remote_tool/failed/{tool_name}")},
		{"remotetool.CancelTopic", func(ns string) string { return remotetool.CancelTopic(ns, corrID) }, plain("{namespace}/a2a/v1/sam_remote_tool/cancel/{correlation_id}")},
		{"remotetool.SkillInitTopic", func(ns string) string { return remotetool.SkillInitTopic(ns, "pdf-summary") }, plain("{namespace}/a2a/v1/sam_skill/init/{skill_name}")},
		{"remotetool.SkillRemovedTopic", func(ns string) string { return remotetool.SkillRemovedTopic(ns, "pdf-summary") }, plain("{namespace}/a2a/v1/sam_skill/removed/{skill_name}")},
		{"remotetool.SkillInitRequestTopic", remotetool.SkillInitRequestTopic, plain("{namespace}/a2a/v1/sam_skill/init_request")},
	}
}

func TestMatchTopicTemplate_EveryBuilder(t *testing.T) {
	t.Parallel()
	for _, tc := range topicCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, namespace := range topicNamespaces {
				topic := tc.build(namespace)
				got, ok := a2a.MatchTopicTemplate(topic)
				if !ok {
					t.Errorf("namespace %q: MatchTopicTemplate(%q) ok = false, want true", namespace, topic)
					continue
				}
				if diff := cmp.Diff(tc.want, got); diff != "" {
					t.Errorf("namespace %q: MatchTopicTemplate(%q) mismatch (-want +got):\n%s", namespace, topic, diff)
				}
			}
		})
	}
}

func TestMatchTopicTemplate_ControlCustomPathDepth(t *testing.T) {
	t.Parallel()
	want := plain("{namespace}/sam/v1/control/{method}/apps/{app_name}/{custom_path}")
	for _, customPath := range []string{"a", "a/b", "a/b/c/d"} {
		t.Run(customPath, func(t *testing.T) {
			t.Parallel()
			topic := a2a.ControlAppCustomTopic("acme", agentName, "post", customPath)
			got, ok := a2a.MatchTopicTemplate(topic)
			if !ok {
				t.Fatalf("MatchTopicTemplate(%q) ok = false, want true", topic)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("MatchTopicTemplate(%q) mismatch (-want +got):\n%s", topic, diff)
			}
		})
	}
}

func TestMatchTopicTemplate_TemplateIsIndependentOfIdentifiers(t *testing.T) {
	t.Parallel()
	first, ok := a2a.MatchTopicTemplate(a2a.GatewayStatusTopic("acme", "gw-1", "task-1"))
	if !ok {
		t.Fatal("first topic did not match")
	}
	second, ok := a2a.MatchTopicTemplate(a2a.GatewayStatusTopic("other/ns", "gw-2", "task-2"))
	if !ok {
		t.Fatal("second topic did not match")
	}
	if diff := cmp.Diff(first, second); diff != "" {
		t.Errorf("templates differ across identifiers (-first +second):\n%s", diff)
	}
}

func TestMatchTopicTemplate_UnknownTopics(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		topic string
	}{
		{"customer topic", "orders/created/eu"},
		{"wrong version", "acme/a2a/v2/gateway/status/x/y"},
		{"empty string", ""},
		{"single slash", "/"},
		{"gateway status missing task level", "acme/a2a/v1/gateway/status/gw-1"},
		{"gateway status extra level", "acme/a2a/v1/gateway/status/gw-1/task-1/extra"},
		{"gateway status empty task level", "acme/a2a/v1/gateway/status/gw-1/"},
		{"agent request missing name", "acme/a2a/v1/agent/request"},
		{"agent request extra level", "acme/a2a/v1/agent/request/agent/extra"},
		{"gateway log missing task level", "acme/sam/v1/gateway/log/gw-1"},
		{"control custom path missing", "acme/sam/v1/control/get/apps/app/"},
		{"remote tool status missing correlation", "acme/a2a/v1/sam_remote_tool/status/agent"},
		{"notify request extra level", "acme/sam/v1/notify/request/alice/extra"},
		{"marker only", "acme/sam/v1/gateway/log/"},
		{"trailing slash on static topic", "acme/sam/v1/feedback/"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := a2a.MatchTopicTemplate(tc.topic)
			if ok {
				t.Errorf("MatchTopicTemplate(%q) = %+v, true; want ok = false", tc.topic, got)
			}
			if diff := cmp.Diff(a2a.TopicTemplate{}, got); diff != "" {
				t.Errorf("MatchTopicTemplate(%q) returned non-zero template (-want +got):\n%s", tc.topic, diff)
			}
		})
	}
}

func TestMatchTopicTemplate_StatusUpdateFlagOnlyOnStreamingBuilders(t *testing.T) {
	t.Parallel()
	wantStatusUpdate := map[string]bool{
		"GatewayStatusTopic":     true,
		"PeerStatusTopic":        true,
		"GatewayLogTopic":        true,
		"GatewayStreamTaskTopic": true,
		"remotetool.StatusTopic": true,
	}
	seen := map[string]bool{}
	for _, tc := range topicCases() {
		if tc.want.StatusUpdate != wantStatusUpdate[tc.name] {
			t.Errorf("%s: StatusUpdate = %v, want %v", tc.name, tc.want.StatusUpdate, wantStatusUpdate[tc.name])
		}
		seen[tc.name] = true
		for _, namespace := range topicNamespaces {
			got, ok := a2a.MatchTopicTemplate(tc.build(namespace))
			if !ok {
				continue
			}
			if got.StatusUpdate != wantStatusUpdate[tc.name] {
				t.Errorf("%s with namespace %q: matched StatusUpdate = %v, want %v", tc.name, namespace, got.StatusUpdate, wantStatusUpdate[tc.name])
			}
		}
	}
	for name := range wantStatusUpdate {
		if !seen[name] {
			t.Errorf("status update builder %s is missing from the table", name)
		}
	}
}

func TestMatchTopicTemplate_CarriesUserDataFlagOnlyOnUserBuilders(t *testing.T) {
	t.Parallel()
	wantUserData := map[string]bool{
		"NotifyRequestTopic":  true,
		"NotifyPresenceTopic": true,
	}
	for _, tc := range topicCases() {
		if tc.want.CarriesUserData != wantUserData[tc.name] {
			t.Errorf("%s: CarriesUserData = %v, want %v", tc.name, tc.want.CarriesUserData, wantUserData[tc.name])
		}
	}
}

func TestMatchTopicTemplate_TemplatesAreLowCardinality(t *testing.T) {
	t.Parallel()
	for _, tc := range topicCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if !strings.HasPrefix(tc.want.Template, "{namespace}/") {
				t.Errorf("template %q does not start with {namespace}/", tc.want.Template)
			}
			for _, identifier := range []string{taskID, subTaskID, requestID, executionID, corrID, gatewayID, agentName, userID} {
				if strings.Contains(tc.want.Template, identifier) {
					t.Errorf("template %q contains concrete identifier %q", tc.want.Template, identifier)
				}
			}
		})
	}
}

func TestEveryTopicBuilderHasATemplate(t *testing.T) {
	t.Parallel()
	covered := map[string]bool{}
	for _, tc := range topicCases() {
		covered[tc.name] = true
	}
	var missing []string
	for _, pkg := range []struct{ dir, prefix string }{{".", ""}, {"remotetool", "remotetool."}} {
		for _, name := range singleTopicBuilders(t, pkg.dir) {
			if !covered[pkg.prefix+name] {
				missing = append(missing, pkg.prefix+name)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("topic builders without a template in MatchTopicTemplate and topicCases: %s", strings.Join(missing, ", "))
	}
}

func TestSingleTopicBuilderDiscoveryFindsKnownBuilders(t *testing.T) {
	t.Parallel()
	a2aBuilders := singleTopicBuilders(t, ".")
	for _, name := range []string{"GatewayStatusTopic", "NotifyRequestTopic", "STRStateRequestTopic"} {
		if !slices.Contains(a2aBuilders, name) {
			t.Errorf("discovery did not find %s in internal/a2a", name)
		}
	}
	for _, name := range []string{"IsGatewayLogTopic", "ValidAWEAgentsReplyTopic", "ParseControlTopic", "GatewayStatusSubscription"} {
		if slices.Contains(a2aBuilders, name) {
			t.Errorf("discovery should exclude %s", name)
		}
	}
	remoteBuilders := singleTopicBuilders(t, "remotetool")
	for _, name := range []string{"StatusTopic", "SkillInitTopic"} {
		if !slices.Contains(remoteBuilders, name) {
			t.Errorf("discovery did not find %s in internal/a2a/remotetool", name)
		}
	}
}

func singleTopicBuilders(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob %s: %v", dir, err)
	}
	var names []string
	fset := token.NewFileSet()
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			name := fn.Name.Name
			if !strings.HasSuffix(name, "Topic") || strings.HasPrefix(name, "Is") || strings.HasPrefix(name, "Valid") {
				continue
			}
			if returnsSingleString(fn) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		t.Fatalf("no topic builders found in %s", dir)
	}
	return names
}

func returnsSingleString(fn *ast.FuncDecl) bool {
	results := fn.Type.Results
	if results == nil || results.NumFields() != 1 {
		return false
	}
	ident, ok := results.List[0].Type.(*ast.Ident)
	return ok && ident.Name == "string"
}
