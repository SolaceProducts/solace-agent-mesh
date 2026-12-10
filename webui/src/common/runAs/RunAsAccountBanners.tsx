// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { NO_RUN_AS_ACCOUNTS_MESSAGE, RUN_AS_LOAD_ERROR_MESSAGE } from "@/utils/runAsMessages";

import { MessageBanner } from "../banners/MessageBanner";

interface RunAsAccountBannersProps {
    readonly loadFailed: boolean;
    readonly noAccounts: boolean;
    readonly className?: string;
}

export function RunAsAccountBanners({ loadFailed, noAccounts, className }: RunAsAccountBannersProps) {
    return (
        <>
            {loadFailed && <MessageBanner variant="error" className={className} message={RUN_AS_LOAD_ERROR_MESSAGE} data-testid="runAsLoadError" />}
            {noAccounts && <MessageBanner variant="warning" className={className} message={NO_RUN_AS_ACCOUNTS_MESSAGE} data-testid="noRunAsAccountsWarning" />}
        </>
    );
}
