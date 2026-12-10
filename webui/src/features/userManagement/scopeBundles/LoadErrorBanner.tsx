// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { MessageBanner } from "@/common/banners";

import { Button } from "@/ui/button";

export function LoadErrorBanner({ message, onRetry }: Readonly<{ message: string; onRetry: () => void }>) {
    return (
        <MessageBanner
            variant="warning"
            message={
                <span className="flex flex-1 items-center justify-between gap-4">
                    <span>{message}</span>
                    <Button type="button" variant="outline" size="sm" onClick={onRetry}>
                        Retry
                    </Button>
                </span>
            }
        />
    );
}
