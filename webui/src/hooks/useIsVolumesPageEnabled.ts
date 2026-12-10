// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useBooleanFlagValue } from "@openfeature/react-sdk";

import { useIsVolumesEnabled } from "./useIsVolumesEnabled";

export function useIsVolumesPageEnabled(): boolean {
    const pageEnabled = useBooleanFlagValue("volumes_page", false);
    return useIsVolumesEnabled() && pageEnabled;
}
