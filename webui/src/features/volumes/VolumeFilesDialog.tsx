// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { Download, File, Folder, FolderOpen } from "lucide-react";

import { useDownloadVolumeFile, useVolumeFiles, type Volume } from "@/api/volumes";

import { downloadBlob } from "@/utils/download";
import { formatBytes, formatTimestamp } from "@/utils/format";

import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/ui/dialog";

import { MessageBanner } from "@/common";
import { Button, Spinner, Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/ui";

import { volumeFilesMessage } from "./volumeErrors";
import { fileName, folderTrail, listFolder, type VolumeFileEntry, type VolumeFolderEntry } from "./volumeFileTree";

interface VolumeFilesDialogProps {
    volume: Volume | null;
    onOpenChange: (open: boolean) => void;
}

function filesLabel(count: number): string {
    return count === 1 ? "1 file" : `${count} files`;
}

function FolderTrail({ volumeName, folder, onOpen }: Readonly<{ volumeName: string; folder: string; onOpen: (folder: string) => void }>) {
    return (
        <nav aria-label="Folder path" className="flex flex-wrap items-center gap-1 text-sm">
            <Button variant="link" dense onClick={() => onOpen("")} disabled={folder === ""}>
                {volumeName}
            </Button>
            {folderTrail(folder).map(segment => (
                <span key={segment.path} className="flex items-center gap-1">
                    <span className="text-(--secondary-text-wMain)">/</span>
                    <Button variant="link" dense onClick={() => onOpen(segment.path)} disabled={segment.path === folder}>
                        {segment.name}
                    </Button>
                </span>
            ))}
        </nav>
    );
}

function FolderRow({ entry, onOpen }: Readonly<{ entry: VolumeFolderEntry; onOpen: (folder: string) => void }>) {
    return (
        <TableRow>
            <TableCell>
                <span className="flex items-center gap-2">
                    <Button variant="link" dense className="flex items-center gap-2" aria-label={`Open folder ${entry.name}`} onClick={() => onOpen(entry.path)}>
                        <Folder className="size-4" />
                        {entry.name}
                    </Button>
                    <span className="text-sm text-(--secondary-text-wMain)">{filesLabel(entry.fileCount)}</span>
                </span>
            </TableCell>
            <TableCell>{formatBytes(entry.sizeBytes)}</TableCell>
            <TableCell>-</TableCell>
            <TableCell />
        </TableRow>
    );
}

function FileRow({ entry, downloading, disabled, onDownload }: Readonly<{ entry: VolumeFileEntry; downloading: boolean; disabled: boolean; onDownload: (path: string) => void }>) {
    return (
        <TableRow>
            <TableCell>
                <span className="flex items-center gap-2">
                    <File className="size-4 text-(--secondary-text-wMain)" />
                    {entry.name}
                </span>
            </TableCell>
            <TableCell>{formatBytes(entry.file.sizeBytes)}</TableCell>
            <TableCell>{entry.file.updatedAt ? formatTimestamp(entry.file.updatedAt) : "-"}</TableCell>
            <TableCell className="text-right">
                <Button variant="ghost" size="icon" aria-label={`Download ${entry.name}`} loading={downloading} disabled={disabled} onClick={() => onDownload(entry.file.path)}>
                    <Download className="size-4" />
                </Button>
            </TableCell>
        </TableRow>
    );
}

function EmptyFolder({ folder }: Readonly<{ folder: string }>) {
    return (
        <div className="flex flex-col items-center gap-2 rounded-lg border p-8 text-center" data-testid="emptyVolumeFiles">
            <FolderOpen className="size-8 text-(--secondary-text-wMain)" />
            <p className="text-sm font-semibold">{folder === "" ? "No saved files yet" : "This folder is empty"}</p>
            <p className="text-sm text-(--secondary-text-wMain)">Files appear here after an agent writes them to this volume and the volume is saved.</p>
        </div>
    );
}

function VolumeFilesBrowser({ volume }: Readonly<{ volume: Volume }>) {
    const files = useVolumeFiles(volume.id);
    const download = useDownloadVolumeFile((blob, path) => downloadBlob(blob, fileName(path)));
    const [folder, setFolder] = useState("");

    const startDownload = (path: string) => {
        download.mutate({ volumeId: volume.id, path });
    };

    let body;
    if (files.isLoading) {
        body = (
            <div className="flex items-center justify-center py-12">
                <Spinner size="large" variant="muted" />
            </div>
        );
    } else if (files.error && files.data === undefined) {
        body = <MessageBanner variant="error" message={volumeFilesMessage(files.error, "The files in this volume could not be loaded.")} />;
    } else {
        const listing = listFolder(files.data ?? [], folder);
        body =
            listing.folders.length === 0 && listing.files.length === 0 ? (
                <EmptyFolder folder={folder} />
            ) : (
                <Table>
                    <TableHeader>
                        <TableRow>
                            <TableHead>Name</TableHead>
                            <TableHead>Size</TableHead>
                            <TableHead>Saved</TableHead>
                            <TableHead>
                                <span className="sr-only">Actions</span>
                            </TableHead>
                        </TableRow>
                    </TableHeader>
                    <TableBody>
                        {listing.folders.map(entry => (
                            <FolderRow key={entry.path} entry={entry} onOpen={setFolder} />
                        ))}
                        {listing.files.map(entry => (
                            <FileRow key={entry.file.path} entry={entry} downloading={download.isPending && download.variables?.path === entry.file.path} disabled={download.isPending} onDownload={startDownload} />
                        ))}
                    </TableBody>
                </Table>
            );
    }

    return (
        <>
            <DialogHeader>
                <DialogTitle>Files in {volume.name}</DialogTitle>
                <DialogDescription>These are the files as of the last time the volume was saved. Files an agent is still writing appear after its tool call finishes.</DialogDescription>
            </DialogHeader>
            <FolderTrail volumeName={volume.name} folder={folder} onOpen={setFolder} />
            {download.error && <MessageBanner variant="error" message={volumeFilesMessage(download.error, "The file could not be downloaded.")} />}
            <div className="max-h-[60vh] overflow-y-auto">{body}</div>
            <DialogFooter>
                <DialogClose asChild>
                    <Button variant="outline">Close</Button>
                </DialogClose>
            </DialogFooter>
        </>
    );
}

export function VolumeFilesDialog({ volume, onOpenChange }: Readonly<VolumeFilesDialogProps>) {
    return (
        <Dialog open={volume !== null} onOpenChange={onOpenChange}>
            <DialogContent className="sm:max-w-3xl">{volume && <VolumeFilesBrowser key={volume.id} volume={volume} />}</DialogContent>
        </Dialog>
    );
}
