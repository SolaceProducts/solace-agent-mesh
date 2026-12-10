// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ApiError } from "@/api/client";
import { ApiV2Error, type ValidationDetails } from "@/api/common";

import { getErrorMessage } from "@/utils/api";

export type VolumeLoadProblem = "not_set_up" | "forbidden" | "store_unavailable" | "unknown";

const HTTP_FORBIDDEN = 403;
const HTTP_NOT_FOUND = 404;
const HTTP_CONFLICT = 409;
const HTTP_PAYLOAD_TOO_LARGE = 413;
const HTTP_SERVER_ERROR = 500;
const HTTP_BAD_GATEWAY = 502;
const HTTP_SERVICE_UNAVAILABLE = 503;

function errorStatus(error: unknown): number | undefined {
    return (error as ApiError | null)?.status;
}

function isServerError(status: number | undefined): boolean {
    return status !== undefined && status >= HTTP_SERVER_ERROR;
}

export function volumeLoadProblem(error: unknown): VolumeLoadProblem {
    const status = errorStatus(error);
    if (status === HTTP_NOT_FOUND) return "not_set_up";
    if (status === HTTP_FORBIDDEN) return "forbidden";
    if (isServerError(status)) return "store_unavailable";
    return "unknown";
}

export const LOAD_PROBLEM_MESSAGES: Record<VolumeLoadProblem, { title: string; detail: string }> = {
    not_set_up: {
        title: "Volumes aren't set up on this deployment",
        detail: "An administrator needs to configure a volume store before you can create volumes.",
    },
    forbidden: {
        title: "You don't have access to volumes",
        detail: "Ask an administrator for permission to manage volumes.",
    },
    store_unavailable: {
        title: "The volume store isn't responding",
        detail: "Your volumes are safe. Try again in a moment.",
    },
    unknown: {
        title: "Volumes could not be loaded",
        detail: "Try again in a moment.",
    },
};

export function volumeFilesMessage(error: unknown, fallback: string): string {
    const status = errorStatus(error);
    if (status === HTTP_CONFLICT) return "Browsing and downloading files needs a volume stored in the object store. This deployment keeps this volume elsewhere.";
    if (status === HTTP_PAYLOAD_TOO_LARGE) return "This file is larger than the download limit for volumes.";
    if (status === HTTP_FORBIDDEN) return "You don't have permission to see the files in this volume.";
    if (status === HTTP_NOT_FOUND) return "This file or its volume no longer exists.";
    if (status === HTTP_BAD_GATEWAY || status === HTTP_SERVICE_UNAVAILABLE) return "The volume store isn't responding, or Agent Mesh is being upgraded. Try again in a moment.";
    return getErrorMessage(error, fallback);
}

const FORM_FIELD_OF_REQUEST_FIELD: Record<string, string> = { linkedPath: "folderPath", copyFromPath: "folderPath" };

function formFieldErrors(details: ValidationDetails): ValidationDetails {
    const mapped: ValidationDetails = {};
    for (const [field, messages] of Object.entries(details)) {
        const formField = FORM_FIELD_OF_REQUEST_FIELD[field] ?? field;
        mapped[formField] = [...(mapped[formField] ?? []), ...(messages ?? [])];
    }
    return mapped;
}

export function createVolumeError(error: unknown): Error {
    const message = volumeActionMessage(error, "The volume could not be created.");
    const details = (error as ApiError | null)?.validationDetails;
    if (!details) return new Error(message, { cause: error });
    return new ApiV2Error(errorStatus(error) ?? 0, message, { errorId: (error as ApiError).errorId, validationDetails: formFieldErrors(details) });
}

export function volumeActionMessage(error: unknown, fallback: string): string {
    const status = errorStatus(error);
    if (status === HTTP_PAYLOAD_TOO_LARGE) return "You've used your whole volume storage quota. Delete a volume you no longer need, then try again.";
    if (status === HTTP_CONFLICT) return "A tool is using this volume right now. Try again when it finishes.";
    if (status === HTTP_FORBIDDEN) return "You don't have permission to do this.";
    if (status === HTTP_NOT_FOUND) return "This volume no longer exists.";
    if (isServerError(status)) return "The volume store isn't responding. Try again in a moment.";
    return getErrorMessage(error, fallback);
}
