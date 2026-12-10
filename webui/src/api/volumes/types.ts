// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export type VolumeKind = "managed" | "linked";

export type VolumeCreatorType = "human" | "agent";

export interface VolumeWriteLock {
    holder: string;
    acquiredAt: string;
    maxExpiry: string;
}

export interface Volume {
    id: string;
    name: string;
    description: string;
    userId: string;
    createdBy: string;
    updatedBy: string;
    creatorType: VolumeCreatorType;
    creatorName: string;
    createdAt: string;
    updatedAt: string;
    lastAccess: string;
    ttl?: string;
    expiresAt?: string;
    sizeBytes: number;
    writeLock: VolumeWriteLock | null;
    kind: VolumeKind;
    linkedPath?: string;
    browsable: boolean;
}

export interface VolumeUsage {
    usedBytes: number;
    limitBytes: number;
    volumeCount: number;
    managedCount: number;
    linkedCount: number;
    hostPathsAllowed: boolean;
    linkedVolumesAllowed: boolean;
}

export interface VolumeFile {
    path: string;
    sizeBytes: number;
    updatedAt: string | null;
}

export interface CreateVolumeRequest {
    name: string;
    description?: string;
    copyFromPath?: string;
    linkedPath?: string;
}
