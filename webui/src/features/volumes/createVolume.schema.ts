// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { z } from "zod";

import type { CreateVolumeRequest } from "@/api/volumes";

export const VOLUME_SOURCES = ["empty", "copy", "link"] as const;

export type VolumeSource = (typeof VOLUME_SOURCES)[number];

const ABSOLUTE_PATH = /^(\/|[A-Za-z]:[\\/]|\\\\)/;

export const createVolumeSchema = z
    .object({
        name: z.string().trim().min(1, "Give the volume a name."),
        description: z.string().trim(),
        source: z.enum(VOLUME_SOURCES),
        folderPath: z.string().trim(),
    })
    .superRefine((values, ctx) => {
        if (values.source === "empty") return;
        if (values.folderPath === "") {
            ctx.addIssue({ code: "custom", path: ["folderPath"], message: "Enter the full path of the folder." });
        } else if (!ABSOLUTE_PATH.test(values.folderPath)) {
            ctx.addIssue({ code: "custom", path: ["folderPath"], message: "Enter a full path that starts at the top of the drive, such as /Users/me/reports." });
        }
    });

export type CreateVolumeValues = z.infer<typeof createVolumeSchema>;

export function createVolumeRequest(values: CreateVolumeValues): CreateVolumeRequest {
    const request: CreateVolumeRequest = { name: values.name, description: values.description || undefined };
    if (values.source === "copy") request.copyFromPath = values.folderPath;
    if (values.source === "link") request.linkedPath = values.folderPath;
    return request;
}
