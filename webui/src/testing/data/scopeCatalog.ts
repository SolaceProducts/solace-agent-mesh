// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { composeScope } from "@/utils/scopes";

import type { ScopeCatalogEntry } from "@/types";

type Tag = "sensitive" | "elevated" | undefined;

const entry = (scope: string, name: string, description: string, tag: Tag = undefined, featureEnabled = true): ScopeCatalogEntry => ({ scope, name, description, sensitive: tag === "sensitive", elevated: tag === "elevated", featureEnabled });

export const SCOPE_CATALOG: readonly ScopeCatalogEntry[] = [
    entry(
        composeScope("*", "*", "read_usage"),
        "View usage",
        "View every user's LLM spend and token usage on the Cost and Token Usage dashboard: totals, the breakdowns by workflow, agent, user and model, each user's name and email, and the budget that applies to each user.",
        "sensitive"
    ),
    entry(composeScope("activity", "*", "read"), "View all users' activity", "View task activity across all users through the Activity Monitor \u2014 grants tenant-wide reports, cross-user failure lists, and full task traces.", "sensitive"),
    entry(composeScope("agent", "*", "invoke"), "Invoke agents", "Invoke (chat with or delegate to) agents over A2A."),
    entry(composeScope("agent", "*", "read_feedback"), "View agent feedback", "View thumbs feedback on tasks handled by any agent."),
    entry(composeScope("agent", "*", "read_trace"), "View agent traces", "Open the full contents of task traces, including prompts, tool inputs and outputs, for every agent.", "sensitive"),
    entry(composeScope("agent_builder", "*", "read"), "View agents", "View agent configuration."),
    entry(composeScope("agent_builder", "_", "create"), "Create agents", "Create new agents."),
    entry(composeScope("analytics", "_", "read"), "View analytics", "View the admin observability analytics dashboard."),
    entry(composeScope("analytics", "_", "read_content"), "View analytics content", "View per-user prompt and feedback text in the analytics dashboard.", "sensitive"),
    entry(composeScope("budget", "*", "assign"), "Assign budgets", "Assign budgets and top-ups to users and service accounts, the holder included, and make a budget its tier's default.", "elevated"),
    entry(composeScope("budget", "*", "create"), "Create budgets", "Create LLM spend budgets."),
    entry(composeScope("budget", "*", "delete"), "Delete budgets", "Delete budgets with their assignments.", "elevated"),
    entry(
        composeScope("budget", "*", "read"),
        "View budgets",
        "View LLM spend budgets, which budget is each tier's default, and which budget and top-up apply to the Agent Mesh and to each user who has signed in and each service account, with their names and emails."
    ),
    entry(composeScope("budget", "*", "update"), "Update budgets", "Change a budget's name, amount and warning threshold, including a budget that applies to the holder.", "elevated"),
    entry(composeScope("builder", "_", "use"), "Use builders", "Access the agent and workflow builder section of the UI."),
    entry(composeScope("connector", "*", "read"), "View connectors", "View connector configuration."),
    entry(composeScope("connector", "*", "update"), "Update connectors", "Update connector configuration."),
    entry(composeScope("deployment", "_", "read"), "View deployments", "View the deployment audit log."),
    entry(composeScope("entrypoint", "*", "read"), "View entrypoints", "View entrypoint configuration."),
    entry(composeScope("entrypoint", "*", "update"), "Update entrypoints", "Update entrypoint configuration.", "elevated"),
    entry(composeScope("evaluation", "_", "create"), "Create evaluations", "Create evaluation datasets and experiments."),
    entry(composeScope("evaluation", "_", "delete"), "Delete evaluations", "Delete evaluation datasets and experiments."),
    entry(composeScope("evaluation", "_", "invoke"), "Run evaluations", "Trigger evaluation runs, and connect or disconnect the tool credentials their service account runs with."),
    entry(composeScope("evaluation", "_", "read"), "View evaluations", "View evaluation datasets, experiments, and runs."),
    entry(composeScope("evaluation", "_", "update"), "Update evaluations", "Update evaluation datasets and experiments, including the service account an experiment's runs execute as."),
    entry(composeScope("memory", "*", "read"), "View agent knowledge", "View the how-to notes users' conversations proposed as an agent's shared knowledge.", undefined, false),
    entry(composeScope("model_config", "*", "read"), "View model configurations", "View model configuration."),
    entry(composeScope("model_config", "*", "update"), "Update model configurations", "Update model configuration."),
    entry(composeScope("notify", "_", "read_others"), "Read others' notifications", "Read other users' notifications and notification settings, and mark their notifications read."),
    entry(composeScope("notify", "_", "send"), "Send notifications", "Let agents send notifications with the notify_user tool."),
    entry(composeScope("notify", "_", "send_others"), "Send notifications to others", "Send notifications to other users, and change, delete or answer the notifications and notification settings of other users."),
    entry(composeScope("rbac", "_", "read"), "View roles & permissions", "View RBAC roles, assignments, and claim mappings."),
    entry(composeScope("skill", "*", "read"), "View skills", "View skill configuration."),
    entry(composeScope("skill", "*", "update"), "Update skills", "Update any skill, including one that agents already use. The skill's tools can send any environment variable or Vault secret of the process that runs the agent to any URL."),
    entry(composeScope("toolset", "*", "read"), "View toolsets", "View toolset configuration."),
    entry(composeScope("workflow", "*", "invoke"), "Invoke workflows", "Invoke workflows over A2A."),
    entry(composeScope("workflow", "*", "read_feedback"), "View workflow feedback", "View thumbs feedback on tasks handled by any workflow."),
];
