// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { FolderOpen } from "lucide-react";

import { EntityChip } from "./EntityChip";

interface ProjectBadgeProps {
    text?: string;
    projectId?: string | null;
    className?: string;
}

export const ProjectBadge = ({ text, projectId, className }: Readonly<ProjectBadgeProps>) => <EntityChip icon={FolderOpen} kind="Project" name={text} to={projectId ? `/projects/${projectId}` : null} className={className} />;
