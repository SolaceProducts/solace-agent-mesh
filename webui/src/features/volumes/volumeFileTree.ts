// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { VolumeFile } from "@/api/volumes";

export interface VolumeFolderEntry {
    name: string;
    path: string;
    fileCount: number;
    sizeBytes: number;
}

export interface VolumeFileEntry {
    name: string;
    file: VolumeFile;
}

export interface VolumeFolderListing {
    folders: VolumeFolderEntry[];
    files: VolumeFileEntry[];
}

export function folderPrefix(folder: string): string {
    return folder === "" ? "" : `${folder}/`;
}

export function listFolder(files: readonly VolumeFile[], folder: string): VolumeFolderListing {
    const prefix = folderPrefix(folder);
    const folders = new Map<string, VolumeFolderEntry>();
    const entries: VolumeFileEntry[] = [];
    for (const file of files) {
        if (!file.path.startsWith(prefix)) continue;
        const rest = file.path.slice(prefix.length);
        const slash = rest.indexOf("/");
        if (slash < 0) {
            entries.push({ name: rest, file });
            continue;
        }
        const name = rest.slice(0, slash);
        const entry = folders.get(name) ?? { name, path: prefix + name, fileCount: 0, sizeBytes: 0 };
        entry.fileCount += 1;
        entry.sizeBytes += file.sizeBytes;
        folders.set(name, entry);
    }
    const byName = (a: { name: string }, b: { name: string }) => a.name.localeCompare(b.name);
    return { folders: [...folders.values()].toSorted(byName), files: entries.toSorted(byName) };
}

export function folderTrail(folder: string): { name: string; path: string }[] {
    if (folder === "") return [];
    const segments = folder.split("/");
    return segments.map((name, i) => ({ name, path: segments.slice(0, i + 1).join("/") }));
}

export function fileName(path: string): string {
    return path.slice(path.lastIndexOf("/") + 1);
}
