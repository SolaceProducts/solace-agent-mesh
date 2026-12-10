// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useMemo, useState } from "react";
import { Download, RefreshCw } from "lucide-react";
import { useNavigate, useParams } from "react-router-dom";

import { downloadArtifactShareContent, getHttpStatus, useArtifactShare, useArtifactShareContent } from "@/api/artifactShare";
import { useSessionDetail } from "@/api/sessions";

import { defaultChatContextValue } from "@/providers/contexts/ChatContext";
import { type ChatMessageData, ChatMessageDataContext } from "@/providers/contexts/ChatMessageDataContext";

import { MarkdownHTMLConverter } from "@/common/markdown/MarkdownHTMLConverter";
import { SharedItemUnavailable } from "@/common/share/SharedItemUnavailable";
import { EmptyState } from "@/common/status";
import { ToastList } from "@/common/toast/ToastContainer";

import { downloadBlob } from "@/utils/download";
import { base64ToArrayBuffer } from "@/utils/file";
import { formatRelativeTime } from "@/utils/format";

import type { ArtifactShare, ArtifactShareContent } from "@/types/artifactShare";

import { artifactChatPath } from "@/features/artifactPage/artifactChatPath";
import { ArtifactPageHeader } from "@/features/artifactPage/ArtifactPageHeader";
import { ContentRenderer } from "@/features/chat/preview/ContentRenderer";
import { canPreviewArtifact, getFileContent, getRenderType, RENDER_TYPES_WITH_URL_ONLY } from "@/features/chat/preview/previewUtils";
import { useStandaloneToasts } from "@/features/share";

import { ShareArtifactDialog } from "./ShareArtifactDialog";
import { useArtifactShareRevokedSSE } from "./useArtifactShareRevokedSSE";

const UNAVAILABLE_TITLE = "This artifact isn't available";
const UNAVAILABLE_MESSAGE = "The artifact either doesn’t exist or you don’t have permission to access it.";

const INERT_MESSAGE_DATA: ChatMessageData = { ...defaultChatContextValue, artifacts: [], allArtifacts: [], showWorkingArtifacts: false };

const toBlob = ({ content, mimeType }: ArtifactShareContent) => new Blob([base64ToArrayBuffer(content)], { type: mimeType });

function useObjectUrl(blob: Blob | null): string | undefined {
    const [url, setUrl] = useState<string>();
    useEffect(() => {
        if (!blob) {
            setUrl(undefined);
            return;
        }
        const objectUrl = URL.createObjectURL(blob);
        setUrl(objectUrl);
        return () => URL.revokeObjectURL(objectUrl);
    }, [blob]);
    return url;
}

export function shareDetail(share: ArtifactShare): string {
    const by = share.isOwner ? "Shared by you" : `Shared by ${share.owner.name || share.owner.email || "someone"}`;
    const which = share.followLatest ? "always the latest version" : `version ${share.version}`;
    return `${by} · ${which} · shared ${formatRelativeTime(share.createdAt)}`;
}

function ShareUnavailable({ error, onRetry, onGoHome }: Readonly<{ error: unknown; onRetry: () => void; onGoHome: () => void }>) {
    if (getHttpStatus(error) === 404) {
        return (
            <div className="flex h-dvh flex-col items-center justify-center gap-4 p-8">
                <SharedItemUnavailable title={UNAVAILABLE_TITLE} message={UNAVAILABLE_MESSAGE} goBackLabel="Go Home" onGoBack={onGoHome} />
            </div>
        );
    }
    return (
        <EmptyState
            variant="error"
            className="h-dvh"
            title="Something went wrong loading this artifact"
            subtitle="Try again in a moment."
            buttons={[{ text: "Try again", variant: "outline", icon: <RefreshCw className="mr-2 h-4 w-4" />, onClick: onRetry }]}
        />
    );
}

function SharedArtifactBody({ share, content, onDownload }: Readonly<{ share: ArtifactShare; content: ArtifactShareContent; onDownload: () => void }>) {
    const [renderError, setRenderError] = useState<string | null>(null);
    const mimeType = content.mimeType || share.mimeType;
    const rendererType = getRenderType(share.filename, mimeType);
    const needsUrl = rendererType !== null && RENDER_TYPES_WITH_URL_ONLY.includes(rendererType);
    const blob = useMemo(() => (needsUrl ? toBlob(content) : null), [needsUrl, content]);
    const url = useObjectUrl(blob);
    const renderable = useMemo(() => getFileContent({ name: share.filename, mimeType, content: content.content }), [share.filename, mimeType, content.content]);
    const sizeCheck = content.size ? canPreviewArtifact({ filename: share.filename, mimeType, size: content.size, lastModified: "" }) : { canPreview: true };
    const tooLarge = content.previewSkipped ? "This file is too large to preview in the browser." : sizeCheck.reason;

    if (!rendererType || !renderable || renderError || tooLarge) {
        return (
            <EmptyState
                variant="noImage"
                title={share.title || share.filename}
                subtitle={renderError ?? tooLarge ?? "This file type can't be previewed in the browser."}
                buttons={[{ text: "Download", variant: "default", icon: <Download className="mr-2 h-4 w-4" />, onClick: onDownload }]}
            />
        );
    }
    if (needsUrl && !url) {
        return <EmptyState variant="loading" title="Loading" />;
    }
    if (rendererType === "markdown" && !share.isOwner) {
        return (
            <div className="w-full p-4">
                <MarkdownHTMLConverter untrusted className="max-w-full break-words">
                    {renderable}
                </MarkdownHTMLConverter>
            </div>
        );
    }
    return (
        <ChatMessageDataContext.Provider value={INERT_MESSAGE_DATA}>
            <ContentRenderer content={renderable} rendererType={rendererType} mimeType={mimeType} url={url} filename={share.filename} setRenderError={setRenderError} />
        </ChatMessageDataContext.Provider>
    );
}

export function ArtifactSharePage() {
    const { shareId } = useParams<{ shareId: string }>();
    const navigate = useNavigate();
    const shareQuery = useArtifactShare(shareId, { poll: true });
    const share = shareQuery.data;
    const ownerSession = share?.isOwner ? share.sessionId : undefined;
    const sessionQuery = useSessionDetail(ownerSession ?? "", { enabled: !!ownerSession });
    const chatPath = ownerSession ? artifactChatPath(sessionQuery.data, ownerSession) : null;
    useArtifactShareRevokedSSE(shareId ?? "", share?.revocationId);
    const contentQuery = useArtifactShareContent(shareId, share?.revision, { enabled: !!share });
    const [sharing, setSharing] = useState(false);
    const { notifications, notify } = useStandaloneToasts();

    useEffect(() => {
        if (share) document.title = share.title || share.filename;
    }, [share]);

    const contentData = contentQuery.data;
    const contentIsStale = contentQuery.isPlaceholderData;
    const download = useCallback(async () => {
        if (!share || !contentData) return;
        try {
            downloadBlob(contentData.previewSkipped || contentIsStale ? await downloadArtifactShareContent(share.id) : toBlob(contentData), share.filename);
        } catch (error) {
            notify(`Couldn't download the file: ${error instanceof Error ? error.message : "unknown error"}`, "warning");
        }
    }, [share, contentData, contentIsStale, notify]);

    const retry = useCallback(() => {
        shareQuery.refetch();
        contentQuery.refetch();
    }, [shareQuery, contentQuery]);

    const error = shareQuery.error ?? contentQuery.error;
    const accessRemoved = getHttpStatus(shareQuery.error) === 404;
    if (error && (accessRemoved || !contentQuery.data)) {
        return <ShareUnavailable error={error} onRetry={retry} onGoHome={() => navigate("/")} />;
    }
    if (!share || !contentQuery.data) {
        return <EmptyState variant="loading" className="h-dvh" title="Loading" />;
    }
    const content = contentQuery.data;

    return (
        <div className="flex h-dvh w-screen flex-col bg-(--background-w10)">
            <ArtifactPageHeader
                title={share.title || share.filename}
                detail={shareDetail(share)}
                versions={[]}
                currentVersion={null}
                onVersionChange={() => undefined}
                onHome={() => navigate("/")}
                onDownload={download}
                onGoToChat={chatPath ? () => navigate(chatPath) : undefined}
                onShare={ownerSession ? () => setSharing(true) : undefined}
            />
            <div className="min-h-0 flex-1 overflow-auto">
                <SharedArtifactBody key={`${share.revision}:${contentIsStale}`} share={share} content={content} onDownload={download} />
            </div>
            {ownerSession && <ShareArtifactDialog open={sharing} onOpenChange={setSharing} sessionId={ownerSession} filename={share.filename} onNotify={notify} />}
            <ToastList notifications={notifications} />
        </div>
    );
}
