// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback } from "react";
import { Eye, MessageCircle } from "lucide-react";

import { useUpdateShareSnapshot } from "@/api/share";

import type { ShareNotify } from "@/common/share/types";

import type { ShareGeneralAccess } from "@/types/share";

import { Button } from "@/ui";

import { SnapshotTimeLabel } from "./SnapshotTimeLabel";
import { UpdateSnapshotButton } from "./UpdateSnapshotButton";

interface SharedOwnerPreviewBannerProps {
    shareId: string;
    snapshotTime?: string | null;
    hasUnsharedMessages: boolean;
    previewOfEmail?: string | null;
    generalAccess?: ShareGeneralAccess;
    onGoToChat?: () => void;
    onNotify?: ShareNotify;
}

const errorText = (error: unknown) => (error instanceof Error && error.message ? error.message : "unknown error");

const INVITE_ONLY_NOTE = " Only people you invite can open the link, and each sees their own snapshot.";

const previewLead = (previewOfEmail: string | null | undefined, generalAccess: ShareGeneralAccess | undefined) => {
    if (previewOfEmail) return `${previewOfEmail} sees this snapshot`;
    if (generalAccess === "organization") return "people in your organization you haven't invited see this snapshot";
    return "this is the link's snapshot";
};

const previewNote = (previewOfEmail: string | null | undefined, generalAccess: ShareGeneralAccess | undefined) => (!previewOfEmail && generalAccess === "invited" ? INVITE_ONLY_NOTE : "");

export function SharedOwnerPreviewBanner({ shareId, snapshotTime, hasUnsharedMessages, previewOfEmail, generalAccess, onGoToChat, onNotify }: Readonly<SharedOwnerPreviewBannerProps>) {
    const updateSnapshot = useUpdateShareSnapshot();
    const showUnshared = hasUnsharedMessages && !!snapshotTime;

    const updateToNow = useCallback(async () => {
        try {
            await updateSnapshot.mutateAsync({ shareId, userEmail: previewOfEmail ?? undefined });
            onNotify?.("Snapshot updated", "success");
        } catch (error) {
            onNotify?.(`Couldn't update the snapshot: ${errorText(error)}`, "warning");
        }
    }, [shareId, previewOfEmail, updateSnapshot, onNotify]);

    return (
        <div className="flex items-center gap-3 rounded-lg border border-(--info-w20) bg-(--info-w10) px-4 py-3 shadow-sm" data-testid="sharedOwnerPreviewBanner">
            <Eye className="h-5 w-5 flex-shrink-0 text-(--info-wMain)" />
            <div className="flex flex-col text-sm text-(--primary-text-wMain)">
                <span>
                    <span className="font-semibold">Preview</span> — {previewLead(previewOfEmail, generalAccess)}
                    {snapshotTime && (
                        <>
                            {" from "}
                            <SnapshotTimeLabel iso={snapshotTime} />
                        </>
                    )}
                    . {showUnshared ? "Newer messages aren't in it yet." : "It's up to date."}
                    {previewNote(previewOfEmail, generalAccess)}
                </span>
                {updateSnapshot.isError && <span className="text-(--error-wMain)">Couldn't update the snapshot. Try again.</span>}
            </div>
            <div className="ml-auto flex flex-shrink-0 items-center gap-2">
                {showUnshared && <UpdateSnapshotButton isPending={updateSnapshot.isPending} onClick={updateToNow} />}
                {onGoToChat && (
                    <Button variant="ghost" size="sm" onClick={onGoToChat}>
                        <MessageCircle className="h-4 w-4" />
                        Go to Chat
                    </Button>
                )}
            </div>
        </div>
    );
}
