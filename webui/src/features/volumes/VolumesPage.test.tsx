// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { VolumesPage } from "./VolumesPage";

const { mockNavigate, mockGet, mockPost, mockDelete } = vi.hoisted(() => ({ mockNavigate: vi.fn(), mockGet: vi.fn(), mockPost: vi.fn(), mockDelete: vi.fn() }));

vi.mock("react-router-dom", async orig => ({
    ...(await orig<typeof import("react-router-dom")>()),
    useNavigate: () => mockNavigate,
}));

vi.mock("@/api/client", () => ({
    api: {
        webui: {
            get: (...args: unknown[]) => mockGet(...args),
            post: (...args: unknown[]) => mockPost(...args),
            delete: (...args: unknown[]) => mockDelete(...args),
        },
    },
}));

const LIST_URL = "/api/v1/volumes?pageNumber=1&pageSize=100";
const USAGE_URL = "/api/v1/user/volumes/usage";

const page = <T,>(data: T[]) => ({ data, meta: { pagination: { pageNumber: 1, pageSize: 100, totalPages: 1, count: data.length, nextPage: null } } });

const httpError = (status: number, message = "request failed") => Object.assign(new Error(message), { status });

const notes = {
    id: "0199a000-0000-7000-8000-000000000001",
    name: "research-notes",
    description: "Notes for the quarterly report",
    userId: "user-1",
    createdBy: "user-1",
    updatedBy: "user-1",
    creatorType: "human",
    creatorName: "user-1",
    createdAt: "2026-11-20T10:00:00.000000+00:00",
    updatedAt: "2026-11-20T10:00:00.000000+00:00",
    lastAccess: "2026-11-21T10:00:00.000000+00:00",
    sizeBytes: 2048,
    writeLock: null,
    kind: "managed",
    browsable: true,
};
const busy = { ...notes, id: "0199a000-0000-7000-8000-000000000002", name: "build-cache", description: "", writeLock: { holder: "task-1", acquiredAt: "2026-11-21T10:00:00.000000+00:00", maxExpiry: "2026-11-21T11:00:00.000000+00:00" } };
const linked = { ...notes, id: "0199a000-0000-7000-8000-000000000003", name: "shared-drive", description: "", sizeBytes: 0, kind: "linked", linkedPath: "/Users/me/shared", browsable: false };
const usage = { usedBytes: 2048, limitBytes: 1048576, volumeCount: 2, managedCount: 2, linkedCount: 0, hostPathsAllowed: false, linkedVolumesAllowed: false };

function serve({ list = page([notes, busy]) as unknown, usageBody = usage as unknown, listError, usageError }: { list?: unknown; usageBody?: unknown; listError?: Error; usageError?: Error } = {}) {
    mockGet.mockImplementation((url: string) => {
        if (url === LIST_URL) return listError ? Promise.reject(listError) : Promise.resolve(list);
        if (url === USAGE_URL) return usageError ? Promise.reject(usageError) : Promise.resolve(usageBody);
        return Promise.resolve({});
    });
}

beforeEach(() => {
    serve();
    mockPost.mockResolvedValue(notes);
    mockDelete.mockResolvedValue(undefined);
});

afterEach(() => vi.clearAllMocks());

const render = (volumes = true, volumesPage = true) => renderWithProviders(<VolumesPage />, { featureFlags: { volumes, volumes_page: volumesPage }, configContextValues: {} });

describe("VolumesPage", () => {
    it("lists the user's volumes with their storage use", async () => {
        render();

        expect(await screen.findByText("research-notes")).toBeInTheDocument();
        expect(screen.getByText("Notes for the quarterly report")).toBeInTheDocument();
        expect(screen.getByText("build-cache")).toBeInTheDocument();
        expect(screen.getByText("In use")).toBeInTheDocument();
        expect(await screen.findByText(/2 KB of 1 MB used · 2 volumes/)).toBeInTheDocument();
        expect(mockNavigate).not.toHaveBeenCalled();
    });

    it("says there is no storage limit when the quota is zero", async () => {
        serve({ usageBody: { ...usage, limitBytes: 0, volumeCount: 1 } });
        render();

        expect(await screen.findByText(/2 KB used, no storage limit · 1 volume$/)).toBeInTheDocument();
    });

    it("says storage use is unavailable when the usage call fails", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            serve({ usageError: httpError(500) });
            render();
            await screen.findByText("research-notes");

            await act(async () => {
                await vi.advanceTimersByTimeAsync(3000);
            });
            expect(await screen.findByText("Storage use is not available right now.")).toBeInTheDocument();
        } finally {
            vi.useRealTimers();
        }
    });

    it("offers browsing only for a volume whose files can be browsed", async () => {
        const user = userEvent.setup();
        const filesystemKept = { ...notes, id: "0199a000-0000-7000-8000-000000000004", name: "scratch", browsable: false };
        serve({ list: page([notes, linked, filesystemKept]) });
        render();
        await screen.findByText("research-notes");

        expect(screen.queryByRole("button", { name: "Browse files in shared-drive" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Browse files in scratch" })).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Browse files in research-notes" }));

        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByText("Files in research-notes")).toBeInTheDocument();
        await waitFor(() => expect(mockGet).toHaveBeenCalledWith(`/api/v1/volumes/${notes.id}/files?pageNumber=1&pageSize=100`, { signal: expect.any(AbortSignal) }));

        await user.keyboard("{Escape}");
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("invites the user to create a first volume when there are none", async () => {
        serve({ list: page([]) });
        render();

        expect(await screen.findByText("No volumes yet")).toBeInTheDocument();
    });

    it("opens the create dialog from the empty state", async () => {
        const user = userEvent.setup();
        serve({ list: page([]) });
        render();

        const empty = await screen.findByTestId("emptyVolumes");
        await user.click(within(empty).getByRole("button", { name: "Create volume" }));

        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
    });

    it("keeps the loaded list when a refresh fails", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        serve({ listError: httpError(403) });
        await user.click(screen.getByTitle("Refresh volumes"));

        await waitFor(() => expect(mockGet.mock.calls.filter(([url]) => url === LIST_URL)).toHaveLength(2));
        await waitFor(() => expect(screen.getByTitle("Refresh volumes")).toBeEnabled());
        expect(screen.getByText("research-notes")).toBeInTheDocument();
        expect(screen.queryByText("You don't have access to volumes")).not.toBeInTheDocument();
    });

    it("explains that volumes are not set up when the API is not routed", async () => {
        serve({ listError: httpError(404) });
        render();

        expect(await screen.findByText("Volumes aren't set up on this deployment")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
        expect(screen.getByTestId("createVolumeButton")).toBeDisabled();
        expect(mockGet).toHaveBeenCalledTimes(1);
    });

    it("explains a missing permission without offering a retry", async () => {
        serve({ listError: httpError(403) });
        render();

        expect(await screen.findByText("You don't have access to volumes")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    });

    it("reports a volume store outage and loads again on retry", async () => {
        vi.useFakeTimers({ shouldAdvanceTime: true });
        try {
            const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
            serve({ listError: httpError(503) });
            render();

            await act(async () => {
                await vi.advanceTimersByTimeAsync(3000);
            });
            expect(await screen.findByText("The volume store isn't responding")).toBeInTheDocument();

            serve();
            await user.click(screen.getByRole("button", { name: "Try again" }));

            expect(await screen.findByText("research-notes")).toBeInTheDocument();
        } finally {
            vi.useRealTimers();
        }
    });

    it("creates a volume from the dialog and closes it", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "scratch");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        await waitFor(() => expect(mockPost).toHaveBeenCalledWith("/api/v1/volumes", { name: "scratch", description: undefined }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("offers only an empty volume when the deployment does not allow host paths", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        await screen.findByText(/2 KB of 1 MB used/);

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByRole("textbox", { name: /^Name/ })).toBeInTheDocument();

        expect(within(dialog).queryByRole("combobox", { name: "Start from" })).not.toBeInTheDocument();
        expect(within(dialog).queryByRole("textbox", { name: /^Folder path/ })).not.toBeInTheDocument();
    });

    it.each([
        { option: "Copy a folder", sent: { copyFromPath: "/Users/me/reports" } },
        { option: "Link a folder", sent: { linkedPath: "/Users/me/reports" } },
    ])("creates a volume from a folder with $option when host paths are allowed", async ({ option, sent }) => {
        const user = userEvent.setup();
        serve({ usageBody: { ...usage, hostPathsAllowed: true, linkedVolumesAllowed: true } });
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "reports");
        await user.click(await within(dialog).findByRole("combobox", { name: "Start from" }));
        await user.click(await screen.findByRole("option", { name: option }));
        await user.type(within(dialog).getByRole("textbox", { name: /^Folder path/ }), "/Users/me/reports");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        await waitFor(() => expect(mockPost).toHaveBeenCalledWith("/api/v1/volumes", { name: "reports", description: undefined, ...sent }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("offers copying but not linking a folder when linked volumes are not allowed", async () => {
        const user = userEvent.setup();
        serve({ usageBody: { ...usage, hostPathsAllowed: true } });
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(await within(dialog).findByRole("combobox", { name: "Start from" }));

        expect(await screen.findByRole("option", { name: "Copy a folder" })).toBeInTheDocument();
        expect(screen.queryByRole("option", { name: "Link a folder" })).not.toBeInTheDocument();
    });

    it("asks for a full folder path before linking a folder", async () => {
        const user = userEvent.setup();
        serve({ usageBody: { ...usage, hostPathsAllowed: true, linkedVolumesAllowed: true } });
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "reports");
        await user.click(await within(dialog).findByRole("combobox", { name: "Start from" }));
        await user.click(await screen.findByRole("option", { name: "Link a folder" }));
        await user.type(within(dialog).getByRole("textbox", { name: /^Folder path/ }), "me/reports");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        expect(await within(dialog).findByText(/Enter a full path that starts at the top of the drive/)).toBeInTheDocument();
        expect(mockPost).not.toHaveBeenCalled();
    });

    it.each([
        { option: "Copy a folder", field: "copyFromPath", detail: "must be an absolute path to an existing directory that is not a symlink" },
        { option: "Link a folder", field: "linkedPath", detail: "is not supported when volumes are kept in object storage" },
    ])("shows the server's refusal of $field on the folder path field", async ({ option, field, detail }) => {
        const user = userEvent.setup();
        serve({ usageBody: { ...usage, hostPathsAllowed: true, linkedVolumesAllowed: true } });
        mockPost.mockRejectedValue(Object.assign(httpError(400, "The volume options are not valid."), { validationDetails: { [field]: [detail] } }));
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "reports");
        await user.click(await within(dialog).findByRole("combobox", { name: "Start from" }));
        await user.click(await screen.findByRole("option", { name: option }));
        await user.type(within(dialog).getByRole("textbox", { name: /^Folder path/ }), "/Users/me/reports");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        expect(await within(dialog).findByText(detail)).toBeInTheDocument();
        expect(within(dialog).getByRole("textbox", { name: /^Folder path/ })).toHaveAttribute("aria-invalid", "true");
        expect(within(dialog).queryByTestId("form-error-banner")).not.toBeInTheDocument();
    });

    it("closes the create dialog on cancel without creating a volume", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        expect(mockPost).not.toHaveBeenCalled();
    });

    it("asks for a name before creating a volume", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        expect(await within(dialog).findByText("Give the volume a name.")).toBeInTheDocument();
        expect(mockPost).not.toHaveBeenCalled();
    });

    it("tells the user their quota is full when create returns 413", async () => {
        const user = userEvent.setup();
        mockPost.mockRejectedValue(httpError(413, "quota exceeded"));
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByTestId("createVolumeButton"));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "scratch");
        await user.click(within(dialog).getByRole("button", { name: "Create" }));

        expect(await within(dialog).findByText(/used your whole volume storage quota/)).toBeInTheDocument();
        expect(screen.getByRole("dialog")).toBeInTheDocument();
    });

    it("deletes a volume after confirmation", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("research-notes");

        await user.click(screen.getByRole("button", { name: "Delete research-notes" }));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByText(/permanently deletes "research-notes"/)).toBeInTheDocument();
        await user.click(within(dialog).getByTestId("dialogConfirmButton"));

        await waitFor(() => expect(mockDelete).toHaveBeenCalledWith(`/api/v1/volumes/${notes.id}`));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("says a linked folder's files are kept when deleting a linked volume", async () => {
        const user = userEvent.setup();
        serve({ list: page([linked]) });
        render();
        await screen.findByText("shared-drive");

        await user.click(screen.getByRole("button", { name: "Delete shared-drive" }));
        const dialog = within(document.body).getByRole("dialog");

        expect(within(dialog).getByText(/The linked folder \/Users\/me\/shared and its files are not touched/)).toBeInTheDocument();
        expect(within(dialog).queryByText(/every file in it/)).not.toBeInTheDocument();
    });

    it("keeps the dialog open and says the volume is in use when delete returns 409", async () => {
        const user = userEvent.setup();
        mockDelete.mockRejectedValue(httpError(409, "volume is locked"));
        render();
        await screen.findByText("build-cache");

        await user.click(screen.getByRole("button", { name: "Delete build-cache" }));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(within(dialog).getByTestId("dialogConfirmButton"));

        expect(await within(dialog).findByText("A tool is using this volume right now. Try again when it finishes.")).toBeInTheDocument();
    });

    it.each([
        { name: "the volumes flag is off", volumes: false, volumesPage: true },
        { name: "the volumes page flag is off", volumes: true, volumesPage: false },
    ])("sends the user to chat when $name", async ({ volumes, volumesPage }) => {
        render(volumes, volumesPage);

        await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith("/chat", { replace: true }));
    });
});
