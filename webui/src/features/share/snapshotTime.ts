// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

const sameYear = (a: Date, b: Date) => a.getFullYear() === b.getFullYear();

export function formatSnapshotTime(iso: string, now: Date = new Date()): string {
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return date.toLocaleString(undefined, {
        month: "short",
        day: "numeric",
        ...(sameYear(date, now) ? {} : { year: "numeric" }),
        hour: "numeric",
        minute: "2-digit",
    });
}

export function formatFullSnapshotTime(iso: string): string {
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return date.toLocaleString(undefined, { dateStyle: "full", timeStyle: "short" });
}
