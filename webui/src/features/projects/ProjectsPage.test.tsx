// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, test, vi } from "vitest";

import { populatedProject } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ProjectsPage } from "./ProjectsPage";

const loader = vi.hoisted(() => ({ data: {} as { projectId?: string } }));
const projectSessions = vi.hoisted(() => ({ sessions: [] as Array<{ id: string; name: string; updatedAt: string; agentId?: string }> }));
const projectList = vi.hoisted(() => ({ isFetching: false }));

vi.mock("react-router-dom", async orig => ({
    ...(await orig<typeof import("react-router-dom")>()),
    useLoaderData: () => loader.data,
}));

vi.mock("@/api/projects/hooks", async orig => ({
    ...(await orig<typeof import("@/api/projects/hooks")>()),
    useProjectSessions: () => ({ data: projectSessions.sessions, isLoading: false, error: null }),
    useFetchProjectsOnMount: () => ({ isFetching: projectList.isFetching }),
}));

describe("ProjectsPage delete", () => {
    test("tells the owner why a refused delete did not go through", async () => {
        const user = userEvent.setup();
        const addNotification = vi.fn();
        const message = "the project's saved memory could not be deleted, so the project was kept; try again";
        const deleteProject = vi.fn().mockRejectedValue(new Error(message));
        renderWithProviders(<ProjectsPage />, {
            chatContextValues: { addNotification },
            projectContextValues: { projects: [populatedProject], filteredProjects: [populatedProject], deleteProject, isLoading: false },
            userContextValues: { hasScope: () => true },
            configContextValues: { configUseAuthorization: false },
        });

        await user.click(await screen.findByRole("button", { name: /more options|actions/i }));
        await user.click(await screen.findByText("Delete"));
        const dialog = await screen.findByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Delete" }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(message, "warning"));
        expect(deleteProject).toHaveBeenCalledWith(populatedProject.id);
    });
});

describe("ProjectsPage project chats", () => {
    afterEach(() => {
        loader.data = {};
        projectSessions.sessions = [];
    });

    test("a Builder chat is a link to its Builder URL", async () => {
        loader.data = { projectId: populatedProject.id };
        projectSessions.sessions = [{ id: "b1", name: "Builder Chat", updatedAt: "2024-01-01T00:00:00Z", agentId: "Builder" }];
        renderWithProviders(<ProjectsPage />, {
            chatContextValues: { agentSessionRoutes: { Builder: "/builder" } },
            projectContextValues: { projects: [populatedProject], filteredProjects: [populatedProject], setActiveProject: vi.fn(), isLoading: false },
            userContextValues: { hasScope: () => true },
            configContextValues: { configUseAuthorization: false },
        });

        expect(await screen.findByRole("link", { name: /builder chat/i })).toHaveAttribute("href", "/builder/b1");
    });

    test("clicking a Builder test chat selects the project and hands the session to the Builder", async () => {
        const user = userEvent.setup();
        const setActiveProject = vi.fn();
        const onNavigate = vi.fn();
        window.addEventListener("agent-session-navigate", onNavigate);
        loader.data = { projectId: populatedProject.id };
        projectSessions.sessions = [{ id: "b1", name: "Builder Chat", updatedAt: "2024-01-01T00:00:00Z", agentId: "__test__tide" }];
        renderWithProviders(<ProjectsPage />, {
            chatContextValues: { agentSessionRoutes: { Builder: "/builder" } },
            projectContextValues: { projects: [populatedProject], filteredProjects: [populatedProject], setActiveProject, isLoading: false },
            userContextValues: { hasScope: () => true },
            configContextValues: { configUseAuthorization: false },
        });

        await user.click(await screen.findByRole("button", { name: /builder chat/i }));

        expect(setActiveProject).toHaveBeenCalledWith(populatedProject);
        expect(onNavigate).toHaveBeenCalledTimes(1);
        expect((onNavigate.mock.calls[0][0] as CustomEvent).detail).toEqual({ sessionId: "b1", route: "/builder", agentId: "__test__tide" });
        window.removeEventListener("agent-session-navigate", onNavigate);
    });
});

describe("ProjectsPage project link", () => {
    afterEach(() => {
        loader.data = {};
        projectList.isFetching = false;
    });

    const renderLinkedProject = (isLoading = false, error: string | null = null) =>
        renderWithProviders(<ProjectsPage />, {
            projectContextValues: { projects: [populatedProject], filteredProjects: [populatedProject], isLoading, error },
            userContextValues: { hasScope: () => true },
            configContextValues: { configUseAuthorization: false },
        });

    test("says a linked project is unavailable when the user cannot see it", async () => {
        loader.data = { projectId: "not-shared-with-me" };
        renderLinkedProject();

        expect(await screen.findByRole("heading", { name: "Project not found" })).toBeInTheDocument();
        expect(screen.getByText("The project either doesn’t exist or you don’t have permission to access it.")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Go to Projects" })).toBeInTheDocument();
    });

    test("opens a linked project the user can see", async () => {
        loader.data = { projectId: populatedProject.id };
        renderLinkedProject();

        expect((await screen.findAllByText(populatedProject.name)).length).toBeGreaterThan(0);
        expect(screen.queryByRole("heading", { name: "Project not found" })).toBeNull();
    });

    test("waits for the project list before saying a linked project is unavailable", () => {
        loader.data = { projectId: "not-shared-with-me" };
        renderLinkedProject(true);

        expect(screen.queryByRole("heading", { name: "Project not found" })).toBeNull();
    });

    test("waits for a refresh of the project list, as after creating or importing a project", () => {
        loader.data = { projectId: "just-created" };
        projectList.isFetching = true;
        renderLinkedProject();

        expect(screen.queryByRole("heading", { name: "Project not found" })).toBeNull();
    });

    test("does not say a linked project is unavailable when the project list failed to load", () => {
        loader.data = { projectId: "not-shared-with-me" };
        renderLinkedProject(false, "Could not load projects.");

        expect(screen.queryByRole("heading", { name: "Project not found" })).toBeNull();
    });
});
