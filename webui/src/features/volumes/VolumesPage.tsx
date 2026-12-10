// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useContext, useEffect, useState } from "react";
import { FolderOpen, HardDrive, Plus, RefreshCcw, Trash2 } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { useDeleteVolume, useVolumes, useVolumeUsage, type Volume, type VolumeUsage } from "@/api/volumes";

import { ConfigContext } from "@/providers/contexts/ConfigContext";

import { useIsVolumesPageEnabled } from "@/hooks/useIsVolumesPageEnabled";

import { ConfirmationDialog } from "@/common/dialogs/ConfirmationDialog";

import { formatBytes, formatTimestamp } from "@/utils/format";

import { Header, MessageBanner, PageLayout } from "@/common";
import { Badge, Button, LifecycleBadge, Progress, Spinner, Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/ui";

import { CreateVolumeDialog } from "./CreateVolumeDialog";
import { LOAD_PROBLEM_MESSAGES, volumeActionMessage, volumeLoadProblem } from "./volumeErrors";
import { VolumeFilesDialog } from "./VolumeFilesDialog";

const PERCENT = 100;

function UsageSummary({ usage }: Readonly<{ usage: VolumeUsage }>) {
    const hasQuota = usage.limitBytes > 0;
    const used = hasQuota ? (usage.usedBytes / usage.limitBytes) * PERCENT : 0;
    const volumesLabel = usage.volumeCount === 1 ? "1 volume" : `${usage.volumeCount} volumes`;
    return (
        <div className="flex flex-col gap-1 rounded-lg border p-4" data-testid="volumeUsage">
            {hasQuota && <Progress value={used} />}
            <span className="text-xs text-(--secondary-text-wMain)">
                {hasQuota ? `${formatBytes(usage.usedBytes)} of ${formatBytes(usage.limitBytes)} used` : `${formatBytes(usage.usedBytes)} used, no storage limit`} · {volumesLabel}
            </span>
        </div>
    );
}

function UsageArea() {
    const { data: usage, isLoading } = useVolumeUsage();
    if (isLoading) return null;
    if (!usage) return <p className="text-xs text-(--secondary-text-wMain)">Storage use is not available right now.</p>;
    return <UsageSummary usage={usage} />;
}

function kindLabel(volume: Volume): string {
    return volume.kind === "linked" ? "Linked folder" : "Managed";
}

function VolumesTable({ volumes, onBrowse, onDelete }: Readonly<{ volumes: Volume[]; onBrowse: (volume: Volume) => void; onDelete: (volume: Volume) => void }>) {
    return (
        <Table>
            <TableHeader>
                <TableRow>
                    <TableHead>Name</TableHead>
                    <TableHead>Kind</TableHead>
                    <TableHead>Size</TableHead>
                    <TableHead>Created</TableHead>
                    <TableHead>Expires</TableHead>
                    <TableHead>
                        <span className="sr-only">Actions</span>
                    </TableHead>
                </TableRow>
            </TableHeader>
            <TableBody>
                {volumes.map(volume => (
                    <TableRow key={volume.id}>
                        <TableCell>
                            <div className="flex flex-col">
                                <span className="flex items-center gap-2 font-medium">
                                    {volume.name}
                                    {volume.writeLock && <Badge type="info">In use</Badge>}
                                </span>
                                {volume.description && <span className="text-xs text-(--secondary-text-wMain)">{volume.description}</span>}
                            </div>
                        </TableCell>
                        <TableCell>{kindLabel(volume)}</TableCell>
                        <TableCell>{volume.kind === "linked" ? "-" : formatBytes(volume.sizeBytes)}</TableCell>
                        <TableCell>{formatTimestamp(volume.createdAt, "date")}</TableCell>
                        <TableCell>{volume.expiresAt ? formatTimestamp(volume.expiresAt) : "Never"}</TableCell>
                        <TableCell className="text-right">
                            {volume.browsable && (
                                <Button variant="ghost" size="icon" aria-label={`Browse files in ${volume.name}`} onClick={() => onBrowse(volume)}>
                                    <FolderOpen className="size-4" />
                                </Button>
                            )}
                            <Button variant="ghost" size="icon" aria-label={`Delete ${volume.name}`} onClick={() => onDelete(volume)}>
                                <Trash2 className="size-4" />
                            </Button>
                        </TableCell>
                    </TableRow>
                ))}
            </TableBody>
        </Table>
    );
}

function deleteDescription(volume: Volume): string {
    if (volume.kind === "linked") {
        const folder = volume.linkedPath ? `The linked folder ${volume.linkedPath}` : "The linked folder";
        return `This removes "${volume.name}" from your volumes. ${folder} and its files are not touched.`;
    }
    return `This permanently deletes "${volume.name}" and every file in it. This can't be undone.`;
}

function LoadProblem({ error, onRetry }: Readonly<{ error: unknown; onRetry: () => void }>) {
    const problem = volumeLoadProblem(error);
    const { title, detail } = LOAD_PROBLEM_MESSAGES[problem];
    return (
        <div className="flex flex-col items-center gap-3 rounded-lg border p-8 text-center" data-testid="volumesLoadProblem">
            <HardDrive className="size-8 text-(--secondary-text-wMain)" />
            <p className="text-sm font-semibold">{title}</p>
            <p className="text-sm text-(--secondary-text-wMain)">{detail}</p>
            {problem !== "not_set_up" && problem !== "forbidden" && (
                <Button variant="outline" size="sm" onClick={onRetry}>
                    Try again
                </Button>
            )}
        </div>
    );
}

function EmptyVolumes({ onCreate }: Readonly<{ onCreate: () => void }>) {
    return (
        <div className="flex flex-col items-center gap-3 rounded-lg border p-8 text-center" data-testid="emptyVolumes">
            <HardDrive className="size-8 text-(--secondary-text-wMain)" />
            <p className="text-sm font-semibold">No volumes yet</p>
            <p className="text-sm text-(--secondary-text-wMain)">Create a volume to keep files that agents can use across conversations.</p>
            <Button variant="outline" size="sm" onClick={onCreate}>
                <Plus className="mr-1.5 size-4" />
                Create volume
            </Button>
        </div>
    );
}

export function VolumesPage() {
    const navigate = useNavigate();
    const config = useContext(ConfigContext);
    const enabled = useIsVolumesPageEnabled();
    const volumes = useVolumes();
    const deleteVolume = useDeleteVolume();
    const [createOpen, setCreateOpen] = useState(false);
    const [pendingDelete, setPendingDelete] = useState<Volume | null>(null);
    const [browsing, setBrowsing] = useState<Volume | null>(null);

    useEffect(() => {
        if (!enabled && config !== null) {
            navigate("/chat", { replace: true });
        }
    }, [enabled, config, navigate]);

    const loadFailed = Boolean(volumes.error) && volumes.data === undefined;
    const ready = !volumes.isLoading && !loadFailed;
    const openCreate = () => setCreateOpen(true);
    const openDelete = (volume: Volume) => {
        deleteVolume.reset();
        setPendingDelete(volume);
    };

    let body;
    if (volumes.isLoading) {
        body = (
            <div className="flex items-center justify-center py-12">
                <Spinner size="large" variant="muted" />
            </div>
        );
    } else if (loadFailed) {
        body = <LoadProblem error={volumes.error} onRetry={() => volumes.refetch()} />;
    } else if (!volumes.data || volumes.data.length === 0) {
        body = <EmptyVolumes onCreate={openCreate} />;
    } else {
        body = <VolumesTable volumes={volumes.data} onBrowse={setBrowsing} onDelete={openDelete} />;
    }

    return (
        <PageLayout>
            <Header
                title={
                    <span className="inline-flex items-center gap-2">
                        <HardDrive className="size-5" />
                        Volumes <LifecycleBadge variant="transparent">EXPERIMENTAL</LifecycleBadge>
                    </span>
                }
                buttons={[
                    <Button key="refreshVolumes" variant="ghost" title="Refresh volumes" disabled={volumes.isFetching} onClick={() => volumes.refetch()}>
                        <RefreshCcw className="size-4" />
                        <span className="hidden sm:inline">Refresh</span>
                    </Button>,
                    <Button key="createVolume" data-testid="createVolumeButton" aria-label="Create volume" disabled={!ready} onClick={openCreate}>
                        <Plus className="size-4" />
                        <span className="hidden sm:inline">Create volume</span>
                    </Button>,
                ]}
            />
            <div className="flex flex-1 flex-col overflow-y-auto px-4 py-6 sm:px-8">
                <div className="mx-auto flex w-full max-w-4xl flex-col gap-6">
                    {ready && <UsageArea />}
                    {body}
                </div>
            </div>
            <CreateVolumeDialog open={createOpen} onOpenChange={setCreateOpen} />
            <VolumeFilesDialog
                volume={browsing}
                onOpenChange={open => {
                    if (!open) setBrowsing(null);
                }}
            />
            <ConfirmationDialog
                open={pendingDelete !== null}
                title="Delete volume"
                description={pendingDelete ? deleteDescription(pendingDelete) : undefined}
                actionLabels={{ confirm: "Delete", cancel: "Cancel" }}
                content={deleteVolume.error ? <MessageBanner variant="error" message={volumeActionMessage(deleteVolume.error, "The volume could not be deleted.")} /> : undefined}
                isLoading={deleteVolume.isPending}
                onOpenChange={open => {
                    if (!open && !deleteVolume.isPending) setPendingDelete(null);
                }}
                onConfirm={async () => {
                    if (pendingDelete) await deleteVolume.mutateAsync(pendingDelete.id);
                }}
            />
        </PageLayout>
    );
}
