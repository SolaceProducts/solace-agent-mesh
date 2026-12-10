// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactElement, useState } from "react";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import { rbacHandlers } from "@/testing/msw/rbacHandlers";

import { DEMO_AGENTS, DEMO_WORKFLOWS } from "./fixtures";
import { ScopeBundleEditor } from "./ScopeBundleEditor";

function Harness({ initial = [], saved, onChange }: { initial?: string[]; saved?: string[]; onChange?: (scopes: string[]) => void }) {
    const [value, setValue] = useState<string[]>(initial);
    return (
        <ScopeBundleEditor
            value={value}
            onChange={next => {
                setValue(next);
                onChange?.(next);
            }}
            savedScopes={saved}
            agents={DEMO_AGENTS}
            workflows={DEMO_WORKFLOWS}
        />
    );
}

const agentScope = (id: string) => `agent:${id}:invoke`;
const workflowScope = (id: string) => `workflow:${id}:invoke`;

describe("ScopeBundleEditor — Access tab", () => {
    test("opens on the Access tab by default", async () => {
        renderWithProviders(<Harness />);

        expect(await screen.findByText("Agents (0)")).toBeInTheDocument();
        expect(screen.getByText("Workflows (0)")).toBeInTheDocument();
    });

    test("adds and removes an individual agent", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        const agent = DEMO_AGENTS[0];
        renderWithProviders(<Harness onChange={onChange} />);

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText(agent.name));

        expect(screen.getByText("Agents (1)")).toBeInTheDocument();
        expect(onChange).toHaveBeenLastCalledWith(expect.arrayContaining([agentScope(agent.id)]));

        await user.click(screen.getByRole("button", { name: "Remove" }));
        expect(screen.getByText("Agents (0)")).toBeInTheDocument();
    });

    test("All Agents with no individuals grants the wildcard without confirmation", async () => {
        const user = userEvent.setup();
        renderWithProviders(<Harness />);

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));

        expect(screen.getByText("Agents (All)")).toBeInTheDocument();
        expect(screen.queryByTestId("dialogConfirmButton")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Add Agent/ })).not.toBeInTheDocument();
    });

    test("All Agents replaces individual agents but keeps workflows", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        const agent = DEMO_AGENTS[0];
        const workflow = DEMO_WORKFLOWS[0];
        renderWithProviders(<Harness onChange={onChange} />);

        await user.click(screen.getByRole("button", { name: /Add Workflow/ }));
        await user.click(await screen.findByText(workflow.name));

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText(agent.name));

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));
        await user.click(await screen.findByTestId("dialogConfirmButton"));

        const last = onChange.mock.lastCall?.[0] as string[];
        expect(last).toContain("agent:*:invoke");
        expect(last).not.toContain(agentScope(agent.id));
        expect(last).toContain(workflowScope(workflow.id));
    });

    test("cancelling All Agents keeps the individual agent", async () => {
        const user = userEvent.setup();
        const agent = DEMO_AGENTS[0];
        renderWithProviders(<Harness />);

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText(agent.name));
        expect(screen.getByText("Agents (1)")).toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));
        const dialog = await screen.findByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

        expect(screen.getByText("Agents (1)")).toBeInTheDocument();
        expect(screen.queryByText("Agents (All)")).not.toBeInTheDocument();
    });

    test("a role carrying the wildcard invoke grants shows removable All rows and no info banner", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        renderWithProviders(<Harness initial={["agent_builder:*:*", "agent:*:invoke", "workflow:*:invoke", "connector:*:read"]} onChange={onChange} />);

        expect(screen.getByText("Agents (All)")).toBeInTheDocument();
        expect(screen.getByText("Workflows (All)")).toBeInTheDocument();

        const removeButtons = screen.getAllByRole("button", { name: "Remove" });
        expect(removeButtons).toHaveLength(2);
        await user.click(removeButtons[0]);
        expect(onChange.mock.lastCall?.[0]).not.toContain("agent:*:invoke");
    });
});

const FLAG_ON = { feedback_management: true };
const fbScope = (kind: "agent" | "workflow", id: string) => (id === "*" ? `${kind}:*:read_feedback` : `${kind}:${id}:read_feedback`);
const trScope = (id: string) => (id === "*" ? "agent:*:read_trace" : `agent:${id}:read_trace`);

describe("ScopeBundleEditor — Access tab, feedback_management on", () => {
    test("All Agents with no individuals grants the wildcard without confirmation, and hides Add", async () => {
        const user = userEvent.setup();
        renderWithProviders(<Harness />, { featureFlags: FLAG_ON });

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));

        expect(screen.getByText("All Agents")).toBeInTheDocument();
        expect(screen.queryByTestId("dialogConfirmButton")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Add Agent/ })).not.toBeInTheDocument();
    });

    test("All Agents replaces a specific agent's grants, including feedback and traces, after confirmation", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        const agent = DEMO_AGENTS[0];
        renderWithProviders(<Harness initial={[agentScope(agent.id), fbScope("agent", agent.id), trScope(agent.id)]} onChange={onChange} />, { featureFlags: FLAG_ON });

        expect(screen.getByText("Agents (1)")).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));
        await user.click(await screen.findByTestId("dialogConfirmButton"));

        const last = onChange.mock.lastCall?.[0] as string[];
        expect(last).toEqual(["agent:*:invoke"]);
        expect(screen.getByText("All Agents")).toBeInTheDocument();
        expect(screen.queryByText(agent.name)).not.toBeInTheDocument();
    });

    test("cancelling the All Agents replace keeps the individual agent and its grants", async () => {
        const user = userEvent.setup();
        const agent = DEMO_AGENTS[0];
        renderWithProviders(<Harness initial={[agentScope(agent.id), fbScope("agent", agent.id)]} />, { featureFlags: FLAG_ON });

        await user.click(screen.getByRole("button", { name: /Add Agent/ }));
        await user.click(await screen.findByText("All Agents"));
        const dialog = await screen.findByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

        expect(screen.getByText("Agents (1)")).toBeInTheDocument();
        expect(screen.queryByText("All Agents")).not.toBeInTheDocument();
        expect(screen.getByRole("checkbox", { name: /Can view feedback$/ })).toBeChecked();
    });

    test("traces and feedback are granted and revoked independently", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        const agent = DEMO_AGENTS[0];
        renderWithProviders(<Harness initial={[agentScope(agent.id)]} onChange={onChange} />, { featureFlags: FLAG_ON });

        expect(screen.getByRole("checkbox", { name: /Can view activities$/ })).toBeEnabled();
        await user.click(screen.getByRole("checkbox", { name: /Can view activities$/ }));
        expect(onChange.mock.lastCall?.[0]).toEqual([agentScope(agent.id), trScope(agent.id)]);

        await user.click(screen.getByRole("checkbox", { name: /Can view feedback$/ }));
        expect(onChange.mock.lastCall?.[0]).toEqual([agentScope(agent.id), trScope(agent.id), fbScope("agent", agent.id)]);

        await user.click(screen.getByRole("checkbox", { name: /Can view feedback$/ }));
        expect(onChange.mock.lastCall?.[0]).toEqual([agentScope(agent.id), trScope(agent.id)]);
        expect(screen.getByRole("checkbox", { name: /Can view activities$/ })).toBeChecked();
    });

    test("ticking feedback on All Agents leaves All Workflows untouched and unrendered", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        renderWithProviders(<Harness initial={["agent:*:invoke"]} onChange={onChange} />, { featureFlags: FLAG_ON });
        await user.click(screen.getByRole("checkbox", { name: /Can view feedback$/ }));
        expect(onChange.mock.lastCall?.[0]).toEqual(["agent:*:invoke", "agent:*:read_feedback"]);
        expect(screen.queryByText("All Workflows")).not.toBeInTheDocument();
    });

    test("removing All Agents leaves All Workflows and its feedback grant intact", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        renderWithProviders(<Harness initial={["agent:*:invoke", "agent:*:read_feedback", "workflow:*:invoke", "workflow:*:read_feedback"]} onChange={onChange} />, { featureFlags: FLAG_ON });

        const removes = screen.getAllByRole("button", { name: "Remove" });
        expect(removes).toHaveLength(2);
        await user.click(removes[0]);

        expect(onChange.mock.lastCall?.[0]).toEqual(["workflow:*:invoke", "workflow:*:read_feedback"]);
        expect(screen.queryByText("All Agents")).not.toBeInTheDocument();
        expect(screen.getByText("All Workflows")).toBeInTheDocument();
        expect(screen.getByRole("checkbox", { name: /Can view feedback$/ })).toBeChecked();
    });

    test("a role with only a feedback grant still shows its card", () => {
        const agent = DEMO_AGENTS[1];
        renderWithProviders(<Harness initial={[fbScope("agent", agent.id)]} />, { featureFlags: FLAG_ON });
        expect(screen.getByText("Agents (1)")).toBeInTheDocument();
        expect(screen.getByText(agent.name)).toBeInTheDocument();
        expect(screen.getByRole("checkbox", { name: /Can view feedback$/ })).toBeChecked();
    });

    test("a feedback-only wildcard renders All Agents only, and removing it yields no scopes", async () => {
        const user = userEvent.setup();
        const onChange = vi.fn();
        renderWithProviders(<Harness initial={["agent:*:read_feedback"]} onChange={onChange} />, { featureFlags: FLAG_ON });

        expect(screen.getByText("All Agents")).toBeInTheDocument();
        expect(screen.queryByText("All Workflows")).not.toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Remove" }));

        expect(onChange.mock.lastCall?.[0]).toEqual([]);
        expect(screen.queryByText("All Agents")).not.toBeInTheDocument();
    });

    test("a workflow card has no traces checkbox", () => {
        const wf = DEMO_WORKFLOWS[0];
        renderWithProviders(<Harness initial={[workflowScope(wf.id)]} />, { featureFlags: FLAG_ON });
        expect(screen.getByRole("checkbox", { name: /Can view feedback$/ })).toBeInTheDocument();
        expect(screen.queryByRole("checkbox", { name: /Can view activities$/ })).not.toBeInTheDocument();
    });

    test("disabled disables every control", () => {
        renderWithProviders(<ScopeBundleEditor value={["agent:*:invoke", "agent:*:read_feedback"]} onChange={() => {}} agents={DEMO_AGENTS} workflows={DEMO_WORKFLOWS} disabled />, { featureFlags: FLAG_ON });
        for (const box of screen.getAllByRole("checkbox")) expect(box).toBeDisabled();
        expect(screen.queryByRole("button", { name: "Remove" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Add Agent/ })).not.toBeInTheDocument();
    });
});

describe("ScopeBundleEditor — Scopes tab", () => {
    const server = setupServer(...rbacHandlers);
    beforeAll(() => server.listen());
    afterEach(() => server.resetHandlers());
    afterAll(() => server.close());

    const EDIT_ON = { service_accounts: true };
    const render = (ui: ReactElement, featureFlags: Record<string, boolean> = EDIT_ON) => renderWithProviders(ui, { featureFlags, isolateQueryClient: true });
    const openScopes = () => userEvent.click(screen.getByRole("tab", { name: "Scopes" }));
    const scopeField = () => screen.getByRole("combobox", { name: "Scope to add" });
    const addScope = (scope: string) => userEvent.type(scopeField(), `${scope}{Enter}`);
    const group = (name: RegExp) => within(screen.getByRole("region", { name }));

    test("with service_accounts off lists the scopes with no way to change them", async () => {
        render(<Harness initial={["connector:*:read"]} />, {});
        await openScopes();

        expect(screen.getByText("connector:*:read")).toBeInTheDocument();
        expect(screen.queryByRole("combobox", { name: "Scope to add" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Remove connector:*:read" })).not.toBeInTheDocument();
    });

    test("marks sensitive and elevated scopes and notes one that isn't built in", async () => {
        render(<Harness initial={["activity:*:read", "budget:*:update", "conector:*:read"]} />);
        await openScopes();

        expect(await screen.findByText("Sensitive")).toBeInTheDocument();
        expect(screen.getByText("Elevated")).toBeInTheDocument();
        expect(screen.getByText("Unknown")).toBeInTheDocument();
        expect(screen.getByRole("note")).toHaveTextContent(/^Add and remove scopes with care\./);
    });

    test("says so when the scope catalog fails to load, instead of silently dropping the Sensitive marks, and Retry loads it", async () => {
        server.use(http.get("*/api/v2/platform/rbac/scopes", () => HttpResponse.json({ message: "Service unavailable" }, { status: 500 }), { once: true }));
        render(<Harness initial={["activity:*:read"]} />);
        await openScopes();

        expect(await screen.findByText("Scope descriptions couldn't be loaded, so scopes aren't explained or marked as sensitive, elevated, unknown, or turned off.")).toBeInTheDocument();
        expect(screen.queryByText("Sensitive")).not.toBeInTheDocument();

        await userEvent.click(screen.getByRole("button", { name: "Retry" }));
        expect(await screen.findByText("Sensitive")).toBeInTheDocument();
        expect(screen.queryByText(/couldn't be loaded/)).not.toBeInTheDocument();
    });

    test("with feedback grants on, an agent's invoke scope stays while it has trace access, and typing a trace scope adds its invoke scope", async () => {
        const [held, typed] = DEMO_AGENTS;
        const onChange = vi.fn();
        const saved = [agentScope(held.id), `agent:${held.id}:read_trace`];
        render(<Harness initial={saved} saved={saved} onChange={onChange} />, { ...EDIT_ON, feedback_management: true });
        await openScopes();

        expect(screen.queryByRole("button", { name: `Remove ${agentScope(held.id)}` })).not.toBeInTheDocument();
        expect(screen.getByText("Always Granted")).toBeInTheDocument();
        await userEvent.click(screen.getByRole("button", { name: `Remove agent:${held.id}:read_trace` }));
        expect(screen.getByRole("button", { name: `Remove ${agentScope(held.id)}` })).toBeInTheDocument();

        await addScope(`agent:${typed.id}:read_trace`);
        expect(onChange).toHaveBeenLastCalledWith([agentScope(held.id), `agent:${typed.id}:read_trace`, agentScope(typed.id)]);
        expect(screen.getAllByText("To Be Added")).toHaveLength(2);
    });

    test("with feedback grants on, removing agent:*:invoke marks the per-agent invoke scope a trace grant still needs To Be Added", async () => {
        const [held] = DEMO_AGENTS;
        const onChange = vi.fn();
        const saved = ["agent:*:invoke", `agent:${held.id}:read_trace`];
        render(<Harness initial={saved} saved={saved} onChange={onChange} />, { ...EDIT_ON, feedback_management: true });
        await openScopes();

        await userEvent.click(screen.getByRole("button", { name: "Remove agent:*:invoke" }));
        expect(onChange).toHaveBeenLastCalledWith([`agent:${held.id}:read_trace`, agentScope(held.id)]);
        expect(screen.getByText("To Be Removed")).toBeInTheDocument();
        expect(screen.getByText("To Be Added")).toBeInTheDocument();
        expect(screen.getByText("Always Granted")).toBeInTheDocument();
    });

    test("a removed scope stays listed To Be Removed across a tab switch, and Undo restores it", async () => {
        const onChange = vi.fn();
        const saved = ["connector:*:read", "deployment:_:read"];
        render(<Harness initial={saved} saved={saved} onChange={onChange} />);
        await openScopes();

        await userEvent.click(screen.getByRole("button", { name: "Remove connector:*:read" }));
        expect(onChange).toHaveBeenLastCalledWith(["deployment:_:read"]);
        expect(screen.getByRole("button", { name: "Undo removing connector:*:read" })).toHaveFocus();

        await userEvent.click(screen.getByRole("tab", { name: "Access" }));
        await openScopes();
        expect(screen.getByText("To Be Removed")).toBeInTheDocument();

        await userEvent.click(screen.getByRole("button", { name: "Undo removing connector:*:read" }));
        expect(onChange).toHaveBeenLastCalledWith(["deployment:_:read", "connector:*:read"]);
        expect(screen.queryByText("To Be Removed")).not.toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Remove connector:*:read" })).toHaveFocus();
    });

    test("a typed scope is added as To Be Added, and typing a removed scope's other spelling restores it", async () => {
        const onChange = vi.fn();
        render(<Harness initial={["deployment:_:read"]} saved={["deployment:_:read"]} onChange={onChange} />);
        await openScopes();
        expect(scopeField()).toHaveAccessibleDescription(/then press Enter\.$/);

        await addScope("notify:send");
        expect(scopeField()).toHaveAccessibleDescription("Invalid format. Enter a scope using the format: category:resource:verb");
        expect(screen.queryByText(/then press Enter/)).not.toBeInTheDocument();
        expect(onChange).not.toHaveBeenCalled();

        await userEvent.clear(scopeField());
        await addScope("notify:*:send");
        expect(onChange).toHaveBeenLastCalledWith(["deployment:_:read", "notify:*:send"]);
        expect(screen.getByText("To Be Added")).toBeInTheDocument();
        expect(scopeField()).toHaveFocus();

        await userEvent.click(screen.getByRole("button", { name: "Remove deployment:_:read" }));
        await addScope("deployment:*:read");
        expect(onChange).toHaveBeenLastCalledWith(["notify:*:send", "deployment:_:read"]);
        expect(screen.queryByText("To Be Removed")).not.toBeInTheDocument();
        expect(screen.getAllByText("To Be Added")).toHaveLength(1);
    });

    test("marks only what differs from the saved role, whichever tab made the change", async () => {
        const [kept, added] = DEMO_AGENTS;
        const saved = [agentScope(kept.id), "connector:*:read"];
        render(<Harness initial={saved} saved={saved} />);

        await userEvent.click(screen.getByRole("button", { name: "Remove" }));
        await userEvent.click(screen.getByRole("button", { name: /Add Agent/ }));
        await userEvent.click(await screen.findByText(added.name));
        await openScopes();

        expect(screen.getByRole("button", { name: `Undo removing ${agentScope(kept.id)}` })).toBeInTheDocument();
        expect(screen.getByText("To Be Added")).toBeInTheDocument();

        await userEvent.click(screen.getByRole("button", { name: `Remove ${agentScope(added.id)}` }));
        expect(screen.queryByText(agentScope(added.id))).not.toBeInTheDocument();
        expect(screen.getByRole("button", { name: `Undo removing ${agentScope(kept.id)}` })).toHaveFocus();
        expect(screen.queryByText("To Be Added")).not.toBeInTheDocument();
        expect(screen.getAllByText("To Be Removed")).toHaveLength(1);
    });

    test("creating a role marks nothing, and typed scopes lead the list newest first", async () => {
        render(<Harness initial={["deployment:_:read", "agent_builder:*:read"]} />);

        await userEvent.click(screen.getByRole("button", { name: /Add Agent/ }));
        await userEvent.click(await screen.findByText(DEMO_AGENTS[0].name));
        await openScopes();
        await addScope("notify:*:send");
        await addScope("budget:*:read");

        const order = ["budget:*:read", "notify:*:send", "agent_builder:*:read", "deployment:_:read"];
        const rows = group(/^Other Scopes/)
            .getAllByRole("row")
            .map(row => order.find(scope => within(row).queryByText(scope)));
        expect(rows).toEqual(order);
        expect(group(/^Agent and Workflow Access/).getByText(agentScope(DEMO_AGENTS[0].id))).toBeInTheDocument();
        expect(screen.queryByText("To Be Added")).not.toBeInTheDocument();
    });

    test("Enter in the scope field adds the scope without submitting the role form", async () => {
        const onSubmit = vi.fn((event: { preventDefault: () => void }) => event.preventDefault());
        const onChange = vi.fn();
        render(
            <form onSubmit={onSubmit}>
                <Harness onChange={onChange} />
            </form>
        );
        await openScopes();

        await addScope("notify:*:send");

        expect(onChange).toHaveBeenLastCalledWith(["notify:*:send"]);
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("suggests catalog scopes as you type, but Enter adds what was typed unless a suggestion is highlighted", async () => {
        const onChange = vi.fn();
        render(<Harness initial={["evaluation:_:read"]} onChange={onChange} />);
        await openScopes();

        await userEvent.type(scopeField(), "evaluation:*:");
        const suggestions = within(await screen.findByRole("listbox", { name: "Matching scopes" }));
        expect(suggestions.queryByRole("option", { name: /evaluation:_:read/ })).not.toBeInTheDocument();
        expect(suggestions.getByRole("option", { name: /evaluation:_:create/ })).toBeInTheDocument();

        await userEvent.type(scopeField(), "custom{Enter}");
        expect(onChange).toHaveBeenLastCalledWith(["evaluation:_:read", "evaluation:*:custom"]);

        await userEvent.type(scopeField(), "evaluation:*:{ArrowDown}{Enter}");
        expect(onChange).toHaveBeenLastCalledWith(["evaluation:_:read", "evaluation:*:custom", "evaluation:_:create"]);

        await userEvent.type(scopeField(), "evaluation");
        await screen.findByRole("listbox", { name: "Matching scopes" });
        await userEvent.keyboard("{Escape}");
        expect(screen.queryByRole("listbox", { name: "Matching scopes" })).not.toBeInTheDocument();
        await userEvent.keyboard("{ArrowDown}");
        expect(await screen.findByRole("listbox", { name: "Matching scopes" })).toBeInTheDocument();
        expect(scopeField()).toHaveAttribute("aria-activedescendant");

        await userEvent.clear(scopeField());
        await userEvent.type(scopeField(), "evaluation:*:del");
        await userEvent.click(await screen.findByRole("option", { name: /evaluation:_:delete/ }));
        expect(onChange).toHaveBeenLastCalledWith(["evaluation:_:read", "evaluation:*:custom", "evaluation:_:create", "evaluation:_:delete"]);
    });

    test("read-only offers neither the scope field nor Remove", async () => {
        render(<ScopeBundleEditor value={["connector:*:read"]} onChange={() => {}} disabled />);
        await openScopes();

        expect(await screen.findByText("View connector configuration.")).toBeInTheDocument();
        expect(screen.queryByRole("combobox", { name: "Scope to add" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /^Remove/ })).not.toBeInTheDocument();
        expect(screen.queryByRole("alert")).not.toBeInTheDocument();
        expect(screen.queryByRole("note")).not.toBeInTheDocument();
        expect(screen.getByRole("link", { name: /Learn more about available scopes/ })).toBeInTheDocument();
    });
});
