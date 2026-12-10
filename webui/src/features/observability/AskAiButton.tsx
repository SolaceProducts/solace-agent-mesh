// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Sparkles } from "lucide-react";

import { Button } from "@/ui/button";

export function AskAiButton({ onClick, disabled, className }: Readonly<{ onClick: () => void; disabled?: boolean; className?: string }>) {
    return (
        <Button variant="outline" className={className} disabled={disabled} onClick={onClick}>
            <Sparkles className="size-4" /> Ask AI
        </Button>
    );
}
