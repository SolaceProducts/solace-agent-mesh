// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, screen, userEvent, within } from "storybook/test";

import { VolumesPage } from "@/features/volumes/VolumesPage";

import { paginatedResponse, withDefaults } from "@/testing/helpers";

const volumes = [
    {
        id: "0199a000-0000-7000-8000-000000000001",
        name: "research-notes",
        description: "Notes for the quarterly report",
        userId: "sam_dev_user",
        createdBy: "sam_dev_user",
        updatedBy: "sam_dev_user",
        creatorType: "human",
        creatorName: "sam_dev_user",
        createdAt: "2026-11-20T10:00:00.000000+00:00",
        updatedAt: "2026-11-20T10:00:00.000000+00:00",
        lastAccess: "2026-11-21T10:00:00.000000+00:00",
        sizeBytes: 5242880,
        writeLock: null,
        kind: "managed",
        browsable: true,
    },
    {
        id: "0199a000-0000-7000-8000-000000000002",
        name: "build-cache",
        description: "",
        userId: "sam_dev_user",
        createdBy: "sam_dev_user",
        updatedBy: "sam_dev_user",
        creatorType: "agent",
        creatorName: "coder",
        createdAt: "2026-11-22T10:00:00.000000+00:00",
        updatedAt: "2026-11-22T10:00:00.000000+00:00",
        lastAccess: "2026-11-22T10:00:00.000000+00:00",
        ttl: "24h0m0s",
        expiresAt: "2026-11-23T10:00:00.000000+00:00",
        sizeBytes: 1048576,
        writeLock: { holder: "task-1", acquiredAt: "2026-11-22T10:00:00.000000+00:00", maxExpiry: "2026-11-22T11:00:00.000000+00:00" },
        kind: "managed",
        browsable: true,
    },
];

const usage = { usedBytes: 6291456, limitBytes: 1073741824, volumeCount: 2, managedCount: 2, linkedCount: 0, hostPathsAllowed: false, linkedVolumesAllowed: false };

const usageHandler = http.get("*/api/v1/user/volumes/usage", () => HttpResponse.json(usage));

const meta = {
    title: "Volumes/VolumesPage",
    component: VolumesPage,
    parameters: {
        layout: "fullscreen",
        msw: {
            handlers: withDefaults(
                http.get("*/api/v1/volumes", () => HttpResponse.json(paginatedResponse(volumes))),
                usageHandler
            ),
        },
        featureContext: { volumes: true, volumes_page: true },
    },
} satisfies Meta<typeof VolumesPage>;

export default meta;

export const Default = {
    play: async () => {
        const table = await screen.findByRole("table");
        await within(table).findByText("research-notes");
        expect(within(table).getByText("In use")).toBeInTheDocument();
        expect(await screen.findByText(/6 MB of 1 GB used · 2 volumes/)).toBeInTheDocument();

        await userEvent.click(within(table).getByRole("button", { name: "Delete build-cache" }));
        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByText(/permanently deletes "build-cache"/)).toBeInTheDocument();
    },
};

export const Empty = {
    parameters: {
        msw: {
            handlers: withDefaults(
                http.get("*/api/v1/volumes", () => HttpResponse.json(paginatedResponse([]))),
                usageHandler
            ),
        },
    },
    play: async () => {
        expect(await screen.findByText("No volumes yet")).toBeInTheDocument();
    },
};

export const NotSetUp = {
    parameters: {
        msw: {
            handlers: withDefaults(
                http.get("*/api/v1/volumes", () => HttpResponse.json({ message: "not found" }, { status: 404 })),
                usageHandler
            ),
        },
    },
    play: async () => {
        expect(await screen.findByText("Volumes aren't set up on this deployment")).toBeInTheDocument();
        expect(screen.getByTestId("createVolumeButton")).toBeDisabled();
    },
};

export const QuotaFull = {
    parameters: {
        msw: {
            handlers: withDefaults(
                http.get("*/api/v1/volumes", () => HttpResponse.json(paginatedResponse(volumes))),
                usageHandler,
                http.post("*/api/v1/volumes", () => HttpResponse.json({ message: "volume quota exceeded" }, { status: 413 }))
            ),
        },
    },
    play: async () => {
        await screen.findByText("research-notes");
        await userEvent.click(screen.getByTestId("createVolumeButton"));
        const dialog = await screen.findByRole("dialog");
        await userEvent.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "scratch");
        await userEvent.click(within(dialog).getByRole("button", { name: "Create" }));
        expect(await within(dialog).findByText(/used your whole volume storage quota/)).toBeInTheDocument();
    },
};

const objectStorageRefusal = { message: "linked volumes are not supported when volumes are kept in object storage", errorId: "e1", validationDetails: { linkedPath: ["is not supported when volumes are kept in object storage"] } };

export const LinkFolderRefused = {
    parameters: {
        msw: {
            handlers: withDefaults(
                http.get("*/api/v1/volumes", () => HttpResponse.json(paginatedResponse(volumes))),
                http.get("*/api/v1/user/volumes/usage", () => HttpResponse.json({ ...usage, hostPathsAllowed: true, linkedVolumesAllowed: true })),
                http.post("*/api/v1/volumes", () => HttpResponse.json(objectStorageRefusal, { status: 400 }))
            ),
        },
    },
    play: async () => {
        await screen.findByText("research-notes");
        await userEvent.click(screen.getByTestId("createVolumeButton"));
        const dialog = await screen.findByRole("dialog");
        await userEvent.type(within(dialog).getByRole("textbox", { name: /^Name/ }), "reports");
        await userEvent.click(await within(dialog).findByRole("combobox", { name: "Start from" }));
        await userEvent.click(await screen.findByRole("option", { name: "Link a folder" }));
        await userEvent.type(within(dialog).getByRole("textbox", { name: /^Folder path/ }), "/Users/me/reports");
        await userEvent.click(within(dialog).getByRole("button", { name: "Create" }));
        expect(await within(dialog).findByText("is not supported when volumes are kept in object storage")).toBeInTheDocument();
    },
};
