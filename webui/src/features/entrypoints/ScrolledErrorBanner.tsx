// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useRef } from "react";

import { MessageBanner } from "@/common";

interface ScrolledErrorBannerProps {
    message: string;
    onDismiss: () => void;
    testId?: string;
}

export const ScrolledErrorBanner = ({ message, onDismiss, testId }: ScrolledErrorBannerProps) => {
    const bannerRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        bannerRef.current?.scrollIntoView?.({ block: "nearest" });
        bannerRef.current?.focus({ preventScroll: true });
    }, []);

    return (
        <div ref={bannerRef} tabIndex={-1} className="mt-4 outline-none">
            <MessageBanner variant="error" message={message} dismissible onDismiss={onDismiss} data-testid={testId} />
        </div>
    );
};
