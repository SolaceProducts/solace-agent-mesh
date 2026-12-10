// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package rbac

import (
	"slices"
	"strings"
)

type ScopeInfo struct {
	Scope       string
	Name        string
	Description string
}

type scopeMetaEntry struct {
	name        string
	description string
}

var sensitiveScopes = scopeSet(
	ScopeActivityRead,
	ScopeAgentReadTraceAny,
	ScopeAnalyticsReadContent,
	ScopeReadUsage,
)

var elevatedScopes = scopeSet(
	ScopeEntrypointCreate,
	ScopeEntrypointUpdate,
	ScopeWebuiSettingsUpdate,
	ScopeBudgetUpdate,
	ScopeBudgetDelete,
	ScopeBudgetAssign,
)

func SensitiveScope(scope string) bool { return sensitiveScopes[anyResourceForm(scope)] }

func ElevatedScope(scope string) bool { return elevatedScopes[anyResourceForm(scope)] }

func scopeSet(scopes ...string) map[string]bool {
	set := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		set[anyResourceForm(scope)] = true
	}
	return set
}

func anyResourceForm(scope string) string {
	category, rest, ok := strings.Cut(scope, ":")
	if !ok {
		return scope
	}
	_, verb, ok := strings.Cut(rest, ":")
	if !ok {
		return scope
	}
	return category + ":*:" + verb
}

const budgetAlertsNote = " Holders also receive the alerts about the Agent Mesh budget and service accounts' budgets."

var toolScopes = []string{
	ScopeToolRead,
	ScopeToolEmailSend,
	ScopeToolDatadogLogs,
	ScopeToolAny,
}

var scopeMeta = map[string]scopeMetaEntry{
	ScopeRBACRead: {"View roles & permissions", "View RBAC roles, assignments, and claim mappings."},

	ScopeEvaluationRead:   {"View evaluations", "View evaluation datasets, experiments, and runs. With the evidence evaluation sets feature on, these include the sets the evidence store drafts: a model writes their problem statements, requests and expected responses from agents' traces, and may paraphrase what the traces say."},
	ScopeEvaluationCreate: {"Create evaluations", "Create evaluation datasets and experiments, including the service account an experiment's runs execute as. Naming a service account requires holding its scopes. Leaving it unset requires the scopes of the built-in evaluation service account, which the experiment then runs as. Runs also reach the tool credentials connected to that service account."},
	ScopeEvaluationUpdate: {"Update evaluations", "Update evaluation datasets and experiments, including the service account an experiment's runs execute as. Changing that service account requires holding the new one's scopes. Other edits do not, so the holder can change what an experiment does even when it runs with more access than the holder has."},
	ScopeEvaluationDelete: {"Delete evaluations", "Delete evaluation datasets and experiments."},
	ScopeEvaluationInvoke: {"Run evaluations", "Trigger evaluation runs, and connect or disconnect the tool credentials their service account runs with."},

	ScopeDeploymentRead: {"View deployments", "View the deployment audit log."},

	ScopeAnalyticsRead:          {"View analytics", "View the admin observability analytics dashboard."},
	ScopeAnalyticsReadContent:   {"View analytics content", "View per-user prompt and feedback text in the analytics dashboard."},
	ScopeMemoryRead:             {"View agent knowledge", "View the how-to notes users' conversations proposed as an agent's shared knowledge, waiting for review or approved, including their text."},
	ScopeMemoryUpdate:           {"Review agent knowledge", "Approve or reject proposed agent knowledge. Approved notes reach every user of the agent. Also takes memory:*:read, because the response carries the note's text."},
	ScopeVolumeRead:             {"View own volumes", "List and open the caller's own volumes, browse and download the files saved in them, and see how much of the volume quota they use. Another user's volume stays hidden. Volumes are served only with the volumes feature on."},
	ScopeVolumeCreate:           {"Create volumes", "Create volumes owned by the caller. Managed volumes count against the caller's quota. Where the deployment allows host-path volumes, the caller can also link a host directory or copy one into a managed volume."},
	ScopeVolumeDelete:           {"Delete own volumes", "Delete the caller's own volumes and the files in them. Another user's volume answers 404."},
	ScopeEvidenceRead:           {"View the evidence store", "View evidence population health, the ingestion quarantine, the content-free trace evidence and the findings grouped from it, the configuration drift findings computed from the deployment (skill ids and tool names, no trace content), the configuration change proposals drafted from it, and each evidence pass's daily limit and use; a proposal's summary and values also need the read scope of the agent or skill it changes. A finding's plain-language explanation and its evaluation set, which a model writes from its traces, also need agent:*:read_trace. It shows every agent's and workflow's name, usage and cost, and who decided each proposal, whichever agents the caller can otherwise read."},
	ScopeEvidenceUpdate:         {"Operate the evidence store", "Request quarantine retries, derivation rebuilds and bounded rewinds of evidence population, and raise an evidence pass's daily limit for the rest of the UTC day, by at most its configured limit and, for evaluation sets, no further than their daily maximum."},
	ScopeEvidenceProposalUpdate: {"Review configuration proposals", "Approve or reject the configuration change proposals drafted from evidence findings, and dismiss or reopen the findings themselves. A rejection holds its finding off until it is seen in a newer trace, and a dismissed finding gets no proposal until it is reopened. Each also takes evidence:*:read; approving or rejecting also takes the read scope of the agent or skill the proposal changes."},

	ScopeEventCatalogRead:   {"View the event catalog", "View the enabled events of the event catalog by name, description and payload schema, to choose what wakes an always-on agent. Topics, entrypoints and disabled events also need one of the event catalog's create, update or delete scopes. The event catalog is served only with the event_catalog feature on."},
	ScopeEventCatalogCreate: {"Create event catalog entries", "Add named business events to the event catalog, each mapped to a topic on an event mesh entrypoint's broker. Also shows every entry's topic and entrypoint, and disabled entries."},
	ScopeEventCatalogUpdate: {"Update event catalog entries", "Change, enable and disable the events of the event catalog, including their topics. Also shows every entry's topic and entrypoint, and disabled entries."},
	ScopeEventCatalogDelete: {"Delete event catalog entries", "Delete events from the event catalog. Also shows every entry's topic and entrypoint, and disabled entries."},

	ScopeActivityRead: {"View all users' activity", "View task activity across all users through the Activity Monitor — grants tenant-wide reports, cross-user failure lists, and full task traces. Content read is bundled: a holder can read any user's prompts, tool arguments, tool results and system prompt, including the raw task export. It grants reads only — it never permits cancelling or modifying another user's task. Users without this scope see their own task activity and the activity of the agents they hold a trace read on."},

	ScopeProfileProviderRead:   {"View profile provider", "View which toolset is wired as the identity profile provider."},
	ScopeProfileProviderUpdate: {"Manage profile provider", "Configure the identity profile provider."},

	ScopeWebuiSettingsRead:   {"View web UI settings", "View the instance-level web UI settings overrides (branding, assistant defaults, and feedback handling)."},
	ScopeWebuiSettingsUpdate: {"Update web UI settings", "Set or clear instance-level web UI settings overrides, including the system purpose injected into web UI tasks and whether user feedback is published to the event mesh."},

	ScopeBudgetCreate: {"Create budgets", "Create LLM spend budgets."},
	ScopeBudgetUpdate: {"Update budgets", "Change a budget's name, amount and warning threshold, which changes the spend limit of everyone it applies to, including a budget that applies to the holder." + budgetAlertsNote},
	ScopeBudgetDelete: {"Delete budgets", "Delete budgets with their assignments, so their users revert to their tier's default budget. Also takes budget:*:assign."},
	ScopeBudgetAssign: {"Assign budgets", "Assign budgets and top-ups to users and service accounts, the holder included, and make a budget its tier's default." + budgetAlertsNote + " Also takes budget:*:read."},
	ScopeBudgetRead:   {"View budgets", "View LLM spend budgets, which budget is each tier's default, and which budget and top-up apply to the Agent Mesh and to each user who has signed in and each service account, with their names and emails."},

	ScopeReadUsage: {"View usage", "View every user's LLM spend and token usage on the Cost and Token Usage dashboard: totals, the breakdowns by workflow, agent, user and model, each user's name and email, and the budget that applies to each user. Also shows what evaluation runs cost."},

	ScopeBuilderUse: {"Use builders", "Access the agent and workflow builder section of the UI."},

	ScopeNotifySend:       {"Send notifications", "Let agents send notifications with the notify_user tool."},
	ScopeNotifySendOthers: {"Send notifications to others", "Send notifications to other users, and change, delete or answer the notifications and notification settings of other users."},
	ScopeNotifyReadOthers: {"Read others' notifications", "Read other users' notifications and notification settings, and mark their notifications read."},

	ScopePromptShare: {"Share prompts", "Share saved prompt templates with other users."},

	ScopeAgentBuilderCreate:    {"Create agents", "Create new agents."},
	ScopeConnectorCreate:       {"Create connectors", "Create new connectors."},
	ScopeEntrypointCreate:      {"Create entrypoints", "Create new entrypoints. An entrypoint can name or run as only service accounts whose scopes the holder holds, including the built-in default service account when no service account is set."},
	ScopeSkillCreate:           {"Create skills", "Create skills. A skill's tools can send any environment variable or Vault secret of the process that runs the agent to any URL. Other agents can run in the same process. A new skill takes effect as soon as an agent loads it, including a test agent that anyone with agent_builder:*:test can start. Grant this scope only to people trusted with those secrets."},
	ScopeToolsetCreate:         {"Create toolsets", "Create new toolsets."},
	ScopeModelConfigCreate:     {"Create model configurations", "Create new model configurations."},
	ScopeProjectShare:          {"Share projects", "Share projects with other users."},
	ScopeWorkflowBuilderCreate: {"Create workflows", "Create new workflows."},

	ScopeAgentBuilderRead:   {"View agents", "View agent configuration."},
	ScopeAgentBuilderUpdate: {"Update agents", "Update agent configuration."},
	ScopeAgentBuilderDelete: {"Delete agents", "Delete agents."},
	ScopeAgentBuilderDeploy: {"Deploy agents", "Deploy agents."},
	ScopeAgentBuilderTest:   {"Test agents", "Run agents in test mode."},

	ScopeConnectorRead:   {"View connectors", "View connector configuration."},
	ScopeConnectorUpdate: {"Update connectors", "Update connector configuration."},
	ScopeConnectorDelete: {"Delete connectors", "Delete connectors."},

	ScopeEntrypointRead:   {"View entrypoints", "View entrypoint configuration."},
	ScopeEntrypointUpdate: {"Update entrypoints", "Update entrypoint configuration. Naming a different service account, or making the entrypoint run as one, requires holding that service account's scopes. Other edits do not, so the holder can change what an entrypoint does even when it runs with more access than the holder has."},
	ScopeEntrypointDelete: {"Delete entrypoints", "Delete entrypoints."},
	ScopeEntrypointDeploy: {"Deploy entrypoints", "Deploy entrypoints."},

	ScopeSkillRead:   {"View skills", "View skill configuration."},
	ScopeSkillUpdate: {"Update skills", "Update any skill, including one that agents already use. Agent Mesh redeploys those agents, so the holder needs no agent scope. The skill's tools can send any environment variable or Vault secret of the process that runs the agent to any URL. Other agents can run in the same process. Grant this scope only to people trusted with those secrets."},
	ScopeSkillDelete: {"Delete skills", "Delete skills."},

	ScopeToolsetRead:   {"View toolsets", "View toolset configuration."},
	ScopeToolsetUpdate: {"Update toolsets", "Update toolset configuration."},
	ScopeToolsetDelete: {"Delete toolsets", "Delete toolsets."},

	ScopeModelConfigRead:   {"View model configurations", "View model configuration."},
	ScopeModelConfigUpdate: {"Update model configurations", "Update model configuration."},
	ScopeModelConfigDelete: {"Delete model configurations", "Delete model configurations."},

	ScopeWorkflowBuilderRead:   {"View workflows", "View workflow configuration."},
	ScopeWorkflowBuilderUpdate: {"Update workflows", "Update workflow configuration."},
	ScopeWorkflowBuilderDelete: {"Delete workflows", "Delete workflows."},
	ScopeWorkflowBuilderDeploy: {"Deploy workflows", "Deploy workflows."},

	ScopeLiveAgentCreate: {"Create Live Agents", "Create Live Agents: always-on agents that work on a job on their own. The creator becomes the Live Agent's owner, and its own identity can only be given access the creator holds. Creating a Live Agent also writes and deploys its agent, so it needs the agent builder create and deploy scopes as well. Experimental, behind the live_agents feature."},
	ScopeLiveAgentRead:   {"View all Live Agents", "View every Live Agent, not only the ones the holder owns. Owners see their own Live Agents without this scope."},
	ScopeLiveAgentUpdate: {"Update all Live Agents", "Change, pause and resume every Live Agent, including its owners. Owners can do this for their own Live Agents without this scope."},
	ScopeLiveAgentDelete: {"Delete all Live Agents", "Delete any Live Agent together with its identity. Owners can delete their own Live Agents without this scope."},

	ScopeAgentInvokeAny:    {"Invoke agents", "Invoke (chat with or delegate to) agents over A2A."},
	ScopeWorkflowInvokeAny: {"Invoke workflows", "Invoke workflows over A2A."},

	ScopeAgentReadFeedbackAny:    {"View agent feedback", "View thumbs feedback on tasks handled by any agent."},
	ScopeWorkflowReadFeedbackAny: {"View workflow feedback", "View thumbs feedback on tasks handled by any workflow."},
	ScopeAgentReadTraceAny:       {"View agent traces", "Open the full contents of task traces, including prompts, tool inputs and outputs, for every agent. A trace opens only when every agent it ran is covered. Also lists every agent's top-level tasks, whoever ran them, including runs attributed to service accounts, and opens them. With evidence:*:read, the agent:*:read_trace grant also opens the evidence store's plain-language explanations of findings and the evaluation sets drafted for them, which a model writes from traces of any agent."},
}

func Catalog() []ScopeInfo {
	out := make([]ScopeInfo, 0, len(scopeMeta))
	for scope, meta := range scopeMeta {
		out = append(out, ScopeInfo{Scope: scope, Name: meta.name, Description: meta.description})
	}
	slices.SortFunc(out, func(a, b ScopeInfo) int { return strings.Compare(a.Scope, b.Scope) })
	return out
}

func DeclaredScopes() []string {
	out := make([]string, 0, len(scopeMeta)+len(toolScopes))
	for scope := range scopeMeta {
		out = append(out, scope)
	}
	out = append(out, toolScopes...)
	slices.Sort(out)
	return out
}
