// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { FileText } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { useArtifactSharesSharedWithMe } from "@/api/artifactShare";

import { formatRelativeTime } from "@/utils/format";

import type { ArtifactSharedWithMe } from "@/types/artifactShare";

import { useIsArtifactSharingEnabled } from "@/hooks";
import { Button } from "@/ui";

export const SHARED_WITH_ME_HEADING = "Shared with me";

const sharedBy = (item: ArtifactSharedWithMe) => item.owner.name || item.owner.email || "someone";

const matchesQuery = (item: ArtifactSharedWithMe, query: string) => {
    const needle = query.trim().toLowerCase();
    return needle === "" || [item.filename, item.title, item.owner.name, item.owner.email].some(value => value?.toLowerCase().includes(needle));
};

interface SharedWithMeSectionProps {
    searchQuery?: string;
}

export function SharedWithMeSection({ searchQuery = "" }: Readonly<SharedWithMeSectionProps>) {
    const enabled = useIsArtifactSharingEnabled();
    const navigate = useNavigate();
    const sharedQuery = useArtifactSharesSharedWithMe({ enabled });
    const items = (sharedQuery.data ?? []).filter(item => matchesQuery(item, searchQuery));

    if (!enabled || items.length === 0) return null;

    return (
        <section aria-labelledby="artifacts-shared-with-me-heading" className="mb-6 flex flex-col gap-2" data-testid="artifactsSharedWithMe">
            <h2 id="artifacts-shared-with-me-heading" className="text-sm font-bold">
                {SHARED_WITH_ME_HEADING} ({items.length})
            </h2>
            <ul className="flex flex-col gap-1">
                {items.map(item => (
                    <li key={item.id}>
                        <Button variant="ghost" className="h-auto w-full justify-start gap-3 px-3 py-2 text-left" onClick={() => navigate(`/artifactShare/${item.id}`)}>
                            <FileText className="h-5 w-5 shrink-0 text-(--secondary-text-wMain)" />
                            <span className="flex min-w-0 flex-col">
                                <span className="truncate text-sm font-medium">{item.title || item.filename}</span>
                                <span className="truncate text-xs font-normal text-(--secondary-text-wMain)">
                                    Shared by {sharedBy(item)} · {formatRelativeTime(item.sharedAt)}
                                </span>
                            </span>
                        </Button>
                    </li>
                ))}
            </ul>
        </section>
    );
}
