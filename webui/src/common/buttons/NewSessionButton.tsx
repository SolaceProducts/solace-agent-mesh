// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Plus } from "lucide-react";

import { Button } from "@/ui/button";

interface NewSessionButtonProps {
    tooltip: string;
    text?: string;
    onClick?: () => void;
    "data-testid"?: string;
}

export function NewSessionButton({ tooltip, text, onClick, "data-testid": testId }: Readonly<NewSessionButtonProps>) {
    return (
        <Button data-testid={testId} variant="ghost" onClick={onClick} tooltip={tooltip}>
            <Plus className="size-5" />
            {text}
        </Button>
    );
}
