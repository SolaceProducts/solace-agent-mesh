// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useRef, useState } from "react";
import { Download, Home, Link2, MessageCircle, Share2 } from "lucide-react";

import { copyToClipboard } from "@/utils/clipboard";

import { Button, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui";

const NOTICE_MS = 2500;

export interface ArtifactPageHeaderProps {
    title: string;
    detail: string;
    versions: number[];
    currentVersion: number | null;
    onVersionChange: (version: number) => void;
    onHome: () => void;
    onDownload: () => void;
    onGoToChat?: () => void;
    onShare?: () => void;
    downloadDisabled?: boolean;
}

export function ArtifactPageHeader({ title, detail, versions, currentVersion, onVersionChange, onHome, onDownload, onGoToChat, onShare, downloadDisabled = false }: Readonly<ArtifactPageHeaderProps>) {
    const [notice, setNotice] = useState<string | null>(null);
    const noticeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

    useEffect(
        () => () => {
            if (noticeTimer.current) clearTimeout(noticeTimer.current);
        },
        []
    );

    const handleCopyLink = async () => {
        const copied = await copyToClipboard(globalThis.location.href);
        setNotice(copied ? "Link copied" : "Couldn't copy the link");
        if (noticeTimer.current) clearTimeout(noticeTimer.current);
        noticeTimer.current = setTimeout(() => setNotice(null), NOTICE_MS);
    };

    return (
        <header className="flex h-12 shrink-0 items-center gap-1 border-b bg-(--background-w10) px-2">
            <Button variant="ghost" size="icon" onClick={onHome} tooltip="Home" aria-label="Home">
                <Home />
            </Button>
            <h1 className="max-w-[50vw] truncate px-2 text-sm font-medium">{title}</h1>
            {versions.length > 1 && currentVersion !== null && (
                <Select value={currentVersion.toString()} onValueChange={v => onVersionChange(Number.parseInt(v, 10))}>
                    <SelectTrigger className="h-7 w-auto text-xs shadow-none" aria-label="Version">
                        <SelectValue placeholder="Version" />
                    </SelectTrigger>
                    <SelectContent>
                        {versions.map(version => (
                            <SelectItem key={version} value={version.toString()}>
                                Version {version}
                            </SelectItem>
                        ))}
                    </SelectContent>
                </Select>
            )}
            <span className="hidden truncate px-2 text-xs text-(--secondary-text-wMain) sm:inline">{detail}</span>
            <div className="ml-auto flex items-center gap-1">
                {notice && (
                    <output className="mr-2 text-xs text-(--secondary-text-wMain)" aria-live="polite">
                        {notice}
                    </output>
                )}
                {onShare && (
                    <Button variant="ghost" size="sm" onClick={onShare} tooltip="Share">
                        <Share2 className="md:mr-1" />
                        <span className="hidden md:inline">Share</span>
                    </Button>
                )}
                <Button variant="ghost" size="sm" onClick={handleCopyLink} tooltip="Copy link">
                    <Link2 className="md:mr-1" />
                    <span className="hidden md:inline">Copy link</span>
                </Button>
                <Button variant="ghost" size="sm" onClick={onDownload} disabled={downloadDisabled} tooltip="Download">
                    <Download className="md:mr-1" />
                    <span className="hidden md:inline">Download</span>
                </Button>
                {onGoToChat && (
                    <Button variant="ghost" size="sm" onClick={onGoToChat} tooltip="Go to chat">
                        <MessageCircle className="md:mr-1" />
                        <span className="hidden md:inline">Go to chat</span>
                    </Button>
                )}
            </div>
        </header>
    );
}
