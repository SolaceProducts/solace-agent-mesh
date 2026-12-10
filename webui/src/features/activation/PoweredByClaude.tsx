// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { cn } from "@/utils";

export function PoweredByClaude({ pill = false, className }: Readonly<{ pill?: boolean; className?: string }>) {
    return <span className={cn("inline-flex shrink-0 items-center text-xs whitespace-nowrap text-(--secondary-text-wMain)", pill && "rounded-full border border-(--secondary-w20) bg-(--secondary-w10) px-2 py-0.5", className)}>Powered by Claude</span>;
}
