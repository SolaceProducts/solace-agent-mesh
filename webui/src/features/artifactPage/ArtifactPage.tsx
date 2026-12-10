// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";

import { type ArtifactWithSession, useSessionArtifacts, useSessionArtifactsWithWorking } from "@/api/artifacts";
import { useSessionDetail } from "@/api/sessions";

import { SharedItemUnavailable } from "@/common/share/SharedItemUnavailable";
import { EmptyState } from "@/common/status";
import { ToastList } from "@/common/toast/ToastContainer";

import { downloadFile } from "@/utils/download";
import { formatRelativeTime } from "@/utils/format";

import { ShareArtifactDialog } from "@/features/artifactShare";
import { FilePreviewBody } from "@/features/chat/file/FilePreviewBody";
import { useArtifactSource } from "@/features/chat/file/useFileAttachmentSource";
import { useStandaloneToasts } from "@/features/share";

import { useIsArtifactSharingEnabled } from "@/hooks";
import type { ArtifactInfo, FileAttachment } from "@/types";

import { artifactChatPath } from "./artifactChatPath";
import { ArtifactPageHeader } from "./ArtifactPageHeader";

const NO_ARTIFACTS: ArtifactInfo[] = [];

function artifactDownloadRef(artifact: ArtifactWithSession, version: number | null): FileAttachment {
    const versionQuery = version === null ? "" : `?version=${version}`;
    return {
        name: artifact.filename,
        mimeType: artifact.mimeType,
        uri: `artifact://${encodeURIComponent(artifact.sessionId)}/${encodeURIComponent(artifact.filename)}${versionQuery}`,
    };
}

function isAwaitingArtifactList(query: Readonly<{ isLoading: boolean; isFetching: boolean; isFetchedAfterMount: boolean; isError: boolean }>, found: boolean): boolean {
    if (query.isLoading) return true;
    if (found || !query.isFetching) return false;
    return !query.isFetchedAfterMount || query.isError;
}

export function ArtifactPage() {
    const { sessionId = "", filename = "" } = useParams();
    const navigate = useNavigate();
    const artifactsQuery = useSessionArtifacts(sessionId);
    const listed = useSessionArtifactsWithWorking(sessionId, artifactsQuery.data ?? NO_ARTIFACTS);

    const artifact: ArtifactWithSession | null = useMemo(() => {
        const info = listed.find(a => a.filename === filename);
        return info ? { ...info, sessionId, sessionName: null } : null;
    }, [listed, filename, sessionId]);

    useEffect(() => {
        document.title = filename;
    }, [filename]);

    if (isAwaitingArtifactList(artifactsQuery, artifact !== null)) {
        return <EmptyState title="Loading" variant="loading" className="h-dvh" />;
    }
    if (artifactsQuery.isError && !artifact) {
        return <EmptyState title="Couldn't load this artifact" subtitle="Check your connection and try again." variant="error" className="h-dvh" buttons={[{ text: "Retry", variant: "outline", onClick: () => artifactsQuery.refetch() }]} />;
    }
    if (!artifact) {
        return (
            <div className="flex h-dvh flex-col items-center justify-center gap-4 p-8">
                <SharedItemUnavailable title="This artifact isn't available" message="It may have been deleted, or it belongs to another user." goBackLabel="Go Home" onGoBack={() => navigate("/")} />
            </div>
        );
    }
    return <ArtifactPageView key={`${sessionId}/${filename}`} artifact={artifact} />;
}

function ArtifactPageView({ artifact }: Readonly<{ artifact: ArtifactWithSession }>) {
    const navigate = useNavigate();
    const source = useArtifactSource(artifact);
    const session = useSessionDetail(artifact.sessionId);
    const { notifications, notify } = useStandaloneToasts();
    const [pinnedVersion, setPinnedVersion] = useState<number | null>(null);
    const [downloading, setDownloading] = useState(false);
    const [sharing, setSharing] = useState(false);
    const sharingEnabled = useIsArtifactSharingEnabled();
    const latest = source.availableVersions[0] ?? null;
    const { currentVersion, setCurrentVersion } = source;
    const chatPath = artifactChatPath(session.data, artifact.sessionId);

    useEffect(() => {
        if (pinnedVersion === null && latest !== null && currentVersion !== latest) {
            setCurrentVersion(latest);
        }
    }, [pinnedVersion, latest, currentVersion, setCurrentVersion]);

    const handleVersionChange = useCallback(
        (version: number) => {
            setPinnedVersion(version === latest ? null : version);
            setCurrentVersion(version);
        },
        [latest, setCurrentVersion]
    );

    const handleDownload = useCallback(async () => {
        setDownloading(true);
        try {
            const target = source.fileContent?.content ? source.fileContent : artifactDownloadRef(artifact, currentVersion);
            const downloaded = await downloadFile(target, artifact.sessionId);
            if (!downloaded) notify(`Couldn't download ${artifact.filename}`, "warning");
        } finally {
            setDownloading(false);
        }
    }, [source.fileContent, artifact, currentVersion, notify]);

    const detail = pinnedVersion === null ? `Latest version · updated ${formatRelativeTime(artifact.lastModified)}` : `Version ${pinnedVersion}`;

    return (
        <div className="flex h-dvh w-screen flex-col bg-(--background-w10)">
            <ArtifactPageHeader
                title={artifact.filename}
                detail={detail}
                versions={source.availableVersions}
                currentVersion={currentVersion}
                onVersionChange={handleVersionChange}
                onHome={() => navigate("/")}
                onDownload={handleDownload}
                downloadDisabled={downloading}
                onGoToChat={chatPath ? () => navigate(chatPath) : undefined}
                onShare={sharingEnabled ? () => setSharing(true) : undefined}
            />
            <FilePreviewBody
                fileContent={source.fileContent}
                isLoading={source.isLoading}
                error={source.error}
                setError={source.setError}
                canPreview={source.canPreview}
                rendererType={source.rendererType}
                mimeType={artifact.mimeType}
                filename={artifact.filename}
                onDownload={handleDownload}
                downloadDisabled={downloading}
            />
            {sharingEnabled && <ShareArtifactDialog open={sharing} onOpenChange={setSharing} sessionId={artifact.sessionId} filename={artifact.filename} onNotify={notify} />}
            <ToastList notifications={notifications} />
        </div>
    );
}
