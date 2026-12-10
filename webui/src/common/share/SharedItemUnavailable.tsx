// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Lock } from "lucide-react";

import { Button } from "@/ui";

interface SharedItemUnavailableProps {
    title: string;
    message: string;
    goBackLabel: string;
    onGoBack: () => void;
}

export function SharedItemUnavailable({ title, message, goBackLabel, onGoBack }: Readonly<SharedItemUnavailableProps>) {
    return (
        <>
            <Lock className="h-16 w-16 text-(--secondary-text-wMain)" />
            <h1 className="text-2xl font-semibold">{title}</h1>
            <p className="max-w-xl text-center text-balance text-(--secondary-text-wMain)">{message}</p>
            <Button variant="outline" onClick={onGoBack}>
                {goBackLabel}
            </Button>
        </>
    );
}
